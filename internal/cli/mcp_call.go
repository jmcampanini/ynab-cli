package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/status"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Error categories a failed call names, so an agent knows whether to fix
// its arguments, change its request, or retry later.
const (
	// errInvalidArguments: the arguments do not fit the tool's schema or
	// rules; nothing was sent to the API.
	errInvalidArguments = "invalid_arguments"
	// errRejected: the command refused the request, such as a name that
	// matches nothing, a value it cannot use, or a write its checks stop.
	errRejected = "rejected"
	// errAPI: the YNAB API failed, refused the request, or could not be
	// reached.
	errAPI = "api_error"
	// errInternal: the server failed while running the command; a write
	// may or may not have been applied.
	errInternal = "internal_error"
)

// commandPanic is a command that panicked, kept with its stack for the
// server's log.
type commandPanic struct {
	value any
	stack []byte
}

func (p *commandPanic) Error() string {
	return fmt.Sprintf("the server failed while running the command (%v); a write may or may not have been applied: read the records it would change before retrying", p.value)
}

// mcpResult is a tool's structured result. Field order puts the summary
// and notices ahead of the records, so a client that cuts the middle of a
// long text still shows them.
type mcpResult struct {
	Summary    string            `json:"summary,omitempty"`
	Details    any               `json:"details,omitempty"`
	Matched    *int              `json:"matched,omitempty"`
	Returned   *int              `json:"returned,omitempty"`
	HasMore    *bool             `json:"hasMore,omitempty"`
	NextOffset *int              `json:"nextOffset,omitempty"`
	OmittedIDs []string          `json:"omittedIds,omitempty"`
	Notices    []string          `json:"notices,omitempty"`
	Records    []json.RawMessage `json:"records"`
}

// mcpCall is one tool call turned into a command line, before it runs.
type mcpCall struct {
	args   []string
	offset int
	limit  int
	dryRun bool
}

// commandLine validates the arguments and turns them into the command's
// arguments. server holds the flags the server sets for every call.
func (s mcpSpec) commandLine(raw json.RawMessage, server []string) (mcpCall, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	var instance any
	if err := json.Unmarshal(raw, &instance); err != nil {
		return mcpCall{}, fmt.Errorf("arguments are not JSON: %w", err)
	}
	// A null argument is one not given, as agents often send for optional
	// arguments they leave out.
	if object, ok := instance.(map[string]any); ok {
		maps.DeleteFunc(object, func(_ string, value any) bool { return value == nil })
	}
	if err := s.input.Validate(instance); err != nil {
		return mcpCall{}, errors.New(validationWords.Replace(schemaNumber.ReplaceAllString(err.Error(), "$1")))
	}
	var given map[string]json.RawMessage
	if err := json.Unmarshal(raw, &given); err != nil {
		return mcpCall{}, err
	}

	call := mcpCall{args: slices.Concat(s.path, []string{s.format}, server)}
	if s.writes {
		call.args = append(call.args, "--allow-writes")
	}
	var operands []string
	var set []string
	call.limit = config.DefaultMCPRecordLimit
	all := false
	for _, param := range s.params {
		value, ok := given[param.name]
		if !ok || string(value) == "null" {
			continue
		}
		values, err := param.value.flagValues(value)
		if err != nil {
			return mcpCall{}, fmt.Errorf("%s: %w", param.name, err)
		}
		if len(values) == 0 {
			continue
		}
		set = append(set, param.name)
		switch {
		case param.operand:
			operands = append(operands, values...)
		case param.name == offsetArg:
			call.offset, _ = strconv.Atoi(values[0])
		case param.flag == "limit":
			call.limit, _ = strconv.Atoi(values[0])
		default:
			all = all || param.flag == "all"
			call.dryRun = call.dryRun || param.flag == "dry-run"
			for _, value := range values {
				call.args = append(call.args, "--"+param.flag+"="+value)
			}
		}
	}
	for _, group := range s.exclusive {
		var both []string
		for _, name := range group {
			if slices.Contains(set, name) {
				both = append(both, name)
			}
		}
		if len(both) > 1 {
			return mcpCall{}, fmt.Errorf("%s cannot be combined; give one", strings.Join(both, " and "))
		}
	}
	if s.bulk && call.offset > 0 && !call.dryRun {
		return mcpCall{}, errors.New("offset pages a dry-run preview; set dry_run, or leave offset out")
	}
	if s.collection && !all {
		call.args = append(call.args, "--limit="+strconv.Itoa(call.offset+call.limit))
	}
	call.args = append(call.args, "--")
	call.args = append(call.args, operands...)
	return call, nil
}

