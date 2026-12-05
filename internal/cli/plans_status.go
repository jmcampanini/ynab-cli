package cli

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// statusRecord is the --jsonl shape of the plan's one-screen summary for
// one month.
type statusRecord struct {
	Month               string           `json:"month"`
	ReadyToAssign       ynab.Amount      `json:"ready_to_assign"`
	AgeOfMoney          *int             `json:"age_of_money,omitempty"`
	OverspentCount      int              `json:"overspent_count"`
	OverspentTotal      ynab.Amount      `json:"overspent_total"`
	Overspent           []statusCategory `json:"overspent"`
	UnderfundedCount    int              `json:"underfunded_count"`
	UnderfundedTotal    ynab.Amount      `json:"underfunded_total"`
	Underfunded         []statusCategory `json:"underfunded"`
	UnapprovedCount     int              `json:"unapproved_count"`
	UncategorizedCount  int              `json:"uncategorized_count"`
	ImportErrorAccounts []string         `json:"import_error_accounts"`
}

// statusCategory names one category behind an overspent or underfunded
// count with its amount: the available amount below zero, or what the
// target still needs.
type statusCategory struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Group  string      `json:"group"`
	Amount ynab.Amount `json:"amount"`
}

// newPlanStatus derives the summary. Overspent is available below zero
// and underfunded is a target still needing money this month, both over
// the categories 'categories list' shows, including Uncategorized but
// leaving out hidden ones and the internal inflow row. Closed accounts
// in import error are left out.
func newPlanStatus(month ynab.Month, groups []ynab.CategoryGroup, accounts []ynab.Account, unapproved, uncategorized []ynab.Transaction) (statusRecord, []categoryview.Record, error) {
	listing, err := categoryview.List(groups, ynab.CategoriesByID(month.Categories), month.Month, false)
	if err != nil {
		return statusRecord{}, nil, err
	}
	status := statusRecord{
		AgeOfMoney:          month.AgeOfMoney,
		ImportErrorAccounts: []string{},
		Month:               dates.ShortMonth(month.Month),
		Overspent:           []statusCategory{},
		ReadyToAssign:       month.ReadyToAssign,
		UnapprovedCount:     len(unapproved),
		UncategorizedCount:  len(ynab.TransactionsNeedingCategory(uncategorized, accounts)),
		Underfunded:         []statusCategory{},
	}
	for _, record := range listing.Records() {
		if record.Internal && record.Name != "Uncategorized" {
			continue
		}
		if record.Available < 0 {
			status.Overspent = append(status.Overspent, statusCategory{ID: record.ID, Name: record.Name, Group: record.Group, Amount: record.Available})
			status.OverspentCount++
			status.OverspentTotal += record.Available
		}
		if record.Target != nil && record.Target.Underfunded != nil && *record.Target.Underfunded > 0 {
			status.Underfunded = append(status.Underfunded, statusCategory{ID: record.ID, Name: record.Name, Group: record.Group, Amount: *record.Target.Underfunded})
			status.UnderfundedCount++
			status.UnderfundedTotal += *record.Target.Underfunded
		}
	}
	for _, account := range accounts {
		if account.DirectImportInError && !account.Closed {
			status.ImportErrorAccounts = append(status.ImportErrorAccounts, account.Name)
		}
	}
	return status, listing.Records(), nil
}

// fields renders the summary for human output, naming the categories and
// accounts behind each count.
func (s statusRecord) fields(currency *ynab.CurrencyFormat) [][2]string {
	categories := func(count int, total ynab.Amount, noun, nouns string, list []statusCategory) string {
		if count == 0 {
			return "none"
		}
		var names []string
		for _, category := range list {
			names = append(names, category.Name+" "+category.Amount.Format(currency))
		}
		return fmt.Sprintf("%s, %s: %s", render.CountNoun(count, noun, nouns), total.Format(currency), strings.Join(names, ", "))
	}
	importErrors := "none"
	if len(s.ImportErrorAccounts) > 0 {
		importErrors = strings.Join(s.ImportErrorAccounts, ", ")
	}
	return [][2]string{
		{"month", s.Month},
		{"ready to assign", s.ReadyToAssign.Format(currency)},
		{"age of money", render.OptionalInt(s.AgeOfMoney)},
		{"overspent", categories(s.OverspentCount, s.OverspentTotal, "category", "categories", s.Overspent)},
		{"underfunded", categories(s.UnderfundedCount, s.UnderfundedTotal, "target", "targets", s.Underfunded)},
		{"unapproved", render.TransactionCount(s.UnapprovedCount)},
		{"uncategorized", render.TransactionCount(s.UncategorizedCount)},
		{"import errors", importErrors},
	}
}

func newPlansStatus(a *app) *cobra.Command {
	var output outputFlags
	var monthText string
	command := &cobra.Command{
		Use: "status", Short: "Show what needs attention in a month",
		Long: `Show one month of the configured plan on one screen, the current month
unless --month names another: ready to assign, age of money, the
overspent categories with their count and total, the targets still
needing money with their count and total, the counts of unapproved and
uncategorized transactions, and the open accounts whose direct import is
in error. The unapproved and uncategorized counts and the import errors
describe the plan now, whatever the month. Uncategorized excludes
tracking-account transactions and transfers between plan accounts.
Overspent and underfunded omit hidden categories and the internal inflow
row. Uncategorized and Credit Card Payments categories count.
Six requests: the plans endpoint, the
month, the categories endpoint, the accounts endpoint, then the
unapproved and uncategorized listings, to which the
API's one-year default window applies. --jsonl prints one object with
the counts and totals, each overspent and underfunded category with its
amount, and the import-error account names. For a future month, a
future-refill-funding warning on stderr names each refill target whose
underfunded amount the web app may disagree with. Exit 0 whether or not
anything needs attention.

` + planHelp + "\n\n" + monthHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab plans status
  ynab plans status --month 2026-10
  ynab plans status --jsonl | jq -r '.overspent[].name'`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			apiMonth, err := dates.Month(monthText, a.deps.now())
			if err != nil {
				return err
			}
			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			plan, err := a.plan(cmd.Context(), client, loaded.Config)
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

			status, rows, err := newPlanStatus(month, groups, accounts, unapproved, uncategorized)
			if err != nil {
				return err
			}
			a.warnFutureRefill(cmd, rows, plan.CurrencyFormat)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, []statusRecord{status})
			}
			return render.Fields(out, status.fields(plan.CurrencyFormat))
		}),
	}
	output.bindRead(command, false)
	bindMonthFlag(command, &monthText)
	return command
}

var plansStatusTool = mcpTool{
	description: `Summarize what needs attention in one month, the current month unless month says otherwise: ready to assign, age of money, each overspent category with how far below zero it is, each target that still needs money with how much, how many transactions await approval or a category, and the open accounts whose bank import is in error. Start here to orient. Overspent and underfunded leave out hidden categories; the uncategorized count leaves out tracking-account transactions and transfers between plan accounts, and the approval and category counts and import errors describe the plan now, whatever the month. Returns one record. Follow up with months_fund for the underfunded categories, categories_get for one category, or transactions_list with unapproved or uncategorized.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[statusRecord](),
	recordDoc:   "Status",
	args: map[string]mcpArg{
		"month": {description: "Month to summarize: current, YYYY-MM, or YYYY-MM-01"},
	},
}
