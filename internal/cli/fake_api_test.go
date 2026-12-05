package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
	"github.com/spf13/cobra"
)

// fakeSession runs the CLI against an in-process fake YNAB API.
type fakeSession struct {
	covered map[string]bool
	deps    dependencies
	url     string
}

func newFakeSession(t *testing.T) *fakeSession {
	t.Helper()
	now := time.Date(2026, time.September, 15, 12, 0, 0, 0, time.UTC)
	server := httptest.NewServer(fakeynab.New(fakeynab.Options{Now: now}))
	t.Cleanup(server.Close)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("YNAB_TOKEN", "fake-token")
	t.Setenv("YNAB_PLAN", "Household")
	t.Setenv("YNAB_ALLOW_WRITES", "")
	if err := os.Unsetenv("YNAB_ALLOW_WRITES"); err != nil {
		t.Fatal(err)
	}
	return &fakeSession{
		covered: map[string]bool{},
		url:     server.URL,
		deps: dependencies{
			baseURL:    server.URL + "/v1",
			isTerminal: func(io.Writer) bool { return false },
			lookupEnv:  func(string) string { return "" },
			now:        func() time.Time { return now },
		},
	}
}

// run executes one command line, records the leaf it reached, and fails
// the test unless it succeeds and prints every wanted fragment.
func (s *fakeSession) run(t *testing.T, args []string, want ...string) string {
	t.Helper()
	root := newRoot(s.deps)
	if leaf, _, err := root.Find(args); err == nil {
		s.covered[leaf.CommandPath()] = true
	}
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ynab %s: %v\nstderr: %s", strings.Join(args, " "), err, stderr.String())
	}
	out := stdout.String()
	for _, fragment := range want {
		if !strings.Contains(out, fragment) {
			t.Errorf("ynab %s output lacks %q:\n%s", strings.Join(args, " "), fragment, out)
		}
	}
	return out
}

// dryRun runs a --dry-run command line and checks that the fake's state
// did not change.
func (s *fakeSession) dryRun(t *testing.T, args []string, want ...string) {
	t.Helper()
	before := s.state(t)
	s.run(t, append(args, "--dry-run"), append(want, "dry run, nothing changed")...)
	if !bytes.Equal(before, s.state(t)) {
		t.Errorf("ynab %s --dry-run changed the fake's state", strings.Join(args, " "))
	}
}

func (s *fakeSession) state(t *testing.T) []byte {
	t.Helper()
	response, err := http.Get(s.url + "/_fake/state")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type fakeRecord struct {
	Account   string  `json:"account"`
	Amount    float64 `json:"amount"`
	Approved  bool    `json:"approved"`
	Assigned  float64 `json:"assigned"`
	Available float64 `json:"available"`
	Category  string  `json:"category"`
	Cleared   string  `json:"cleared"`
	FlagColor string  `json:"flag_color"`
	ID        string  `json:"id"`
	Memo      string  `json:"memo"`
	Name      string  `json:"name"`
	Payee     string  `json:"payee"`
}

func (s *fakeSession) records(t *testing.T, args ...string) []fakeRecord {
	t.Helper()
	var records []fakeRecord
	for _, line := range strings.Split(strings.TrimSpace(s.run(t, append(args, "--jsonl"))), "\n") {
		if line == "" {
			continue
		}
		var record fakeRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("ynab %s: %v in %q", strings.Join(args, " "), err, line)
		}
		records = append(records, record)
	}
	return records
}

func (s *fakeSession) one(t *testing.T, args ...string) fakeRecord {
	t.Helper()
	records := s.records(t, args...)
	if len(records) != 1 {
		t.Fatalf("ynab %s returned %d records, want 1", strings.Join(args, " "), len(records))
	}
	return records[0]
}

// leafCommands lists every runnable leaf a person can call, leaving out
// the raw api passthrough, completion, help, help topics, and the MCP
// server, which TestEveryToolMatchesItsCommand runs against the fake.
func leafCommands(root *cobra.Command) []string {
	var leaves []string
	var walk func(*cobra.Command)
	walk = func(command *cobra.Command) {
		for _, child := range command.Commands() {
			name := child.Name()
			if (command == root && slices.Contains([]string{"api", "completion", "help", "mcp"}, name)) || isHelpTopic(child) {
				continue
			}
			if child.HasSubCommands() {
				walk(child)
				continue
			}
			leaves = append(leaves, child.CommandPath())
		}
	}
	walk(root)
	return leaves
}