// mcpRun is what one in-process run of a command left behind.
type mcpRun struct {
	stdout bytes.Buffer
	stderr bytes.Buffer
	note   runNote
	err    error
}

// execute runs the command line on a command tree of its own, so calls
// running at the same time share no flags, buffers, or state.
func execute(ctx context.Context, deps dependencies, args []string) (run *mcpRun) {
	run = &mcpRun{}
	// A panic in one command must not take down the server and every
	// other call with it.
	defer func() {
		if value := recover(); value != nil {
			run.err = &commandPanic{value: value, stack: debug.Stack()}
		}
	}()
	root := newRoot(deps)
	root.SetArgs(args)
	root.SetIn(bytes.NewReader(nil))
	root.SetOut(&run.stdout)
	root.SetErr(&run.stderr)
	run.err = root.ExecuteContext(withRunNote(ctx, &run.note))
	return run
}

// result shapes a finished run as the tool's result: the records with the
// summary and notices, or on failure the error with its category and any
// records a partial write printed before it.
func (s mcpSpec) result(call mcpCall, run *mcpRun) *mcp.CallToolResult {
	records, hasMore, parseErr := s.records(run.stdout.Bytes())
	notices := run.notices()
	if run.err != nil {
		if parseErr != nil {
			records = nil
		}
		return errorResult(failureText(fmt.Sprintf("%s: %s", errorCategory(run.err), s.argumentWords(s.toolCalls(run.err.Error()))), records, notices))
	}
	if parseErr != nil {
		return errorResult(fmt.Sprintf("%s: the command's output could not be read: %v", errRejected, parseErr))
	}

	records = records[min(call.offset, len(records)):]
	if records, parseErr = s.briefRecords(records); parseErr != nil {
		return errorResult(fmt.Sprintf("%s: the command's output could not be read: %v", errRejected, parseErr))
	}
	result := mcpResult{Summary: run.note.summary, Details: run.note.details, Notices: notices, Records: records}
	if s.collection {
		returned := len(records)
		result.Matched, result.Returned, result.HasMore = run.note.matched, &returned, &hasMore
		if hasMore && call.limit > 0 {
			next := call.offset + len(records)
			result.NextOffset = &next
			result.Notices = append(result.Notices, fmt.Sprintf("More records match than were returned. Call again with offset %d for the next page, or narrow the filters.", next))
		}
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: s.textCopy(result, call)}},
		StructuredContent: result,
	}
}

// briefRecords drops the fields the tool leaves out of each record,
// keeping the rest in the command's order.
func (s mcpSpec) briefRecords(records []json.RawMessage) ([]json.RawMessage, error) {
	if len(s.brief) == 0 {
		return records, nil
	}
	brief := make([]json.RawMessage, len(records))
	for i, record := range records {
		node, err := parseJSONNode(record)
		if err != nil {
			return nil, err
		}
		for _, path := range s.brief {
			node.drop(strings.Split(path, "."))
		}
		if brief[i], err = json.Marshal(node); err != nil {
			return nil, err
		}
	}
	return brief, nil
}

