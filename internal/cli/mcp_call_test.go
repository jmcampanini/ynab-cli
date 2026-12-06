package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/status"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestArgumentsBecomeTheCommandLine checks the command line a call runs:
// the server's format, plan, and write flags, one flag per argument
// given, switches left out when false, amounts with the digits written,
// split lines in the --split form, the limit widened by offset, and
// operands after "--" so a value that starts with a dash stays one.
func TestArgumentsBecomeTheCommandLine(t *testing.T) {
	server := []string{"--plan=P"}
	tests := []struct {
		path     string
		args     string
		flags    []string
		operands []string
		offset   int
	}{
		{
			path:  "transactions list",
			args:  `{"account":"Visa","unapproved":true,"uncategorized":false,"min_amount":-50.10,"limit":5,"offset":10}`,
			flags: []string{"--json", "--plan=P", "--account=Visa", "--unapproved=true", "--min=-50.10", "--limit=15"},
			// offset skips records after the command returns them.
			offset: 10,
		},
		{
			path:  "transactions list",
			args:  `{"all":true,"cleared":"cleared","account":null}`,
			flags: []string{"--json", "--plan=P", "--all=true", "--cleared=cleared"},
		},
		{
			path:  "plans status",
			args:  ``,
			flags: []string{"--json", "--plan=P"},
		},
		{
			path:     "transactions approve",
			args:     `{"ids":["-a","b"],"dry_run":false}`,
			flags:    []string{"--jsonl", "--plan=P", "--allow-writes"},
			operands: []string{"-a", "b"},
		},
		{
			path: "transactions create",
			args: `{"account":"Checking","date":"today","amount":-100,"approved":false,"memo":"","splits":[{"category":"Bills: Rent","amount":-60.5},{"category":"Fun","amount":-39.5,"memo":"a: b"}],"dry_run":true}`,
			flags: []string{"--jsonl", "--plan=P", "--allow-writes", "--account=Checking", "--date=today", "--amount=-100",
				"--approved=false", "--memo=", "--split=Bills: Rent=-60.5", "--split=Fun=-39.5:a: b", "--dry-run=true"},
		},
		{
			path:     "months fund",
			args:     `{"categories":["Groceries"],"from":"ready-to-assign","force":true}`,
			flags:    []string{"--jsonl", "--plan=P", "--allow-writes", "--from=ready-to-assign", "--force=true"},
			operands: []string{"Groceries"},
		},
		{
			path:     "categories update",
			args:     `{"category":"Groceries","target_amount":600,"needs_whole_amount":true}`,
			flags:    []string{"--jsonl", "--plan=P", "--allow-writes", "--target=600", "--needs-whole-amount=true"},
			operands: []string{"Groceries"},
		},
	}
	for _, test := range tests {
		t.Run(test.path+" "+test.args, func(t *testing.T) {
			spec := compiledTool(t, test.path)
			call, err := spec.commandLine(json.RawMessage(test.args), server)
			if err != nil {
				t.Fatal(err)
			}
			words := strings.Fields(test.path)
			if !slices.Equal(call.args[:len(words)], words) {
				t.Fatalf("command line %q does not start with %q", call.args, test.path)
			}
			separator := slices.Index(call.args, "--")
			if separator < 0 {
				t.Fatalf("command line %q has no -- before the operands", call.args)
			}
			flags := slices.Sorted(slices.Values(call.args[len(words):separator]))
			if want := slices.Sorted(slices.Values(test.flags)); !slices.Equal(flags, want) {
				t.Errorf("flags = %q\nwant    %q", flags, want)
			}
			if operands := call.args[separator+1:]; !slices.Equal(operands, test.operands) && len(operands)+len(test.operands) > 0 {
				t.Errorf("operands = %q, want %q", operands, test.operands)
			}
			if call.offset != test.offset {
				t.Errorf("offset = %d, want %d", call.offset, test.offset)
			}
		})
	}
}