// TestEveryLeafCommandWorksAgainstTheFakeAPI is the coverage proof for
// the fake: every leaf command runs against it, reads and writes, and
// each write is confirmed by a later read. A new command fails this test
// until it is exercised here.
func TestEveryLeafCommandWorksAgainstTheFakeAPI(t *testing.T) {
	s := newFakeSession(t)
	w := "--allow-writes"

	s.run(t, []string{"config"}, "Household")
	s.run(t, []string{"plans", "list"}, "Household", "Side Business")
	s.run(t, []string{"plans", "get"}, "Household", "USD")
	s.run(t, []string{"plans", "status"}, "ready to assign", "overspent", "underfunded", "unapproved")
	s.run(t, []string{"accounts", "list"}, "Checking", "Visa Rewards", "Brokerage")
	s.run(t, []string{"accounts", "get", "Checking"}, "Joint account")
	s.run(t, []string{"categories", "list"}, "Groceries", "Emergency Fund")
	s.run(t, []string{"categories", "get", "Groceries", "--month", "2026-08"}, "2026-08", "NEED")
	s.run(t, []string{"category-groups", "list"}, "Bills", "Savings Goals")
	s.run(t, []string{"months", "list"}, "2026-06", "2026-10")
	s.run(t, []string{"months", "get", "2026-08"}, "Vacation month")
	s.run(t, []string{"payees", "list", "--all"}, "Costco", "Transfer : Savings")
	s.run(t, []string{"payees", "get", "Costco"}, "Costco")
	scheduled := s.records(t, "scheduled", "list")
	if len(scheduled) < 5 {
		t.Fatalf("scheduled list = %d records, want the seeded ones", len(scheduled))
	}
	s.run(t, []string{"scheduled", "get", scheduled[0].ID}, scheduled[0].ID)
	s.run(t, []string{"money-movements", "list", "--month", "current"}, "Ready to Assign")
	s.run(t, []string{"reports", "funding", "--underfunded"}, "Emergency Fund")
	s.run(t, []string{"reports", "spending", "--by", "payee"}, "Maple Street Apartments")

	register := s.records(t, "transactions", "list", "--all")
	if len(register) < 200 {
		t.Fatalf("transactions list --all = %d records, want the seeded register", len(register))
	}
	s.run(t, []string{"transactions", "get", register[0].ID}, register[0].ID)
	s.run(t, []string{"transactions", "review"}, "to approve", "to categorize")

	create := []string{"transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-12.34", "--payee", "Brand New Bakery", "--category", "Groceries", "--memo", "rolls"}
	s.dryRun(t, create, "Brand New Bakery")
	bakery := s.one(t, append(create, w)...)
	if bakery.Payee != "Brand New Bakery" || bakery.Amount != -12.34 || bakery.Category != "Groceries" {
		t.Errorf("created = %+v", bakery)
	}
	s.run(t, []string{"transactions", "list", "--payee", "Brand New Bakery"}, "rolls")
	s.one(t, "transactions", "create", "--account", "Visa Rewards", "--date", "yesterday", "--amount", "-100",
		"--payee", "Costco", "--split", "Groceries=-60", "--split", "Household Supplies=-40:towels", w)
	s.one(t, "transactions", "create", "--account", "Checking", "--date", "today", "--amount", "-50", "--transfer-to", "Savings", w)
	s.run(t, []string{"transactions", "get", bakery.ID}, "rolls")

	s.dryRun(t, []string{"transactions", "update", bakery.ID, "--memo", "bread"})
	if got := s.one(t, "transactions", "update", bakery.ID, "--memo", "bread", "--amount", "-15", w); got.Memo != "bread" || got.Amount != -15 {
		t.Errorf("updated = %+v", got)
	}
	if got := s.one(t, "transactions", "flag", "--flag", "red", bakery.ID, w); got.FlagColor != "red" {
		t.Errorf("flagged = %+v", got)
	}
	if got := s.one(t, "transactions", "clear", bakery.ID, w); got.Cleared != "cleared" {
		t.Errorf("cleared = %+v", got)
	}
	if got := s.one(t, "transactions", "unclear", bakery.ID, w); got.Cleared != "uncleared" {
		t.Errorf("uncleared = %+v", got)
	}
	s.dryRun(t, []string{"transactions", "approve", "--all-unapproved"})
	s.run(t, []string{"transactions", "approve", "--all-unapproved", w}, "approved")
	s.dryRun(t, []string{"transactions", "categorize", "--all-uncategorized", "--category", "Dining Out"})
	s.run(t, []string{"transactions", "categorize", "--all-uncategorized", "--category", "Dining Out", w}, "categorized")
	if left := s.records(t, "transactions", "review"); len(left) != 0 {
		t.Errorf("review after approving and categorizing = %+v, want nothing left", left)
	}
	s.one(t, "transactions", "delete", bakery.ID, w)
	if after := s.records(t, "transactions", "list", "--payee", "Brand New Bakery"); len(after) != 0 {
		t.Errorf("deleted transaction still listed: %+v", after)
	}
	s.run(t, []string{"transactions", "import", w}, "imported 0 transactions")

	groceries := s.one(t, "categories", "get", "Groceries")
	s.dryRun(t, []string{"months", "assign", "Groceries", "25", "--add"})
	s.run(t, []string{"months", "assign", "Groceries", "25", "--add", w}, "assigned")
	if got := s.one(t, "categories", "get", "Groceries"); got.Assigned != groceries.Assigned+25 || got.Available != groceries.Available+25 {
		t.Errorf("Groceries after assigning 25 more = %+v, was %+v", got, groceries)
	}
	s.run(t, []string{"months", "move", "10", "--from", "Hobbies", "--to", "Coffee", w}, "moved $10.00")
	s.run(t, []string{"months", "cover", "Entertainment", "--from", "ready-to-assign", w}, "covered")
	if got := s.one(t, "categories", "get", "Entertainment"); got.Available != 0 {
		t.Errorf("Entertainment after cover = %+v, want nothing available", got)
	}
	s.run(t, []string{"months", "fund", "Bills: Electric", w}, "funded")
	s.run(t, []string{"reports", "funding", "--underfunded"}, "Emergency Fund")

	s.dryRun(t, []string{"categories", "create", "Pool", "--group", "Bills", "--target", "30"})
	s.run(t, []string{"categories", "create", "Pool", "--group", "Bills", "--target", "30", w}, `created category "Bills: Pool"`)
	s.run(t, []string{"categories", "update", "Pool", "--name", "Pool Service", "--note", "weekly", "--target", "40", w}, "Pool Service", "weekly")
	s.run(t, []string{"category-groups", "create", "Kids", w}, `created category group "Kids"`)
	s.run(t, []string{"category-groups", "rename", "Kids", "Children", w}, "Children")
	s.run(t, []string{"category-groups", "list"}, "Children")
	s.run(t, []string{"payees", "create", "Corner Store", w}, `created payee "Corner Store"`)
	s.run(t, []string{"payees", "rename", "Corner Store", "Corner Shop", w}, "Corner Shop")
	s.run(t, []string{"payees", "get", "Corner Shop"}, "Corner Shop")
	s.dryRun(t, []string{"accounts", "create", "Travel Card", "--type", "creditCard", "--balance", "-250.40"})
	s.run(t, []string{"accounts", "create", "Travel Card", "--type", "creditCard", "--balance", "-250.40", w}, "Travel Card")
	s.run(t, []string{"accounts", "get", "Travel Card"}, "-$250.40")
	s.run(t, []string{"plans", "status"}, "ready to assign")

	var missing []string
	for _, leaf := range leafCommands(newRoot(s.deps)) {
		if !s.covered[leaf] {
			missing = append(missing, leaf)
		}
	}
	if len(missing) > 0 {
		t.Errorf("leaf commands not run against the fake API: %s", strings.Join(missing, ", "))
	}
}