// failureText is a failed call's text: the error, the records a partial
// write applied before the failure, and the notices. Past mcpTextBudget it
// keeps the error and notices whole and as many records as fit, and names
// the first records it leaves out by ID.
func failureText(head string, records []json.RawMessage, notices []string) string {
	compose := func(kept int) string {
		text := head
		if kept > 0 {
			text += "\nRecords the command applied before the failure:\n" + compactJSON(records[:kept])
		}
		if kept < len(records) {
			omitted := recordIDs(records[kept:])
			text += fmt.Sprintf("\n%d more applied records are left out to stay under %d bytes; the first IDs: %s. The get and list tools show them as stored.",
				len(records)-kept, mcpTextBudget, strings.Join(omitted[:min(len(omitted), omittedIDLimit)], " "))
		}
		for _, notice := range notices {
			text += "\nNotice: " + notice
		}
		return text
	}
	text := compose(len(records))
	for kept := len(records) - 1; kept >= 0 && len(text) > mcpTextBudget; kept-- {
		text = compose(kept)
	}
	return text
}

// omittedIDLimit is the most ids a text copy lists for the records it
// leaves out of a write's result.
const omittedIDLimit = 20

// textCopy is the result as JSON text. Past mcpTextBudget it keeps the
// records that fit and says how to reach the rest: the next offset for a
// collection or a dry-run preview, or the first ids left out for a write.
// When one record is still too long, it shortens the longest arrays
// inside the records and details, and says which.
func (s mcpSpec) textCopy(result mcpResult, call mcpCall) string {
	text := compactJSON(result)
	if len(text) <= mcpTextBudget {
		return text
	}
	all := result.Records
	if s.collection || s.bulk {
		for kept := len(all) - 1; kept >= 1; kept-- {
			if text = compactJSON(s.keepRecords(result, kept, call)); len(text) <= mcpTextBudget {
				return text
			}
		}
		if len(all) > 1 {
			result = s.keepRecords(result, 1, call)
		}
	}
	if text, ok := shortenArrays(result); ok || !s.collection && !s.bulk {
		return text
	}
	return compactJSON(s.keepRecords(result, 0, call))
}

// keepRecords is the result with only its first kept records, and a
// notice saying how to reach the rest.
func (s mcpSpec) keepRecords(result mcpResult, kept int, call mcpCall) mcpResult {
	all := result.Records
	trimmed := result
	trimmed.Records = all[:kept]
	trimmed.Notices = slices.DeleteFunc(slices.Clone(result.Notices), func(notice string) bool { return strings.HasPrefix(notice, "More records match") })
	next := call.offset + kept
	switch {
	case s.collection:
		more := true
		trimmed.Returned, trimmed.HasMore, trimmed.NextOffset = &kept, &more, &next
		trimmed.Notices = append(trimmed.Notices, fmt.Sprintf("This text holds %d of the %d records returned, to stay under %d bytes. Call again with offset %d for the rest.", kept, len(all), mcpTextBudget, next))
	case call.dryRun:
		trimmed.Notices = append(trimmed.Notices, fmt.Sprintf("This text holds %d of the %d preview records, to stay under %d bytes. Call again with the same arguments and offset %d for the rest of the preview.", kept, len(all), mcpTextBudget, next))
	default:
		omitted := recordIDs(all[kept:])
		trimmed.OmittedIDs = omitted[:min(len(omitted), omittedIDLimit)]
		trimmed.Notices = append(trimmed.Notices, fmt.Sprintf("This text holds %d of the %d records the write changed, to stay under %d bytes; omittedIds lists the first %d left out. The get and list tools show them as stored.", kept, len(all), mcpTextBudget, len(trimmed.OmittedIDs)))
	}
	return trimmed
}

