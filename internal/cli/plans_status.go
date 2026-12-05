package cli

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// statusRecord is the --jsonl shape of the plan's one-screen summary for
// the current month.
type statusRecord struct {
	Month               string      `json:"month"`
	ReadyToAssign       ynab.Amount `json:"ready_to_assign"`
	AgeOfMoney          *int        `json:"age_of_money,omitempty"`
	OverspentCount      int         `json:"overspent_count"`
	OverspentTotal      ynab.Amount `json:"overspent_total"`
	UnderfundedCount    int         `json:"underfunded_count"`
	UnderfundedTotal    ynab.Amount `json:"underfunded_total"`
	UnapprovedCount     int         `json:"unapproved_count"`
	UncategorizedCount  int         `json:"uncategorized_count"`
	ImportErrorAccounts []string    `json:"import_error_accounts"`
}

// planStatus is the summary plus the names the human view lists.
type planStatus struct {
	overspent   []categoryview.Record
	record      statusRecord
	underfunded []categoryview.Record
}

// newPlanStatus derives the summary. Overspent is available below zero
// and underfunded is a target still needing money this month, both over
// the categories 'categories list' shows, including Uncategorized but
// leaving out hidden ones and the internal inflow row. Closed accounts
// in import error are left out.
func newPlanStatus(month ynab.Month, groups []ynab.CategoryGroup, accounts []ynab.Account, unapproved, uncategorized []ynab.Transaction) (planStatus, error) {
	listing, err := categoryview.List(groups, ynab.CategoriesByID(month.Categories), month.Month, false)
	if err != nil {
		return planStatus{}, err
	}
	status := planStatus{record: statusRecord{
		AgeOfMoney:          month.AgeOfMoney,
		ImportErrorAccounts: []string{},
		Month:               dates.ShortMonth(month.Month),
		ReadyToAssign:       month.ReadyToAssign,
		UnapprovedCount:     len(unapproved),
		UncategorizedCount:  len(ynab.TransactionsNeedingCategory(uncategorized, accounts)),
	}}
	for _, record := range listing.Records() {
		if record.Internal && record.Name != "Uncategorized" {
			continue
		}
		if record.Available < 0 {
			status.overspent = append(status.overspent, record)
			status.record.OverspentCount++
			status.record.OverspentTotal += record.Available
		}
		if record.Target != nil && record.Target.Underfunded != nil && *record.Target.Underfunded > 0 {
			status.underfunded = append(status.underfunded, record)
			status.record.UnderfundedCount++
			status.record.UnderfundedTotal += *record.Target.Underfunded
		}
	}
	for _, account := range accounts {
		if account.DirectImportInError && !account.Closed {
			status.record.ImportErrorAccounts = append(status.record.ImportErrorAccounts, account.Name)
		}
	}
	return status, nil
}

// fields renders the summary for human output, naming the categories and
// accounts behind each count.
func (s planStatus) fields(currency *ynab.CurrencyFormat) [][2]string {
	record := s.record
	overspent := "none"
	if record.OverspentCount > 0 {
		var names []string
		for _, category := range s.overspent {
			names = append(names, category.Name+" "+category.Available.Format(currency))
		}
		overspent = fmt.Sprintf("%s, %s: %s", render.CountNoun(record.OverspentCount, "category", "categories"), record.OverspentTotal.Format(currency), strings.Join(names, ", "))
	}
	underfunded := "none"
	if record.UnderfundedCount > 0 {
		var names []string
		for _, category := range s.underfunded {
			names = append(names, category.Name+" "+category.Target.Underfunded.Format(currency))
		}
		underfunded = fmt.Sprintf("%s, %s: %s", render.CountNoun(record.UnderfundedCount, "target", "targets"), record.UnderfundedTotal.Format(currency), strings.Join(names, ", "))
	}
	importErrors := "none"
	if len(record.ImportErrorAccounts) > 0 {
		importErrors = strings.Join(record.ImportErrorAccounts, ", ")
	}
	return [][2]string{
		{"month", record.Month},
		{"ready to assign", record.ReadyToAssign.Format(currency)},
		{"age of money", render.OptionalInt(record.AgeOfMoney)},
		{"overspent", overspent},
		{"underfunded", underfunded},
		{"unapproved", render.TransactionCount(record.UnapprovedCount)},
		{"uncategorized", render.TransactionCount(record.UncategorizedCount)},
		{"import errors", importErrors},
	}
}

func newPlansStatus(a *app) *cobra.Command {
	var output outputFlags
	command := &cobra.Command{
		Use: "status", Short: "Show what needs attention in the current month",
		Long: `Show the configured plan's current month on one screen: ready to
assign, age of money, the overspent categories with their count and
total, the targets still needing money with their count and total, the
counts of unapproved and uncategorized transactions, and the open
accounts whose direct import is in error. Uncategorized excludes
tracking-account transactions and transfers between plan accounts.
Overspent and underfunded omit hidden categories and the internal inflow
row. Uncategorized and Credit Card Payments categories count.
Six requests: the plans endpoint, the current
month, the categories endpoint, the accounts endpoint, then the
unapproved and uncategorized listings, to which the
API's one-year default window applies. --jsonl prints one object with
the counts and totals and the import-error account names. Exit 0 whether
or not anything needs attention.

` + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab plans status
  ynab plans status --jsonl | jq .overspent_count`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			apiMonth, err := dates.Month("current", a.deps.now())
			if err != nil {
				return err
			}
			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			plan, err := selection.Plan(cmd.Context(), client, loaded.Config)
			if err != nil {
				return err
			}
			month, err := client.Month(cmd.Context(), plan.ID, apiMonth)
			if err != nil {
				return err
			}
			groups, err := client.Categories(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}
			accounts, err := client.Accounts(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}
			unapproved, err := client.Transactions(cmd.Context(), plan.ID, ynab.TransactionFilter{Type: ynab.TypeUnapproved})
			if err != nil {
				return err
			}
			uncategorized, err := client.Transactions(cmd.Context(), plan.ID, ynab.TransactionFilter{Type: ynab.TypeUncategorized})
			if err != nil {
				return err
			}

			status, err := newPlanStatus(month, groups, accounts, unapproved, uncategorized)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, []statusRecord{status.record})
			}
			return render.Fields(out, status.fields(plan.CurrencyFormat))
		}),
	}
	output.bindRead(command, false)
	return command
}

var plansStatusTool = mcpTool{
	description: `Summarize what needs attention in the plan's current month, the calendar month in UTC: ready to assign, age of money, how many categories are overspent and by how much, how many targets still need money and how much, how many transactions await approval or a category, and the open accounts whose bank import is in error. Start here to orient before reviewing or funding. Overspent and underfunded leave out hidden categories; the uncategorized count leaves out tracking-account transactions and transfers between plan accounts. Returns one record; follow up with transactions_list (unapproved or uncategorized), categories_get, or months_fund.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[statusRecord](),
	recordDoc:   "Status",
}
