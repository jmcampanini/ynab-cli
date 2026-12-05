package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
	"github.com/jmcampanini/ynab-cli/internal/status"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpFixture is 'ynab mcp' running against an in-process fake YNAB API,
// with an MCP client connected to it over Streamable HTTP.
type mcpFixture struct {
	deps    dependencies
	fake    *fakeynab.Server
	fakeURL string
	url     string
	session *mcp.ClientSession
	tools   map[string]*mcp.Tool
}

// syncBuffer is a writer the server's goroutines may share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newMCPFixture(t *testing.T, protocol string) *mcpFixture {
	t.Helper()
	now := time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC)
	fake := fakeynab.New(fakeynab.Options{Now: now})
	api := httptest.NewServer(fake)
	t.Cleanup(api.Close)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("YNAB_TOKEN", "fake-token")
	t.Setenv("YNAB_PLAN", "Household")
	t.Setenv("YNAB_ALLOW_WRITES", "")
	if err := os.Unsetenv("YNAB_ALLOW_WRITES"); err != nil {
		t.Fatal(err)
	}
	f := &mcpFixture{
		fake:    fake,
		fakeURL: api.URL,
		deps: dependencies{
			baseURL:    api.URL + "/v1",
			isTerminal: func(io.Writer) bool { return false },
			lookupEnv:  func(string) string { return "" },
			now:        func() time.Time { return now },
		},
	}

	root := newRoot(f.deps)
	root.SetArgs([]string{"mcp", "--listen", "127.0.0.1:0"})
	var stderr syncBuffer
	root.SetOut(io.Discard)
	root.SetErr(&stderr)
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(t.Context()) }()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Errorf("ynab mcp exited with %v; stderr:\n%s", err, stderr.String())
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for f.url == "" {
		if _, rest, ok := strings.Cut(stderr.String(), `serving plan "Household" on `); ok {
			f.url, _, _ = strings.Cut(rest, "\n")
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ynab mcp did not start; stderr:\n%s", stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "parity-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.url}, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	f.session = session
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.tools = map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		f.tools[tool.Name] = tool
	}
	return f
}

// toolOutput is a successful result as the text content carries it, with
// each record's bytes as the server wrote them.
type toolOutput struct {
	Summary string            `json:"summary"`
	HasMore *bool             `json:"hasMore"`
	Notices []string          `json:"notices"`
	Records []json.RawMessage `json:"records"`
}

func (f *mcpFixture) call(t *testing.T, tool, args string) *mcp.CallToolResult {
	t.Helper()
	result, err := f.session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(args)})
	if err != nil {
		t.Fatalf("%s %s: protocol error %v", tool, args, err)
	}
	return result
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("result has %d content blocks, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("result content is %T, want text", result.Content[0])
	}
	return text.Text
}

// cliRun is one run of the CLI on the fixture's fake.
type cliRun struct {
	stdout, stderr string
	err            error
}