// TestFailuresNameTheirCategory maps each kind of command failure to the
// category an agent acts on.
func TestFailuresNameTheirCategory(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{errors.New(`if any flags in the group [month since] are set none of the others can be`), errInvalidArguments},
		{status.CommandFailure(errors.New(`category "x" not found`)), errRejected},
		{status.CommandFailure(&ynab.Error{Status: 404, Detail: "transaction not found"}), errAPI},
		{status.CommandFailure(&ynab.Error{Status: 429}), errAPI},
		{status.CommandFailure(&url.Error{Op: "Get", URL: "http://x", Err: errors.New("connection refused")}), errAPI},
		{status.CommandFailure(errors.Join(errors.New("batch 2 of 2 failed"), &ynab.Error{Status: 500})), errAPI},
		{status.CommandFailure(&ynab.OutcomeUnknownError{Method: "POST", Path: "/plans/p/payees", Err: errors.New("decode response")}), errAPI},
	}
	for _, test := range tests {
		if got := errorCategory(test.err); got != test.want {
			t.Errorf("errorCategory(%v) = %s, want %s", test.err, got, test.want)
		}
	}
}

// TestFailuresUseArgumentNames checks how a command's error reaches the
// agent: each flag the message's own text names becomes the tool's
// argument, another command's flag names the tools that take it, and no
// value in the message is touched, whatever it holds: a name with -- or
// =, a value that reads like a flag or a ynab command, or an API's text.
func TestFailuresUseArgumentNames(t *testing.T) {
	fund := compiledTool(t, "months fund")
	update := compiledTool(t, "categories update")
	categorize := compiledTool(t, "transactions categorize")
	payee := compiledTool(t, "payees get")
	tests := []struct {
		spec mcpSpec
		err  error
		want string
	}{
		{fund, flagErrorf("give categories or --all-underfunded, not both"), "give categories or all_underfunded, not both"},
		{fund, flagErrorf("no money moved: %s has %s available; take it with --from; --force takes it anyway", "Fun: a--b", "$5.00"),
			"no money moved: Fun: a--b has $5.00 available; take it with from; force takes it anyway"},
		{update, flagErrorf("%s requires --target on create", flagName("target-frequency")), "target_frequency requires target_amount on create"},
		{categorize, flagErrorf("category %q is a credit card payment category; record a card payment as a transfer with --transfer-to", "--cards=x: y"),
			`category "--cards=x: y" is a credit card payment category; record a card payment as a transfer with transfer_to of transactions_create or transactions_update`},
		{payee, fmt.Errorf("payee %q not found; closest names: %q", "--costco", "rock--paper"), `payee "--costco" not found; closest names: "rock--paper"`},
		{payee, fmt.Errorf("payee %q not found", "ynab transactions list --all"), `payee "ynab transactions list --all" not found`},
		{update, fmt.Errorf("write 1 of 1, %s: %w", "Fun: x--y", flagErrorf("--name must not be empty")), "write 1 of 1, Fun: x--y: name must not be empty"},
	}
	for _, test := range tests {
		if got := test.spec.message(test.err); got != test.want {
			t.Errorf("message(%q) =\n%q\nwant\n%q", test.err, got, test.want)
		}
	}
}

// TestResultsCarrySummaryNoticesAndPartialRecords checks how a finished
// run becomes a result: stderr lines become notices except the summary a
// write with nothing to do prints there, and a failed write reports the
// records it applied and its warnings with the error.
func TestResultsCarrySummaryNoticesAndPartialRecords(t *testing.T) {
	fund := compiledTool(t, "months fund")
	run := &mcpRun{note: runNote{summary: "nothing to fund in 2026-11, 1 category already funded"}}
	run.stderr.WriteString("warning [future-refill-funding]: Bills: Electric\nnothing to fund in 2026-11, 1 category already funded\n")
	result := fund.result(mcpCall{}, run)
	got := result.StructuredContent.(mcpResult)
	if result.IsError || got.Summary != run.note.summary || !slices.Equal(got.Notices, []string{"warning [future-refill-funding]: Bills: Electric"}) || len(got.Records) != 0 {
		t.Errorf("result = %+v, want the summary, one notice, and no records", got)
	}

	failed := &mcpRun{err: status.CommandFailure(errors.New("write 2 of 2, Fun: Hobbies: API error"))}
	failed.stdout.WriteString(`{"id":"c1","assigned":5.00}` + "\n")
	failed.stderr.WriteString("warning [future-refill-funding]: Fun: Hobbies\n")
	text := fund.result(mcpCall{}, failed).Content[0].(*mcp.TextContent).Text
	want := "rejected: write 2 of 2, Fun: Hobbies: API error\nRecords the command applied before the failure:\n" +
		`[{"id":"c1","assigned":5.00}]` + "\nNotice: warning [future-refill-funding]: Fun: Hobbies"
	if text != want {
		t.Errorf("failure text =\n%s\nwant\n%s", text, want)
	}
}