// shortenArrays halves the longest array inside the records and details
// until the text fits, and adds a notice naming each array shortened. It
// reports whether the text fits.
func shortenArrays(result mcpResult) (string, bool) {
	root, err := parseJSONNode(json.RawMessage(compactJSON(result)))
	if err != nil {
		return compactJSON(result), false
	}
	notices := root.field("notices")
	if notices == nil {
		root.keys, root.values = append(root.keys, "notices"), append(root.values, &jsonNode{kind: '['})
		notices = root.field("notices")
	}
	before := len(notices.values)
	originals, nodes := map[string]int{}, map[string]*jsonNode{}
	var order []string
	for {
		var longest *jsonNode
		path := ""
		for _, key := range []string{"details", "records"} {
			if node := root.field(key); node != nil {
				found, at := node.longestArray(key)
				if key == "records" && found == node {
					found, at = nil, ""
					for i, record := range node.values {
						if inner, innerAt := record.longestArray(fmt.Sprintf("records[%d]", i)); inner != nil && (found == nil || len(inner.values) > len(found.values)) {
							found, at = inner, innerAt
						}
					}
				}
				if found != nil && (longest == nil || len(found.values) > len(longest.values)) {
					longest, path = found, at
				}
			}
		}
		if longest == nil || len(longest.values) < 2 {
			text, _ := json.Marshal(root)
			return string(text), false
		}
		if _, seen := originals[path]; !seen {
			originals[path], nodes[path] = len(longest.values), longest
			order = append(order, path)
		}
		longest.values = longest.values[:len(longest.values)/2]
		var parts []string
		for _, at := range order {
			parts = append(parts, fmt.Sprintf("%s to %d of %d entries", at, len(nodes[at].values), originals[at]))
		}
		notice, _ := json.Marshal(fmt.Sprintf("To stay under %d bytes, this text shortens %s; structuredContent has every entry.", mcpTextBudget, strings.Join(parts, ", ")))
		notices.values = append(notices.values[:before], &jsonNode{raw: notice})
		if text, _ := json.Marshal(root); len(text) <= mcpTextBudget {
			return string(text), true
		}
	}
}

// recordIDs are the id fields of records, in order.
func recordIDs(records []json.RawMessage) []string {
	ids := make([]string, 0, len(records))
	for _, record := range records {
		var keyed struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(record, &keyed) == nil && keyed.ID != "" {
			ids = append(ids, keyed.ID)
		}
	}
	return ids
}

// records reads the command's machine output: the --json envelope, or
// one JSON value per --jsonl line.
func (s mcpSpec) records(stdout []byte) ([]json.RawMessage, bool, error) {
	if s.format == "--json" {
		if len(bytes.TrimSpace(stdout)) == 0 {
			return nil, false, errors.New("no output")
		}
		var envelope struct {
			Records []json.RawMessage `json:"records"`
			HasMore bool              `json:"hasMore"`
		}
		err := json.Unmarshal(stdout, &envelope)
		return envelope.Records, envelope.HasMore, err
	}
	records := []json.RawMessage{}
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	for {
		var record json.RawMessage
		err := decoder.Decode(&record)
		if errors.Is(err, io.EOF) {
			return records, false, nil
		}
		if err != nil {
			return records, false, err
		}
		records = append(records, record)
	}
}

// notices are the lines the command wrote to stderr, less the summary
// line some writes print there when they have no records.
func (r *mcpRun) notices() []string {
	var notices []string
	for line := range strings.Lines(r.stderr.String()) {
		line = strings.TrimSpace(line)
		if line != "" && line != r.note.summary {
			notices = append(notices, line)
		}
	}
	return notices
}

// errorCategory names the kind of failure from the error the command
// returned.
func errorCategory(err error) string {
	var apiErr *ynab.Error
	var urlErr *url.Error
	var unknown *ynab.OutcomeUnknownError
	var panicked *commandPanic
	switch {
	case errors.As(err, &panicked):
		return errInternal
	case status.Code(err) == status.ExitUsage:
		return errInvalidArguments
	case errors.As(err, &apiErr), errors.As(err, &urlErr), errors.As(err, &unknown):
		return errAPI
	}
	return errRejected
}

var (
	// validationWords and schemaNumber turn the validator's message, such
	// as "validating /properties/limit: minimum: -1/1 is less than
	// 0.000000", into "limit: minimum: -1 is less than 0".
	validationWords = strings.NewReplacer("validating root: ", "", "validating /properties/", "")
	schemaNumber    = regexp.MustCompile(`(-?\d+)(?:/1|\.0+)\b`)
	flagMention     = regexp.MustCompile(`--[a-z][a-z0-9-]*`)
	// cliCommand matches a ynab command line in a message, such as each
	// reversal a failed month write names, joined by " && ".
	cliCommand = regexp.MustCompile(`ynab [a-z][^&;'"]*[^&;'"\s]`)
)

