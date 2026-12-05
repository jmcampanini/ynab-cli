package fakeynab_test

import (
	"net/http"
	"testing"

	"github.com/jmcampanini/ynab-cli/internal/fakeynab"
)

type goalState struct {
	Budgeted        int64  `json:"budgeted"`
	ID              string `json:"id"`
	MonthsToBudget  *int   `json:"goal_months_to_budget"`
	Name            string `json:"name"`
	OverallFunded   *int64 `json:"goal_overall_funded"`
	OverallLeft     *int64 `json:"goal_overall_left"`
	PercentComplete *int   `json:"goal_percentage_complete"`
	Underfunded     *int64 `json:"goal_under_funded"`
}

func (f *fake) goal(t *testing.T, month, id string) goalState {
	t.Helper()
	var body struct {
		Category goalState `json:"category"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months/"+month+"/categories/"+id, "", &body)
	return body.Category
}

func (f *fake) assign(t *testing.T, month, id string, budgeted int64) {
	t.Helper()
	f.ok(t, http.MethodPatch, f.plan+"/months/"+month+"/categories/"+id, `{"category":{"budgeted":`+itoa(budgeted)+`}}`, nil)
}

// leaveAvailable assigns in month whatever makes the category's available
// exactly available, so the next month's carryover is known.
func (f *fake) leaveAvailable(t *testing.T, month, id string, available int64) {
	t.Helper()
	var body struct {
		Category category `json:"category"`
	}
	f.ok(t, http.MethodGet, f.plan+"/months/"+month+"/categories/"+id, "", &body)
	f.assign(t, month, id, body.Category.Budgeted+available-body.Category.Available)
}

func (f *fake) createTarget(t *testing.T, groupID, name, target string) string {
	t.Helper()
	var body struct {
		Category category `json:"category"`
	}
	f.ok(t, http.MethodPost, f.plan+"/categories", `{"category":{"name":"`+name+`","category_group_id":"`+groupID+`",`+target+`}}`, &body)
	return body.Category.ID
}

// TestTargetsReportWhatTheyStillNeed pins the goal fields for each target
// kind with hand-computed values. The clock is 2026-09-15, a Tuesday, so
// a weekly target created now is due on Tuesdays: five in September 2026
// and four in October. New categories carry nothing in; for seeded ones
// the test fixes September's available so October's carryover is known.
func TestTargetsReportWhatTheyStillNeed(t *testing.T) {
	f := start(t, fakeynab.Options{})
	s := f.snapshot(t)
	id := func(name string) string { return s.byName[name].ID }
	var groups struct {
		Groups []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"category_groups"`
	}
	f.ok(t, http.MethodGet, f.plan+"/categories", "", &groups)
	var bills string
	for _, g := range groups.Groups {
		if g.Name == "Bills" {
			bills = g.ID
		}
	}

	setAside := f.createTarget(t, bills, "Set Aside", `"goal_target":100000,"goal_frequency":"monthly","goal_needs_whole_amount":true`)
	refill := f.createTarget(t, bills, "Refill", `"goal_target":100000,"goal_frequency":"monthly","goal_needs_whole_amount":false`)
	weekly := f.createTarget(t, bills, "Weekly", `"goal_target":15000,"goal_frequency":"weekly"`)
	yearly := f.createTarget(t, bills, "Yearly", `"goal_target":120000,"goal_frequency":"yearly","goal_target_date":"2027-01-15"`)
	for categoryID, budgeted := range map[string]int64{setAside: 70000, refill: 70000, weekly: 40000, yearly: 24000} {
		f.assign(t, "2026-09-01", categoryID, budgeted)
	}
	for categoryID, budgeted := range map[string]int64{setAside: 20000, refill: 20000} {
		f.assign(t, "2026-10-01", categoryID, budgeted)
	}
	f.leaveAvailable(t, "2026-09-01", id("Hobbies"), 50000)
	f.assign(t, "2026-10-01", id("Hobbies"), 100000)
	f.leaveAvailable(t, "2026-09-01", id("Vacation"), 600000)
	f.assign(t, "2026-10-01", id("Vacation"), 100000)
	f.assign(t, "2026-09-01", id("Medical"), -96520)
	f.assign(t, "2026-10-01", id("Medical"), -96520)
	f.assign(t, "2026-10-01", id("Rent"), 1000000)

	one, four, five, seven := 1, 4, 5, 7
	cases := []struct {
		name, month, id           string
		underfunded, funded, left int64
		percent                   int
		monthsToBudget            *int
	}{
		{"set aside, September", "2026-09-01", setAside, 30000, 70000, 30000, 70, &one},
		{"set aside ignores carryover, October", "2026-10-01", setAside, 80000, 20000, 80000, 20, &one},
		{"refill, September", "2026-09-01", refill, 30000, 70000, 30000, 70, &one},
		{"refill counts carryover, October", "2026-10-01", refill, 10000, 90000, 10000, 90, &one},
		{"weekly, five Tuesdays", "2026-09-01", weekly, 35000, 40000, 35000, 53, &one},
		{"weekly, four Tuesdays", "2026-10-01", weekly, 60000, 0, 60000, 0, &one},
		{"yearly by date, on track", "2026-09-01", yearly, 0, 24000, 96000, 20, &five},
		{"yearly by date accumulates", "2026-10-01", yearly, 24000, 24000, 96000, 20, &four},
		{"target balance", "2026-10-01", id("Hobbies"), 150000, 150000, 150000, 50, nil},
		{"target balance by date", "2026-10-01", id("Vacation"), 242858, 700000, 2300000, 23, &seven},
		{"snoozed asks nothing that month", "2026-09-01", id("Medical"), 0, 0, 100000, 0, &one},
		{"negative assignment raises set aside need", "2026-10-01", id("Medical"), 196520, 0, 100000, 0, &one},
		{"monthly funding", "2026-10-01", id("Rent"), 850000, 1000000, 850000, 54, &one},
		{"debt", "2026-10-01", id("Car Loan Payment"), 350000, 0, 350000, 0, &one},
	}
	for _, tc := range cases {
		got := f.goal(t, tc.month, tc.id)
		if got.Underfunded == nil || got.OverallFunded == nil || got.OverallLeft == nil || got.PercentComplete == nil {
			t.Errorf("%s: goal fields missing in %+v", tc.name, got)
			continue
		}
		if *got.Underfunded != tc.underfunded || *got.OverallFunded != tc.funded || *got.OverallLeft != tc.left || *got.PercentComplete != tc.percent {
			t.Errorf("%s: under_funded %d, overall_funded %d, overall_left %d, percentage %d; want %d, %d, %d, %d",
				tc.name, *got.Underfunded, *got.OverallFunded, *got.OverallLeft, *got.PercentComplete, tc.underfunded, tc.funded, tc.left, tc.percent)
		}
		if (got.MonthsToBudget == nil) != (tc.monthsToBudget == nil) || (got.MonthsToBudget != nil && *got.MonthsToBudget != *tc.monthsToBudget) {
			t.Errorf("%s: months_to_budget %v, want %v", tc.name, deref(got.MonthsToBudget), deref(tc.monthsToBudget))
		}
	}
}

func deref(n *int) any {
	if n == nil {
		return nil
	}
	return *n
}

func TestTargetWritesFollowTheSpecRules(t *testing.T) {
	f := start(t, fakeynab.Options{})
	groceries := f.snapshot(t).byName["Groceries"].ID
	for _, body := range []string{
		`{"category":{"goal_frequency":"monthly"}}`,
		`{"category":{"goal_frequency":"yearly","goal_target":120000}}`,
		`{"category":{"goal_frequency":"weekly","goal_target":15000,"goal_target_date":"2027-01-01"}}`,
		`{"category":{"goal_frequency":"daily","goal_target":15000}}`,
		`{"category":{"goal_target":-1}}`,
	} {
		f.fails(t, http.MethodPatch, f.plan+"/categories/"+groceries, body, 400, "400", "bad_request")
	}
}