func (f *mcpFixture) cli(args []string) cliRun {
	root := newRoot(f.deps)
	var stdout, stderr bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	err := root.Execute()
	return cliRun{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

// cliRecords reads --json or --jsonl output into each record's bytes.
func cliRecords(t *testing.T, args []string, stdout string) []json.RawMessage {
	t.Helper()
	if slices.Contains(args, "--json") {
		var envelope struct {
			Records []json.RawMessage `json:"records"`
		}
		if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
			t.Fatalf("ynab %s: %v", strings.Join(args, " "), err)
		}
		return envelope.Records
	}
	var records []json.RawMessage
	for line := range strings.Lines(stdout) {
		records = append(records, json.RawMessage(strings.TrimSpace(line)))
	}
	return records
}

func (f *mcpFixture) get(t *testing.T, path string) []byte {
	t.Helper()
	response, err := http.Get(f.fakeURL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// requests counts the requests since the last reset that could change
// the fake's state, and those to the plans endpoint.
func (f *mcpFixture) requests(t *testing.T) (writes, plans int) {
	t.Helper()
	var log []struct {
		Method string `json:"method"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(f.get(t, "/_fake/requests"), &log); err != nil {
		t.Fatal(err)
	}
	for _, request := range log {
		if request.Method != http.MethodGet {
			writes++
		}
		if request.Path == "/v1/plans" {
			plans++
		}
	}
	return writes, plans
}

// parityCase is one tool call and the same request as a command line.
type parityCase struct {
	tool string
	args string
	// cli is the command line that makes the same request with the
	// machine format a script would use.
	cli []string
	// skip is how many of the command's records the call's offset skips.
	skip int
	// wantError is the call's whole error text when it must fail.
	wantError string
	// wantStatus is the command's exit status when the call must fail.
	wantStatus int
}

// unapprovedID is a seeded Visa Rewards transaction awaiting approval.
const unapprovedID = "00000006-0000-4000-8000-00000000010e"

var parityCases = []parityCase{
	{tool: "plans_status", args: `{}`, cli: []string{"plans", "status", "--json"}},
	{tool: "plans_status", args: `{"month":"2026-12"}`, cli: []string{"plans", "status", "--json", "--month", "2026-12"}},

	{tool: "categories_list", args: `{}`, cli: []string{"categories", "list", "--json", "--limit", "40"}},
	{tool: "categories_list", args: `{"month":"2026-12","hidden":true,"limit":10,"offset":5}`,
		cli: []string{"categories", "list", "--json", "--month", "2026-12", "--hidden", "--limit", "15"}, skip: 5},
	{tool: "category_groups_list", args: `{"hidden":true}`, cli: []string{"category-groups", "list", "--json", "--hidden", "--limit", "40"}},
	{tool: "accounts_list", args: `{"closed":true}`, cli: []string{"accounts", "list", "--json", "--closed", "--limit", "40"}},
	{tool: "transactions_get", args: `{"id":"` + unapprovedID + `"}`, cli: []string{"transactions", "get", unapprovedID, "--json"}},
	{tool: "transactions_get", args: `{"id":"00000006-0000-4000-8000-ffffffffffff"}`, cli: []string{"transactions", "get", "00000006-0000-4000-8000-ffffffffffff", "--json"},
		wantStatus: status.ExitFailure, wantError: "api_error: not found: Transaction 00000006-0000-4000-8000-ffffffffffff not found"},

	{tool: "transactions_list", args: `{}`, cli: []string{"transactions", "list", "--json", "--limit", "40"}},
	{tool: "transactions_list", args: `{"since":"2026-11-01","category":"Groceries","limit":3,"offset":2}`,
		cli: []string{"transactions", "list", "--json", "--since", "2026-11-01", "--category", "Groceries", "--limit", "5"}, skip: 2},
	{tool: "transactions_list", args: `{"unapproved":true,"min_amount":-50,"max_amount":0,"cleared":"uncleared"}`,
		cli: []string{"transactions", "list", "--json", "--unapproved", "--min", "-50", "--max", "0", "--cleared", "uncleared", "--limit", "40"}},
	{tool: "transactions_list", args: `{"all":true,"account":"checking","month":"2026-10"}`,
		cli: []string{"transactions", "list", "--json", "--all", "--account", "checking", "--month", "2026-10"}},
	{tool: "transactions_list", args: `{"payee":"Nobody Ever"}`,
		cli: []string{"transactions", "list", "--json", "--payee", "Nobody Ever"}, wantStatus: status.ExitFailure,
		wantError: `rejected: payee "Nobody Ever" not found; closest names: "City Water", "Uber", "Old Gym", "Corner Deli", "Home Depot"`},

	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-12.34,"payee":"Brand New Bakery","category":"Groceries","memo":"rolls","dry_run":true}`,
		cli: []string{"transactions", "create", "--jsonl", "--account", "Checking", "--date", "today", "--amount", "-12.34", "--payee", "Brand New Bakery", "--category", "Groceries", "--memo", "rolls", "--dry-run"}},
	{tool: "transactions_create", args: `{"account":"Visa Rewards","date":"yesterday","amount":-100,"payee":"Costco","approved":true,"splits":[{"category":"Groceries","amount":-60},{"category":"Household Supplies","amount":-40,"memo":"towels: paper"}]}`,
		cli: []string{"transactions", "create", "--jsonl", "--allow-writes", "--account", "Visa Rewards", "--date", "yesterday", "--amount", "-100", "--payee", "Costco", "--approved", "--split", "Groceries=-60", "--split", "Household Supplies=-40:towels: paper"}},
	{tool: "transactions_create", args: `{"account":"Checking","date":"2026-11-20","amount":-50,"transfer_to":"Savings","cleared":"cleared"}`,
		cli: []string{"transactions", "create", "--jsonl", "--allow-writes", "--account", "Checking", "--date", "2026-11-20", "--amount", "-50", "--transfer-to", "Savings", "--cleared", "cleared"}},
	{tool: "transactions_create", args: `{"account":"Checking","date":"today","amount":-10,"category":"Groceries","splits":[{"category":"Groceries","amount":-6},{"category":"Coffee","amount":-4}]}`,
		cli: []string{"transactions", "create", "--jsonl", "--allow-writes", "--account", "Checking", "--date", "today", "--amount", "-10", "--category", "Groceries", "--split", "Groceries=-6", "--split", "Coffee=-4"}, wantStatus: status.ExitFailure,
		wantError: "rejected: splits and category cannot be combined; a split's lines carry the categories"},

	{tool: "transactions_approve", args: `{"all_unapproved":true,"dry_run":true}`,
		cli: []string{"transactions", "approve", "--jsonl", "--all-unapproved", "--dry-run"}},
	{tool: "transactions_approve", args: `{"all_unapproved":true,"account":"Visa Rewards"}`,
		cli: []string{"transactions", "approve", "--jsonl", "--allow-writes", "--all-unapproved", "--account", "Visa Rewards"}},
	{tool: "transactions_approve", args: `{"ids":["` + unapprovedID + `"]}`,
		cli: []string{"transactions", "approve", "--jsonl", "--allow-writes", unapprovedID}},
	{tool: "transactions_approve", args: `{}`, cli: []string{"transactions", "approve", "--jsonl", "--allow-writes"}, wantStatus: status.ExitFailure,
		wantError: "rejected: give at least one transaction ID or all_unapproved"},

	{tool: "categories_get", args: `{"category":"groceries"}`, cli: []string{"categories", "get", "groceries", "--json"}},
	{tool: "categories_get", args: `{"category":"Bills: Electric","month":"2026-12"}`, cli: []string{"categories", "get", "Bills: Electric", "--month", "2026-12", "--json"}},
	{tool: "categories_get", args: `{"category":"Grocerys"}`, cli: []string{"categories", "get", "Grocerys", "--json"}, wantStatus: status.ExitFailure,
		wantError: `rejected: category "Grocerys" not found; closest names: "Everyday: Groceries", "Bills: Rent", "Bills: Electric", "Bills: Water", "Bills: Phone"`},

	{tool: "categories_update", args: `{"category":"Groceries","target_amount":600,"dry_run":true}`,
		cli: []string{"categories", "update", "Groceries", "--jsonl", "--target", "600", "--dry-run"}},
	{tool: "categories_update", args: `{"category":"Bills: Internet","name":"Fiber","note":"","needs_whole_amount":false}`,
		cli: []string{"categories", "update", "Bills: Internet", "--jsonl", "--allow-writes", "--name", "Fiber", "--note", "", "--needs-whole-amount=false"}},
	{tool: "categories_update", args: `{"category":"Vacation","no_target":true,"target_amount":5}`,
		cli: []string{"categories", "update", "Vacation", "--jsonl", "--allow-writes", "--no-target", "--target", "5"}, wantStatus: status.ExitUsage,
		wantError: "invalid_arguments: no_target and target_amount cannot be combined; give one"},

	{tool: "months_fund", args: `{"all_underfunded":true,"force":true,"dry_run":true}`,
		cli: []string{"months", "fund", "--jsonl", "--all-underfunded", "--force", "--dry-run"}},
	{tool: "months_fund", args: `{"categories":["Bills: Electric","Groceries"],"from":"Emergency Fund"}`,
		cli: []string{"months", "fund", "--jsonl", "--allow-writes", "Bills: Electric", "Groceries", "--from", "Emergency Fund"}},
	{tool: "months_fund", args: `{"categories":["Rent"],"dry_run":true}`,
		cli: []string{"months", "fund", "--jsonl", "Rent", "--dry-run"}},
	{tool: "months_fund", args: `{"categories":["Bills: Electric"],"month":"2026-12","dry_run":true}`,
		cli: []string{"months", "fund", "--jsonl", "Bills: Electric", "--month", "2026-12", "--dry-run"}},
	{tool: "months_fund", args: `{"all_underfunded":true}`,
		cli: []string{"months", "fund", "--jsonl", "--allow-writes", "--all-underfunded"}, wantStatus: status.ExitFailure,
		wantError: "rejected: no money moved: ready to assign has $1,501.53 available in 2026-11, less than the $11,545.62 needed; fund fewer categories, or take it from another source with from; force takes it anyway and leaves ready to assign negative"},

	{tool: "reports_spending", args: `{}`, cli: []string{"reports", "spending", "--json", "--limit", "40"}},
	{tool: "reports_spending", args: `{"by":"payee","since":"2026-09-01","until":"2026-10-31","limit":5}`,
		cli: []string{"reports", "spending", "--json", "--by", "payee", "--since", "2026-09-01", "--until", "2026-10-31", "--limit", "5"}},
	{tool: "reports_spending", args: `{"month":"2026-10","since":"2026-10-01"}`,
		cli: []string{"reports", "spending", "--json", "--month", "2026-10", "--since", "2026-10-01"}, wantStatus: status.ExitUsage,
		wantError: "invalid_arguments: month and since cannot be combined; give one"},
}

// TestEveryToolMatchesItsCommand calls every exposed tool through a real
// MCP client and checks the result against the same request made on the
// command line: the same records, summary, and notices, or a failure of
// the matching kind. It also checks each result against the tool's
// output schema and each tool's readOnlyHint against the writes the fake
// received. Every exposed tool needs a read or dry-run case, and every
// write tool also a case that writes.
func TestEveryToolMatchesItsCommand(t *testing.T) {
	f := newMCPFixture(t, "")
	covered := map[string][]string{}
	for _, c := range parityCases {
		t.Run(c.tool+" "+c.args, func(t *testing.T) {
			tool, ok := f.tools[c.tool]
			if !ok {
				t.Fatalf("tools/list lacks %s", c.tool)
			}
			f.fake.Reset()
			seed := f.get(t, "/_fake/state")
			result := f.call(t, c.tool, c.args)
			text := resultText(t, result)
			writes, plans := f.requests(t)
			if plans > 0 {
				t.Errorf("the call asked the plans endpoint %d times; the server resolved the plan at start", plans)
			}
			f.fake.Reset()
			run := f.cli(c.cli)

			if c.wantError != "" {
				covered[c.tool] = append(covered[c.tool], "error")
				if !result.IsError || text != c.wantError {
					t.Errorf("result = isError %t, %q\nwant the error %q", result.IsError, text, c.wantError)
				}
				if got := status.Code(run.err); got != c.wantStatus {
					t.Errorf("ynab %s exited %d (%v), want %d", strings.Join(c.cli, " "), got, run.err, c.wantStatus)
				}
				return
			}
			if result.IsError {
				t.Fatalf("result is an error: %s", text)
			}
			if run.err != nil {
				t.Fatalf("ynab %s: %v\n%s", strings.Join(c.cli, " "), run.err, run.stderr)
			}

			var got toolOutput
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatalf("text content is not the result JSON: %v\n%s", err, text)
			}
			want := cliRecords(t, c.cli, run.stdout)[c.skip:]
			if len(got.Records) != len(want) {
				t.Fatalf("records = %d, ynab %s printed %d after skipping %d", len(got.Records), strings.Join(c.cli, " "), len(want), c.skip)
			}
			for i := range want {
				if !bytes.Equal(compact(t, got.Records[i]), compact(t, want[i])) {
					t.Errorf("record %d =\n%s\nynab printed\n%s", i, got.Records[i], want[i])
				}
			}
			checkAgainstOutputSchema(t, tool, text, result.StructuredContent)
			checkNotices(t, got.Notices, run.stderr, got.Summary)
			if got.Summary == "" && (!tool.Annotations.ReadOnlyHint || got.HasMore != nil) {
				t.Errorf("a write or collection tool returned no summary")
			}
			if got.Summary != "" {
				f.fake.Reset()
				human := f.cli(slices.DeleteFunc(slices.Clone(c.cli), func(arg string) bool { return arg == "--json" || arg == "--jsonl" }))
				if !slices.Contains(strings.Split(human.stdout, "\n"), got.Summary) {
					t.Errorf("summary %q is not a line of the human output:\n%s", got.Summary, human.stdout)
				}
			}

			dryRun := strings.Contains(c.args, `"dry_run":true`)
			switch {
			case tool.Annotations.ReadOnlyHint:
				covered[c.tool] = append(covered[c.tool], "read")
				if writes > 0 {
					t.Errorf("readOnlyHint is true, but the call sent %d writes", writes)
				}
			case dryRun:
				covered[c.tool] = append(covered[c.tool], "dry run")
				if writes > 0 {
					t.Errorf("a dry run sent %d writes", writes)
				}
			default:
				covered[c.tool] = append(covered[c.tool], "write")
				if writes == 0 {
					t.Errorf("readOnlyHint is false, but the call sent no writes")
				}
			}
			f.fake.Reset()
			f.call(t, c.tool, c.args)
			if (tool.Annotations.ReadOnlyHint || dryRun) && !bytes.Equal(seed, f.get(t, "/_fake/state")) {
				t.Errorf("the call changed the fake's state")
			}
		})
	}

	for name, entry := range mcpRegistry {
		if _, ok := entry.(mcpExposed); !ok {
			continue
		}
		tool := mcpToolName(name)
		kinds := covered[tool]
		if f.tools[tool].Annotations.ReadOnlyHint {
			if !slices.Contains(kinds, "read") {
				t.Errorf("%s has no successful case", tool)
			}
			continue
		}
		if !slices.Contains(kinds, "dry run") || !slices.Contains(kinds, "write") {
			t.Errorf("%s has cases %v; a write tool needs a dry run and a write", tool, kinds)
		}
	}
}

func compact(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// checkAgainstOutputSchema validates the result against the tool's
// outputSchema as the client listed it, and checks that structuredContent
// and the text content carry the same value.
func checkAgainstOutputSchema(t *testing.T, tool *mcp.Tool, text string, structured any) {
	t.Helper()
	raw, err := json.Marshal(tool.OutputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(fromText); err != nil {
		t.Errorf("result does not match the output schema: %v", err)
	}
	encoded, err := json.Marshal(structured)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &fromStructured); err != nil {
		t.Fatal(err)
	}
	if !jsonschema.Equal(fromText, fromStructured) {
		t.Errorf("structuredContent differs from the text content:\n%s\n%s", encoded, text)
	}
}

// checkNotices compares the notices with what the command wrote to
// stderr, apart from the summary line and the CLI's own truncation note,
// which a notice about paging replaces.
func checkNotices(t *testing.T, notices []string, stderr, summary string) {
	t.Helper()
	var want []string
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if line != "" && line != summary && !strings.HasPrefix(line, "more records exist") {
			want = append(want, line)
		}
	}
	got := slices.DeleteFunc(slices.Clone(notices), func(notice string) bool { return strings.HasPrefix(notice, "More records match") })
	if !slices.Equal(got, want) {
		t.Errorf("notices = %q, the command's stderr had %q", got, want)
	}
}

// TestTheServerSpeaksBothProtocolEras lists and calls the tools through a
// client that negotiates 2025-11-25 with the initialize handshake, as pi
// does by default, and one that uses 2026-07-28 without it.
func TestTheServerSpeaksBothProtocolEras(t *testing.T) {
	for _, protocol := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(protocol, func(t *testing.T) {
			f := newMCPFixture(t, protocol)
			var names []string
			for name := range f.tools {
				names = append(names, name)
			}
			slices.Sort(names)
			want := []string{"accounts_list", "categories_get", "categories_list", "categories_update", "category_groups_list", "months_fund", "plans_status",
				"reports_spending", "transactions_approve", "transactions_create", "transactions_get", "transactions_list"}
			if !slices.Equal(names, want) {
				t.Errorf("tools = %v, want %v", names, want)
			}
			if result := f.call(t, "plans_status", `{}`); result.IsError {
				t.Errorf("plans_status failed: %s", resultText(t, result))
			}
		})
	}
}

// TestConcurrentCallsKeepTheirOwnOutput runs calls to different tools at
// the same time and checks each against the same call made alone, so no
// two calls share flags, buffers, or a summary.
func TestConcurrentCallsKeepTheirOwnOutput(t *testing.T) {
	f := newMCPFixture(t, "")
	calls := [][2]string{
		{"transactions_list", `{"account":"Checking","limit":5}`},
		{"transactions_list", `{"account":"Visa Rewards","limit":7,"memo":"a"}`},
		{"reports_spending", `{"by":"payee"}`},
		{"reports_spending", `{"month":"2026-10"}`},
		{"categories_get", `{"category":"Groceries"}`},
		{"categories_get", `{"category":"Bills: Electric","month":"2026-12"}`},
		{"plans_status", `{}`},
		{"transactions_approve", `{"all_unapproved":true,"dry_run":true}`},
	}
	alone := make([]string, len(calls))
	for i, call := range calls {
		alone[i] = resultText(t, f.call(t, call[0], call[1]))
	}

	var wg sync.WaitGroup
	together := make([][]string, 4)
	for round := range together {
		together[round] = make([]string, len(calls))
		for i, call := range calls {
			wg.Go(func() {
				result, err := f.session.CallTool(t.Context(), &mcp.CallToolParams{Name: call[0], Arguments: json.RawMessage(call[1])})
				if err != nil {
					together[round][i] = err.Error()
					return
				}
				together[round][i] = result.Content[0].(*mcp.TextContent).Text
			})
		}
	}
	wg.Wait()
	for round := range together {
		for i := range calls {
			if together[round][i] != alone[i] {
				t.Errorf("%s %s in round %d =\n%s\nalone it returned\n%s", calls[i][0], calls[i][1], round, together[round][i], alone[i])
			}
		}
	}
}

// TestTheServerRefusesForeignOriginsAndGet checks the transport rules a
// client cannot see through the SDK: a browser origin other than a
// loopback one is refused before any MCP handling, and GET is not served.
func TestTheServerRefusesForeignOriginsAndGet(t *testing.T) {
	f := newMCPFixture(t, "")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	post := func(origin string) int {
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	for origin, want := range map[string]int{
		"":                          http.StatusOK,
		"http://localhost:3000":     http.StatusOK,
		"http://127.0.0.1:8080":     http.StatusOK,
		"http://[::1]":              http.StatusOK,
		"https://attacker.example":  http.StatusForbidden,
		"http://localhost.evil.com": http.StatusForbidden,
		"null":                      http.StatusForbidden,
	} {
		if got := post(origin); got != want {
			t.Errorf("POST with Origin %q = %d, want %d", origin, got, want)
		}
	}
	response, err := client.Get(f.url)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d, want 405", response.StatusCode)
	}
	other, err := client.Get(strings.TrimSuffix(f.url, mcpEndpoint) + "/other")
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Body.Close()
	if other.StatusCode != http.StatusNotFound {
		t.Errorf("GET /other = %d, want 404", other.StatusCode)
	}
}

// TestTheServerFailsBeforeListeningWithoutAPlan checks that startup
// resolves the plan and fails with a command failure when it cannot.
func TestTheServerFailsBeforeListeningWithoutAPlan(t *testing.T) {
	f := newMCPFixture(t, "")
	t.Setenv("YNAB_PLAN", "No Such Plan")
	run := f.cli([]string{"mcp", "--listen", "127.0.0.1:0"})
	if status.Code(run.err) != status.ExitFailure || !strings.Contains(run.err.Error(), `plan "No Such Plan" not found`) {
		t.Errorf("ynab mcp with an unknown plan = %v, want exit 1 naming the plan", run.err)
	}
	if strings.Contains(run.stderr, "serving plan") {
		t.Errorf("the server listened before resolving the plan:\n%s", run.stderr)
	}
}

// TestDetailsCarryTheSummaryNumbers checks the numbers behind summaries
// against values read off the seed by hand: a report's totals and rows
// over its whole range, the count and dates a month and since overlap to,
// with limit 0 returning only the counts, and a fund's source balance and
// assigned change.
func TestDetailsCarryTheSummaryNumbers(t *testing.T) {
	f := newMCPFixture(t, "")
	tests := []struct{ tool, args, want string }{
		{"reports_spending", `{"month":"2026-10","limit":1}`,
			`{"details":{"transactions":63,"outflows":-5492.54,"inflows":6080.57,"net":588.03,"since":"2026-10-01","until":"2026-10-31"},"matched":22,"returned":1}`},
		{"transactions_list", `{"month":"2026-10","since":"2026-10-15","limit":0}`,
			`{"details":{"total":-524.42,"matching_lines_only":false,"since":"2026-10-15","until":"2026-10-31"},"matched":37,"returned":0}`},
		{"months_fund", `{"categories":["Coffee"],"dry_run":true}`,
			`{"details":{"month":"2026-11","total":15.00,"source":{"name":"ready to assign","available_before":1501.53,"available_after":1486.53},"changes":[{"id":"00000004-0000-4000-8000-000000000019","name":"Savings Goals: Coffee","assigned_before":60.00,"assigned_after":75.00,"change":15.00}]}}`},
	}
	for _, test := range tests {
		f.fake.Reset()
		var got struct {
			Details  json.RawMessage `json:"details"`
			Matched  *int            `json:"matched,omitempty"`
			Returned *int            `json:"returned,omitempty"`
		}
		if err := json.Unmarshal([]byte(resultText(t, f.call(t, test.tool, test.args))), &got); err != nil {
			t.Fatal(err)
		}
		counts, _ := json.Marshal(got)
		if !bytes.Equal(compact(t, counts), compact(t, json.RawMessage(test.want))) {
			t.Errorf("%s %s details and counts =\n%s\nwant\n%s", test.tool, test.args, counts, test.want)
		}
	}
}

// TestLargeResultsKeepTheirTextUnderTheBudget asks for the whole register
// and checks that the text stops under the budget with the offset of the
// first record it leaves out, while structuredContent has every record.
func TestLargeResultsKeepTheirTextUnderTheBudget(t *testing.T) {
	f := newMCPFixture(t, "")
	result := f.call(t, "transactions_list", `{"all":true}`)
	text := resultText(t, result)
	if len(text) > mcpTextBudget {
		t.Fatalf("text is %d bytes, over the %d budget", len(text), mcpTextBudget)
	}
	var cut toolOutput
	var next struct {
		NextOffset int `json:"nextOffset"`
	}
	if err := json.Unmarshal([]byte(text), &cut); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(text), &next); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var full toolOutput
	if err := json.Unmarshal(encoded, &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Records) < 200 || cut.HasMore == nil || !*cut.HasMore || next.NextOffset != len(cut.Records) || len(cut.Records) == 0 {
		t.Fatalf("structured has %d records; text has %d with hasMore %v and nextOffset %d", len(full.Records), len(cut.Records), cut.HasMore, next.NextOffset)
	}
	page := resultText(t, f.call(t, "transactions_list", fmt.Sprintf(`{"all":true,"offset":%d}`, next.NextOffset)))
	var second toolOutput
	if err := json.Unmarshal([]byte(page), &second); err != nil {
		t.Fatal(err)
	}
	var first, wanted any
	if json.Unmarshal(second.Records[0], &first) != nil || json.Unmarshal(full.Records[next.NextOffset], &wanted) != nil || !jsonschema.Equal(first, wanted) {
		t.Errorf("the page at nextOffset starts with %s, want %s", second.Records[0], full.Records[next.NextOffset])
	}
}
