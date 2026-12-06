package fakeynab_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
)

// TestSeedIsARealisticConsistentHousehold checks the seed against what
// benchmark tasks rely on, for clocks at both edges of a month and in a
// short month, since the seed is laid out around the clock.
func TestSeedIsARealisticConsistentHousehold(t *testing.T) {
	for _, now := range []time.Time{
		testNow,
		time.Date(2026, time.March, 1, 0, 30, 0, 0, time.UTC),
		time.Date(2028, time.February, 29, 23, 0, 0, 0, time.UTC),
		time.Date(2026, time.December, 31, 12, 0, 0, 0, time.UTC),
	} {
		t.Run(now.Format(time.DateOnly), func(t *testing.T) {
			f := start(t, fakeynab.Options{Now: now})
			current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
			checkSeedShape(t, f, now)
			checkSeedTotals(t, f, current)
		})
	}
}

func checkSeedShape(t *testing.T, f *fake, now time.Time) {
	t.Helper()
	s := f.snapshot(t)
	checkIdentity(t, s)
	if want := now.Format("2006-01") + "-01"; s.month.Month != want {
		t.Errorf("current month = %s, want %s", s.month.Month, want)
	}

	types := map[string]bool{}
	closed, tracking := 0, 0
	for _, a := range s.accounts {
		types[a.Type] = true
		if a.Closed {
			closed++
		}
		if !a.OnBudget {
			tracking++
		}
	}
	for _, typ := range []string{"checking", "savings", "creditCard", "cash"} {
		if !types[typ] {
			t.Errorf("no %s account", typ)
		}
	}
	if len(s.accounts) < 5 || closed == 0 || tracking == 0 {
		t.Errorf("%d accounts, %d closed, %d tracking; want 5 or more with a closed and a tracking one", len(s.accounts), closed, tracking)
	}

	var groups struct {
		Groups []struct {
			Categories []category `json:"categories"`
			Internal   bool       `json:"internal"`
		} `json:"category_groups"`
	}
	f.ok(t, http.MethodGet, f.plan+"/categories", "", &groups)
	userGroups, userCategories, hidden := 0, 0, 0
	goals := map[string]bool{}
	for _, g := range groups.Groups {
		if !g.Internal {
			userGroups++
			userCategories += len(g.Categories)
		}
		for _, c := range g.Categories {
			if c.Hidden {
				hidden++
			}
			if c.GoalType != nil {
				goals[*c.GoalType] = true
			}
		}
	}
	if userGroups < 5 || userCategories < 25 || hidden == 0 {
		t.Errorf("%d groups, %d categories, %d hidden; want 5, 25, and a hidden one", userGroups, userCategories, hidden)
	}
	for _, goal := range []string{"TB", "TBD", "MF", "NEED", "DEBT"} {
		if !goals[goal] {
			t.Errorf("no %s target", goal)
		}
	}
	overspent, underfunded := 0, 0
	for _, c := range s.month.Categories {
		if c.Available < 0 {
			overspent++
		}
		if c.Underfunded != nil && *c.Underfunded > 0 {
			underfunded++
		}
	}
	if overspent < 2 || underfunded < 3 {
		t.Errorf("current month has %d overspent and %d underfunded categories; want 2 and 3 or more", overspent, underfunded)
	}
	if s.month.ReadyToAssign <= 0 {
		t.Errorf("ready to assign = %d, want money left to assign", s.month.ReadyToAssign)
	}

	var payees struct {
		Payees []struct {
			TransferAccountID *string `json:"transfer_account_id"`
		} `json:"payees"`
	}
	f.ok(t, http.MethodGet, f.plan+"/payees", "", &payees)
	transferPayees := 0
	for _, py := range payees.Payees {
		if py.TransferAccountID != nil {
			transferPayees++
		}
	}
	if len(payees.Payees) < 40 || transferPayees != len(s.accounts) {
		t.Errorf("%d payees, %d transfer payees; want 40 or more and one per account", len(payees.Payees), transferPayees)
	}
	var scheduled struct {
		Scheduled []struct{} `json:"scheduled_transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/scheduled_transactions", "", &scheduled)
	var movements struct {
		Movements []struct{} `json:"money_movements"`
	}
	f.ok(t, http.MethodGet, f.plan+"/money_movements", "", &movements)
	if len(scheduled.Scheduled) == 0 || len(movements.Movements) == 0 {
		t.Error("no scheduled transactions or money movements")
	}
}

func checkSeedTotals(t *testing.T, f *fake, current time.Time) {
	t.Helper()
	var accounts struct {
		Accounts []account `json:"accounts"`
	}
	f.ok(t, http.MethodGet, f.plan+"/accounts", "", &accounts)
	onBudget := map[string]bool{}
	for _, a := range accounts.Accounts {
		onBudget[a.ID] = a.OnBudget
	}
	var listing struct {
		Transactions []transaction `json:"transactions"`
	}
	f.ok(t, http.MethodGet, f.plan+"/transactions?since_date=2000-01-01", "", &listing)
	currentKey := current.Format("2006-01")
	readyToAssign := f.snapshot(t).byName["Inflow: Ready to Assign"].ID

	balances := map[string]int64{}
	activity := map[string]map[string]int64{}
	income := map[string]int64{}
	features := map[string]int{}
	for _, tx := range listing.Transactions {
		balances[tx.AccountID] += tx.Amount
		features["cleared:"+tx.Cleared]++
		switch {
		case !tx.Approved:
			features["unapproved"]++
		case tx.FlagColor != nil:
			features["flagged"]++
		}
		if tx.Memo != nil {
			features["memo"]++
		}
		if len(tx.Subtransactions) > 0 {
			features["split"]++
		}
		if tx.TransferAccountID != nil {
			features["transfer"]++
		}
		if strings.HasPrefix(tx.Date, currentKey) {
			features["current"]++
		}
		if !onBudget[tx.AccountID] || (tx.TransferAccountID != nil && onBudget[*tx.TransferAccountID]) {
			continue
		}
		if tx.CategoryID == nil && len(tx.Subtransactions) == 0 {
			features["uncategorized"]++
		}
		monthKey := tx.Date[:7]
		lines := tx.Subtransactions
		if len(lines) == 0 {
			lines = []subtransaction{{Amount: tx.Amount, CategoryID: tx.CategoryID}}
		}
		for _, l := range lines {
			if l.CategoryID == nil {
				continue
			}
			if *l.CategoryID == readyToAssign {
				income[monthKey] += l.Amount
				continue
			}
			if activity[monthKey] == nil {
				activity[monthKey] = map[string]int64{}
			}
			activity[monthKey][*l.CategoryID] += l.Amount
		}
	}
	if n := len(listing.Transactions); n < 200 || n > 320 {
		t.Errorf("%d transactions, want roughly 250", n)
	}
	for _, feature := range []string{"cleared:cleared", "cleared:uncleared", "cleared:reconciled", "unapproved", "flagged", "memo", "split", "transfer", "uncategorized", "current"} {
		if features[feature] == 0 {
			t.Errorf("no seeded transaction has %s", feature)
		}
	}
	for _, a := range accounts.Accounts {
		if a.Balance != balances[a.ID] {
			t.Errorf("%s balance %d, but its transactions sum to %d", a.Name, a.Balance, balances[a.ID])
		}
		if a.Balance != a.ClearedBalance+a.UnclearedBalance {
			t.Errorf("%s balance %d != cleared %d + uncleared %d", a.Name, a.Balance, a.ClearedBalance, a.UnclearedBalance)
		}
	}

	var months struct {
		Months []month `json:"months"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months", "", &months)
	if len(months.Months) != 5 || months.Months[3].Month != current.Format(time.DateOnly) {
		t.Fatalf("months = %+v, want three past months, the current one, and the next", months.Months)
	}
	for _, m := range months.Months {
		var detail struct {
			Month month `json:"month"`
		}
		f.ok(t, http.MethodGet, f.plan+"/months/"+m.Month, "", &detail)
		key := m.Month[:7]
		if detail.Month.Income != income[key] {
			t.Errorf("%s income %d, but ready-to-assign inflows sum to %d", key, detail.Month.Income, income[key])
		}
		var budgeted int64
		for _, c := range detail.Month.Categories {
			budgeted += c.Budgeted
			if !c.Internal && c.Activity != activity[key][c.ID] {
				t.Errorf("%s %s activity %d, but its transactions sum to %d", key, c.Name, c.Activity, activity[key][c.ID])
			}
		}
		if budgeted != detail.Month.Budgeted {
			t.Errorf("%s assigned %d, but categories sum to %d", key, detail.Month.Budgeted, budgeted)
		}
	}
}
