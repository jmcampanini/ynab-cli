package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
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

func compact(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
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

// TestPlansGetReadsThePlanFresh checks that plans_get reports the plan as
// it is after a write, not as it was when the server started.
func TestPlansGetReadsThePlanFresh(t *testing.T) {
	f := newMCPFixture(t, "")
	modified := func() string {
		t.Helper()
		var got struct {
			Records []struct {
				LastModifiedOn string `json:"last_modified_on"`
			} `json:"records"`
		}
		if err := json.Unmarshal([]byte(resultText(t, f.call(t, "plans_get", `{}`))), &got); err != nil || len(got.Records) != 1 {
			t.Fatalf("plans_get: %v %+v", err, got)
		}
		return got.Records[0].LastModifiedOn
	}
	before := modified()
	if result := f.call(t, "payees_create", `{"name":"Fresh Plan Check"}`); result.IsError {
		t.Fatal(resultText(t, result))
	}
	if after := modified(); after == before {
		t.Errorf("plans_get still reports last_modified_on %s after a write", after)
	}
}

// TestAnUnsupportedRevisionGetsAJSONRPCError checks that a request naming
// a protocol revision the server does not speak gets the JSON-RPC
// UnsupportedProtocolVersionError with the revisions it does speak.
func TestAnUnsupportedRevisionGetsAJSONRPCError(t *testing.T) {
	f := newMCPFixture(t, "")
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	for _, version := range []string{"2024-01-01", "2099-01-01"} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url, strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("MCP-Protocol-Version", version)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ID    int `json:"id"`
			Error struct {
				Code int `json:"code"`
				Data struct {
					Supported []string `json:"supported"`
				} `json:"data"`
			} `json:"error"`
		}
		err = json.NewDecoder(response.Body).Decode(&reply)
		_ = response.Body.Close()
		if err != nil || response.StatusCode != http.StatusBadRequest || reply.ID != 7 || reply.Error.Code != -32022 || !slices.Contains(reply.Error.Data.Supported, "2026-07-28") {
			t.Errorf("version %s: status %d, reply %+v, decode error %v", version, response.StatusCode, reply, err)
		}
	}
}

// TestShutdownLetsCallsFinishAndNamesTheOnesItCuts checks that a shutdown
// waits for a call in flight within the grace period, and past it closes
// the connection after reporting the cut.
func TestShutdownLetsCallsFinishAndNamesTheOnesItCuts(t *testing.T) {
	for _, test := range []struct {
		name    string
		work    time.Duration
		wantCut bool
	}{{"finishes", 20 * time.Millisecond, false}, {"cut", time.Second, true}} {
		t.Run(test.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			server := &http.Server{Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-time.After(test.work):
				case <-r.Context().Done():
				}
			})}
			ctx, stop := context.WithCancel(t.Context())
			cut := false
			done := make(chan error, 1)
			go func() { done <- serve(ctx, server, listener, 200*time.Millisecond, func() { cut = true }) }()
			go func() { _, _ = http.Get("http://" + listener.Addr().String()) }()
			<-started
			stop()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if cut != test.wantCut {
				t.Errorf("cut = %t, want %t", cut, test.wantCut)
			}
		})
	}
}
