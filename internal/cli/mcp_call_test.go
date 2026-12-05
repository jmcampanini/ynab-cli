package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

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
	}
	for _, test := range tests {
		if got := errorCategory(test.err); got != test.want {
			t.Errorf("errorCategory(%v) = %s, want %s", test.err, got, test.want)
		}
	}
}

// TestFailuresUseArgumentNames rewrites the flags a command's message
// names into the tool's argument names, keeps unknown flags, and leaves a
// quoted ynab command line as written.
func TestFailuresUseArgumentNames(t *testing.T) {
	fund := compiledTool(t, "months fund")
	update := compiledTool(t, "categories update")
	tests := []struct {
		spec    mcpSpec
		message string
		want    string
	}{
		{fund, "give categories or --all-underfunded, not both", "give categories or all_underfunded, not both"},
		{fund, "no money moved: ready to assign has $5.00 available in 2026-11, less than the $9.00 needed; fund fewer categories, or take it from another source with --from; --force takes it anyway and leaves ready to assign negative",
			"no money moved: ready to assign has $5.00 available in 2026-11, less than the $9.00 needed; fund fewer categories, or take it from another source with from; force takes it anyway and leaves ready to assign negative"},
		{fund, "write 2 of 2: boom; 1 write already applied, reverse with: ynab months assign c1 5.00 --subtract --plan p --month 2026-11 --allow-writes; --from was ignored",
			"write 2 of 2: boom; 1 write already applied, reverse with: ynab months assign c1 5.00 --subtract --plan p --month 2026-11 --allow-writes; from was ignored"},
		{update, "--target-frequency requires --target", "target_frequency requires target_amount"},
		{update, "--unknown-flag stays", "--unknown-flag stays"},
	}
	for _, test := range tests {
		if got := test.spec.argumentWords(test.message); got != test.want {
			t.Errorf("argumentWords(%q) =\n%q\nwant\n%q", test.message, got, test.want)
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
// records do not fit the text budget keeps the records that fit and names
// the rest by id, while the structured result keeps every record.
func TestLargeWriteResultsListWhatTheTextLeavesOut(t *testing.T) {
	approve := compiledTool(t, "transactions approve")
	run := &mcpRun{note: runNote{summary: "approved 120 transactions"}}
	var ids []string
	for i := range 120 {
		id := fmt.Sprintf("t%03d", i)
		ids = append(ids, id)
		fmt.Fprintf(&run.stdout, `{"id":%q,"memo":%q,"approved":true}`+"\n", id, strings.Repeat("m", 200))
	}
	result := approve.result(mcpCall{}, run)
	if got := len(result.StructuredContent.(mcpResult).Records); got != 120 {
		t.Fatalf("structured result has %d records, want 120", got)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	var cut struct {
		Records    []json.RawMessage `json:"records"`
		OmittedIDs []string          `json:"omittedIds"`
	}
	if err := json.Unmarshal([]byte(text), &cut); err != nil {
		t.Fatal(err)
	}
	if len(text) > mcpTextBudget || len(cut.Records) == 0 || !slices.Equal(cut.OmittedIDs, ids[len(cut.Records):]) {
		t.Errorf("text of %d bytes keeps %d records and omits %v; want under %d bytes with the rest of %v", len(text), len(cut.Records), cut.OmittedIDs, mcpTextBudget, ids)
	}
}
