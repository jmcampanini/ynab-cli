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
)

// mcpResult is a tool's structured result. Field order puts the summary
// and notices ahead of the records, so a client that cuts the middle of a
// long text still shows them.
type mcpResult struct {
	Summary    string            `json:"summary,omitempty"`
	Details    any               `json:"details,omitempty"`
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
	limit, all := config.DefaultMCPRecordLimit, false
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
			operands = values
		case param.name == offsetArg:
			call.offset, _ = strconv.Atoi(values[0])
		case param.flag == "limit":
			limit, _ = strconv.Atoi(values[0])
		default:
			all = all || param.flag == "all"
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
	if s.collection && !all {
		call.args = append(call.args, "--limit="+strconv.Itoa(call.offset+limit))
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
func execute(ctx context.Context, deps dependencies, args []string) *mcpRun {
	run := &mcpRun{}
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
		text := fmt.Sprintf("%s: %s", errorCategory(run.err), s.argumentWords(run.err.Error()))
		if len(records) > 0 && parseErr == nil {
			text += "\nRecords the command applied before the failure:\n" + compactJSON(records)
		}
		for _, notice := range notices {
			text += "\nNotice: " + notice
		}
		return errorResult(text)
	}
	if parseErr != nil {
		return errorResult(fmt.Sprintf("%s: the command's output could not be read: %v", errRejected, parseErr))
	}

	result := mcpResult{Summary: run.note.summary, Details: run.note.details, Notices: notices, Records: records[min(call.offset, len(records)):]}
	if s.collection {
		result.HasMore = &hasMore
		if hasMore {
			next := call.offset + len(result.Records)
			result.NextOffset = &next
			result.Notices = append(result.Notices, fmt.Sprintf("More records match than were returned. Call again with offset %d for the next page, or narrow the filters.", next))
		}
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: s.textCopy(result, call.offset)}},
		StructuredContent: result,
	}
}

// textCopy is the result as JSON text. Past mcpTextBudget it keeps the
// records that fit and says how to reach the rest: the next offset for a
// collection, or the ids left out for a write.
func (s mcpSpec) textCopy(result mcpResult, offset int) string {
	text := compactJSON(result)
	if len(text) <= mcpTextBudget {
		return text
	}
	all := result.Records
	for kept := len(all) - 1; kept >= 0; kept-- {
		trimmed := result
		trimmed.Records = all[:kept]
		trimmed.Notices = slices.Clone(result.Notices)
		if s.collection {
			more, next := true, offset+kept
			trimmed.HasMore, trimmed.NextOffset = &more, &next
			trimmed.Notices = append(slices.DeleteFunc(trimmed.Notices, func(notice string) bool { return strings.HasPrefix(notice, "More records match") }),
				fmt.Sprintf("This text holds %d of the %d records returned, to stay under %d bytes; structuredContent has them all. Call again with offset %d for the rest.", kept, len(all), mcpTextBudget, next))
		} else {
			trimmed.OmittedIDs = recordIDs(all[kept:])
			trimmed.Notices = append(trimmed.Notices, fmt.Sprintf("This text holds %d of the %d records the write returned, to stay under %d bytes; structuredContent has them all, and omittedIds lists the rest.", kept, len(all), mcpTextBudget))
		}
		if text = compactJSON(trimmed); len(text) <= mcpTextBudget {
			return text
		}
	}
	return text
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
	switch {
	case status.Code(err) == status.ExitUsage:
		return errInvalidArguments
	case errors.As(err, &apiErr), errors.As(err, &urlErr):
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
	// cliCommand matches a pasted ynab command line, such as the
	// reversal a failed month write names, which must keep its flags.
	cliCommand = regexp.MustCompile(`ynab [a-z][^&;]*`)
)

// argumentWords rewrites the flags a command's message names as this
// tool's argument names, so the agent reads the words it can send. A
// quoted ynab command line keeps its flags.
func (s mcpSpec) argumentWords(message string) string {
	names := map[string]string{}
	for _, param := range s.params {
		if param.flag != "" {
			names["--"+param.flag] = param.name
		}
	}
	keep := cliCommand.FindAllStringIndex(message, -1)
	var out strings.Builder
	last := 0
	for _, match := range flagMention.FindAllStringIndex(message, -1) {
		name, ok := names[message[match[0]:match[1]]]
		if !ok || slices.ContainsFunc(keep, func(span []int) bool { return span[0] <= match[0] && match[1] <= span[1] }) {
			continue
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