// TestAYearlyTargetKeepsItsDate checks that --target-frequency yearly on a
// target that is already yearly with a date sends that date, and that a
// target that is not yearly still needs --target-date.
func TestAYearlyTargetKeepsItsDate(t *testing.T) {
	s := newFakeSession(t)
	var before struct {
		Target struct {
			Date string `json:"date"`
		} `json:"target"`
	}
	if err := json.Unmarshal([]byte(s.run(t, []string{"categories", "get", "Car Insurance", "--jsonl"})), &before); err != nil || before.Target.Date == "" {
		t.Fatalf("Car Insurance has no dated target in the seed: %v", err)
	}
	s.run(t, []string{"categories", "update", "Car Insurance", "--target-frequency", "yearly", "--allow-writes", "--jsonl"})
	var log []struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
	}
	response, err := http.Get(s.url + "/_fake/requests")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if err := json.NewDecoder(response.Body).Decode(&log); err != nil {
		t.Fatal(err)
	}
	last := log[len(log)-1]
	// Car Insurance has a 1,440.00 yearly target with a date in the seed.
	if want := `{"category":{"goal_target":1440000,"goal_target_date":"` + before.Target.Date + `","goal_frequency":"yearly"}}`; last.Method != http.MethodPatch || string(last.Body) != want {
		t.Errorf("the write was %s %s %s, want PATCH with %s", last.Method, last.Path, last.Body, want)
	}

	root := newRoot(s.deps)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"categories", "update", "Groceries", "--target-frequency", "yearly", "--allow-writes"})
	if err := root.ExecuteContext(t.Context()); err == nil || err.Error() != "a yearly target needs --target-date, the date it is due each year" {
		t.Errorf("a monthly target made yearly without a date = %v, want the refusal", err)
	}
}