// argumentWords rewrites the flags a command's message names as this
// tool's argument names, so the agent reads the words it can send.
func (s mcpSpec) argumentWords(message string) string {
	names := map[string]string{}
	for _, param := range s.params {
		if param.flag != "" {
			names["--"+param.flag] = param.name
		}
	}
	var out strings.Builder
	last := 0
	for _, match := range flagMention.FindAllStringIndex(message, -1) {
		// A flag of another tool's command reads as that tool's argument.
		name, ok := names[message[match[0]:match[1]]]
		if !ok {
			name = strings.ReplaceAll(strings.TrimPrefix(message[match[0]:match[1]], "--"), "-", "_")
		}
		out.WriteString(message[last:match[0]])
		out.WriteString(name)
		last = match[1]
	}
	out.WriteString(message[last:])
	return out.String()
}

func errorResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func compactJSON(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Sprintf("%v", value)
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// toolCalls rewrites each ynab command line in a command's message as
// the tool call that does the same, such as the reversals a failed month
// write names, so an agent is never told to run a shell command. Flags
// the server owns are dropped, and calls joined by && read ", then".
func (s mcpSpec) toolCalls(message string) string {
	message = cliCommand.ReplaceAllStringFunc(message, func(line string) string {
		call, err := s.catalog.toolCall(line)
		if err != nil {
			return line
		}
		return call
	})
	return strings.ReplaceAll(message, "} && ", "}, then ")
}

// mcpCatalog is every compiled tool by its command path, so one tool's
// message can name another.
type mcpCatalog map[string]mcpSpec

// toolCall is the tool call a ynab command line makes, written as the
// tool name and its arguments as JSON.
func (c mcpCatalog) toolCall(line string) (string, error) {
	words, err := shellWords(line)
	if err != nil {
		return "", err
	}
	words = words[1:]
	var spec mcpSpec
	found := false
	for n := len(words); n > 0 && !found; n-- {
		spec, found = c[strings.Join(words[:n], " ")]
		if found {
			words = words[n:]
		}
	}
	if !found {
		return "", fmt.Errorf("no tool runs %q", line)
	}
	byFlag := map[string]mcpParam{}
	var operandParams []mcpParam
	for _, param := range spec.params {
		if param.operand {
			operandParams = append(operandParams, param)
		} else if param.flag != "" {
			byFlag[param.flag] = param
		}
	}
	values := map[string][]string{}
	var operands []string
	for i := 0; i < len(words); i++ {
		name, ok := strings.CutPrefix(words[i], "--")
		if !ok {
			operands = append(operands, words[i])
			continue
		}
		name, value, hasValue := strings.Cut(name, "=")
		param, known := byFlag[name]
		_, isSwitch := param.value.(switchValue)
		if !hasValue && !isSwitch && !slices.Contains([]string{"allow-writes", "dry-run"}, name) {
			if i++; i >= len(words) {
				return "", fmt.Errorf("--%s has no value", name)
			}
			value = words[i]
		}
		switch {
		case known:
			values[param.name] = append(values[param.name], value)
		case slices.Contains(serverOwnedFlags, name):
		default:
			return "", fmt.Errorf("%s has no argument for --%s", spec.tool.Name, name)
		}
	}
	for i, param := range operandParams {
		switch {
		case i >= len(operands):
		case i == len(operandParams)-1:
			values[param.name] = operands[i:]
		default:
			values[param.name] = operands[i : i+1]
		}
	}

	var args []string
	for _, param := range spec.params {
		given, ok := values[param.name]
		if !ok {
			continue
		}
		encoded, err := param.value.jsonValue(given)
		if err != nil {
			return "", err
		}
		key, _ := json.Marshal(param.name)
		args = append(args, string(key)+":"+encoded)
	}
	return spec.tool.Name + " {" + strings.Join(args, ",") + "}", nil
}

// shellWords splits a command line into words, honoring single and double
// quotes.
func shellWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	quote, inWord := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}