// TestLargeWriteResultsListWhatTheTextLeavesOut checks that a write whose
// records do not fit the text budget keeps the records that fit: a real
// write names the first 20 left out by id, and a dry run says which offset
// pages the rest of the preview. The structured result keeps every record.
func TestLargeWriteResultsListWhatTheTextLeavesOut(t *testing.T) {
	approve := compiledTool(t, "transactions approve")
	newRun := func() *mcpRun {
		run := &mcpRun{note: runNote{summary: "approved 120 transactions"}}
		for i := range 120 {
			fmt.Fprintf(&run.stdout, `{"id":"t%03d","memo":%q,"approved":true}`+"\n", i, strings.Repeat("m", 200))
		}
		return run
	}
	type cut struct {
		Records    []json.RawMessage `json:"records"`
		OmittedIDs []string          `json:"omittedIds"`
		Notices    []string          `json:"notices"`
	}
	read := func(result *mcp.CallToolResult) (cut, string) {
		t.Helper()
		if got := len(result.StructuredContent.(mcpResult).Records); got != 120 {
			t.Fatalf("structured result has %d records, want 120", got)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		var got cut
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		if len(text) > mcpTextBudget || len(got.Records) == 0 {
			t.Fatalf("text of %d bytes keeps %d records; want under %d bytes with some", len(text), len(got.Records), mcpTextBudget)
		}
		return got, text
	}

	written, _ := read(approve.result(mcpCall{}, newRun()))
	kept := len(written.Records)
	var want []string
	for i := kept; i < kept+20; i++ {
		want = append(want, fmt.Sprintf("t%03d", i))
	}
	if !slices.Equal(written.OmittedIDs, want) {
		t.Errorf("a write's text omits %v, want the first 20 left out: %v", written.OmittedIDs, want)
	}

	preview, _ := read(approve.result(mcpCall{dryRun: true}, newRun()))
	notice := fmt.Sprintf("This text holds %d of the 120 preview records, to stay under %d bytes. Call again with the same arguments and offset %d for the rest of the preview.", kept, mcpTextBudget, kept)
	if preview.OmittedIDs != nil || !slices.Contains(preview.Notices, notice) {
		t.Errorf("a dry run's text = %d records, omittedIds %v, notices %q; want no ids and the notice %q", len(preview.Records), preview.OmittedIDs, preview.Notices, notice)
	}
}

// TestALongRecordShortensItsArraysInTheText checks that one record too
// long for the text budget keeps its fields and shortens its longest
// array, naming it with both counts, while structuredContent keeps all.
func TestALongRecordShortensItsArraysInTheText(t *testing.T) {
	status := compiledTool(t, "plans status")
	run := &mcpRun{}
	var entries []string
	for i := range 300 {
		entries = append(entries, fmt.Sprintf(`{"id":"c%03d","name":"Category number %d","group":"Group","amount":1.00}`, i, i))
	}
	fmt.Fprintf(&run.stdout, `{"records":[{"month":"2026-11","overspent":[],"underfunded":[%s]}],"hasMore":false}`, strings.Join(entries, ","))
	result := status.result(mcpCall{}, run)
	text := result.Content[0].(*mcp.TextContent).Text
	var got struct {
		Records []struct {
			Month       string            `json:"month"`
			Underfunded []json.RawMessage `json:"underfunded"`
		} `json:"records"`
		Notices []string `json:"notices"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	shown := len(got.Records[0].Underfunded)
	notice := fmt.Sprintf("To stay under %d bytes, this text shortens records[0].underfunded to %d of 300 entries; structuredContent has every entry.", mcpTextBudget, shown)
	if len(text) > mcpTextBudget || got.Records[0].Month != "2026-11" || shown == 0 || shown >= 300 || !slices.Equal(got.Notices, []string{notice}) {
		t.Errorf("text of %d bytes keeps %d entries with notices %q; want under %d bytes and the notice %q", len(text), shown, got.Notices, mcpTextBudget, notice)
	}
}

// TestCommandLinesInMessagesBecomeToolCalls checks that the reversals a
// failed month write names become months_assign calls with the plan and
// write flags dropped, joined by ", then", that the command line keeps
// its text, and that a value reading like a command is left alone.
func TestCommandLinesInMessagesBecomeToolCalls(t *testing.T) {
	fund := compiledTool(t, "months fund")
	hint := &commandHint{commands: [][]string{
		{"months", "assign", "c1", "5.00", "--subtract", "--plan", "p", "--month", "2026-11", "--allow-writes"},
		{"months", "assign", "c2", "0.50", "--add", "--plan", "p", "--month", "2026-11", "--allow-writes"},
	}}
	err := fmt.Errorf("write 3 of 3, %s: boom; 2 writes already applied, reverse with: %w", "ynab months fund --all", hint)
	if want := "write 3 of 3, ynab months fund --all: boom; 2 writes already applied, reverse with: " +
		"ynab months assign c1 5.00 --subtract --plan p --month 2026-11 --allow-writes && " +
		"ynab months assign c2 0.50 --add --plan p --month 2026-11 --allow-writes"; err.Error() != want {
		t.Errorf("command line text =\n%s\nwant\n%s", err, want)
	}
	want := "write 3 of 3, ynab months fund --all: boom; 2 writes already applied, reverse with: " +
		`months_assign {"category":"c1","amount":5.00,"month":"2026-11","subtract":true}, then ` +
		`months_assign {"category":"c2","amount":0.50,"month":"2026-11","add":true}`
	if got := fund.message(err); got != want {
		t.Errorf("message =\n%s\nwant\n%s", got, want)
	}
}

// TestAPanickingCommandBecomesAnErrorResult runs plans_status with no
// clock, so the command panics, and checks that the call returns an
// internal_error result, logs the stack, and leaves the server serving.
func TestAPanickingCommandBecomesAnErrorResult(t *testing.T) {
	var log bytes.Buffer
	s := &mcpServer{deps: dependencies{}, log: &callLog{w: &log}, running: map[*mcp.CallToolRequest]time.Time{}}
	status := compiledTool(t, "plans status")
	request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "plans_status", Arguments: json.RawMessage(`{}`)}}
	for range 2 {
		result, err := s.handler(status)(t.Context(), request)
		if err != nil || !result.IsError {
			t.Fatalf("result = %+v, %v; want an error result", result, err)
		}
		if text := result.Content[0].(*mcp.TextContent).Text; !strings.HasPrefix(text, "internal_error: the server failed while running the command") {
			t.Errorf("text = %q", text)
		}
	}
	if !strings.Contains(log.String(), "plans_status panicked:") || !strings.Contains(log.String(), "goroutine") {
		t.Errorf("log lacks the panic and its stack:\n%s", log.String())
	}
}

// TestAFailedBulkWriteKeepsItsTextUnderTheBudget checks that a partial
// write's failure keeps its error and notices whole, cuts the applied
// records to fit, and names the first ones it leaves out.
func TestAFailedBulkWriteKeepsItsTextUnderTheBudget(t *testing.T) {
	update := compiledTool(t, "transactions update")
	run := &mcpRun{err: status.CommandFailure(errors.New("batch 2 of 2 failed after 100 transactions were applied: boom"))}
	for i := range 100 {
		fmt.Fprintf(&run.stdout, `{"id":"t%03d","memo":%q}`+"\n", i, strings.Repeat("m", 300))
	}
	run.stderr.WriteString("batch 1 of 2: 100 transactions\n")
	text := update.result(mcpCall{}, run).Content[0].(*mcp.TextContent).Text
	if len(text) > mcpTextBudget || !strings.HasPrefix(text, "rejected: batch 2 of 2 failed") || !strings.HasSuffix(text, "\nNotice: batch 1 of 2: 100 transactions") {
		t.Fatalf("text of %d bytes:\n%.300s", len(text), text)
	}
	_, rest, _ := strings.Cut(text, "the first IDs: ")
	first, _, _ := strings.Cut(rest, " ")
	if !strings.Contains(text, "more applied records are left out") || !strings.HasPrefix(first, "t0") || strings.Contains(text, `"id":"`+first+`"`) {
		t.Errorf("text does not name the first record it leaves out (%q):\n%.400s", first, text)
	}
}
