package cli

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"

	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/input"
	"github.com/jmcampanini/ynab-cli/internal/register"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// Values of --by.
const (
	byCategory = "category"
	byPayee    = "payee"
)

// Row names for amounts without a category or a payee.
const (
	uncategorizedRow = "Uncategorized"
	noPayeeRow       = "No payee"
)

// spendingRecord is the --jsonl and --csv shape of one row of the
// spending report: one category or one payee over the range. ID is empty
// and Group absent on the row for uncategorized amounts; Group is absent
// under --by payee.
type spendingRecord struct {
	ID           string      `json:"id,omitempty"`
	Name         string      `json:"name"`
	Group        string      `json:"group,omitempty"`
	Outflows     ynab.Amount `json:"outflows"`
	Inflows      ynab.Amount `json:"inflows"`
	Net          ynab.Amount `json:"net"`
	Transactions int         `json:"transactions"`
}

// spendingLine is one categorized amount of a transaction: the
// transaction itself, or one line of a split.
type spendingLine struct {
	amount     ynab.Amount
	categoryID string
	category   string
	payeeID    string
	payee      string
}

// spendingLines breaks a transaction into the amounts the report totals.
// Transactions in tracking accounts are left out, since they carry no
// category and the plan side of a transfer to one already counts, and so
// are transfers to another on-plan account, whole or as a split line,
// since those move money without spending it. A split's lines carry
// their own category and payee, inheriting the parent's payee when they
// name none.
func spendingLines(tx ynab.Transaction, onPlan map[string]bool) []spendingLine {
	if !onPlan[tx.AccountID] {
		return nil
	}
	transfer := func(target *string) bool {
		return target != nil && onPlan[*target]
	}
	if len(tx.Subtransactions) == 0 {
		if transfer(tx.TransferAccountID) {
			return nil
		}
		return []spendingLine{{amount: tx.Amount, categoryID: render.Text(tx.CategoryID), category: render.Text(tx.CategoryName), payeeID: render.Text(tx.PayeeID), payee: render.Text(tx.PayeeName)}}
	}

	var lines []spendingLine
	for _, line := range tx.Subtransactions {
		if transfer(line.TransferAccountID) {
			continue
		}
		payeeID, payee := line.PayeeID, line.PayeeName
		if payeeID == nil {
			payeeID, payee = tx.PayeeID, tx.PayeeName
		}
		lines = append(lines, spendingLine{amount: line.Amount, categoryID: render.Text(line.CategoryID), category: render.Text(line.CategoryName), payeeID: render.Text(payeeID), payee: render.Text(payee)})
	}
	return lines
}

// spendingReport is the rows of the spending report with its totals.
type spendingReport struct {
	by           string
	inflows      ynab.Amount
	outflows     ynab.Amount
	records      []spendingRecord
	transactions int
}

// newSpendingReport totals the transactions by category or payee, sorted
// by net with the largest outflow first, ties by name then ID. A transaction
// counts once on each row it touches and once in the total. groupNames
// maps category IDs to group names for the category view.
func newSpendingReport(by string, transactions []ynab.Transaction, onPlan map[string]bool, groupNames map[string]string) spendingReport {
	report := spendingReport{by: by}
	rows := map[string]*spendingRecord{}
	for _, tx := range transactions {
		lines := spendingLines(tx, onPlan)
		if len(lines) == 0 {
			continue
		}
		report.transactions++
		touched := map[string]bool{}
		for _, line := range lines {
			id, name := line.categoryID, line.category
			if by == byPayee {
				id, name = line.payeeID, line.payee
			}
			row, ok := rows[id]
			if !ok {
				row = &spendingRecord{ID: id, Name: name}
				switch {
				case by == byPayee && id == "":
					row.Name = noPayeeRow
				case by == byCategory && id == "":
					row.Name = uncategorizedRow
				case by == byCategory:
					row.Group = groupNames[id]
				}
				rows[id] = row
			}
			if line.amount < 0 {
				row.Outflows += line.amount
				report.outflows += line.amount
			} else {
				row.Inflows += line.amount
				report.inflows += line.amount
			}
			row.Net += line.amount
			if !touched[id] {
				touched[id] = true
				row.Transactions++
			}
		}
	}

	for _, row := range rows {
		report.records = append(report.records, *row)
	}
	slices.SortFunc(report.records, func(a, b spendingRecord) int {
		return cmp.Or(cmp.Compare(a.Net, b.Net), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return report
}

// spendingDetails are the totals behind the report's summary line, over
// the whole range whatever the limit.
type spendingDetails struct {
	Rows         int         `json:"rows" jsonschema:"categories or payees in the report, including any past the limit"`
	Transactions int         `json:"transactions" jsonschema:"transactions counted in the range"`
	Outflows     ynab.Amount `json:"outflows" jsonschema:"total outflows, zero or negative"`
	Inflows      ynab.Amount `json:"inflows" jsonschema:"total inflows, zero or positive"`
	Net          ynab.Amount `json:"net" jsonschema:"outflows plus inflows"`
	Since        string      `json:"since,omitempty" jsonschema:"first date of the range, YYYY-MM-DD; omitted when the API's one-year default window applies"`
	Until        string      `json:"until,omitempty" jsonschema:"last date of the range, YYYY-MM-DD; omitted when the range has no end"`
}

// columns are the table's columns for the chosen grouping.
func (r spendingReport) columns() []render.Column {
	amounts := []render.Column{{Name: "OUTFLOWS", Right: true}, {Name: "INFLOWS", Right: true}, {Name: "NET", Right: true}, {Name: "TRANSACTIONS", Right: true}}
	if r.by == byPayee {
		return append([]render.Column{{Name: "PAYEE"}}, amounts...)
	}
	return append([]render.Column{{Name: "GROUP"}, {Name: "CATEGORY"}}, amounts...)
}

func (r spendingReport) rows(currency *ynab.CurrencyFormat) [][]render.Cell {
	rows := make([][]render.Cell, len(r.records))
	for i, record := range r.records {
		amounts := []render.Cell{render.Amount(record.Outflows, currency), render.Amount(record.Inflows, currency), render.Amount(record.Net, currency), render.Plain(fmt.Sprint(record.Transactions))}
		if r.by == byPayee {
			rows[i] = append([]render.Cell{render.Plain(record.Name)}, amounts...)
			continue
		}
		rows[i] = append([]render.Cell{render.Plain(record.Group), render.Plain(record.Name)}, amounts...)
	}
	return rows
}

// summary is the total line under the table.
func (r spendingReport) summary(rangeWords string, currency *ynab.CurrencyFormat) string {
	rows := render.CountNoun(len(r.records), "category", "categories")
	if r.by == byPayee {
		rows = render.CountNoun(len(r.records), "payee", "payees")
	}
	return fmt.Sprintf("%s, %s %s: outflows %s, inflows %s, net %s", rows, render.TransactionCount(r.transactions), rangeWords,
		r.outflows.Format(currency), r.inflows.Format(currency), (r.outflows + r.inflows).Format(currency))
}

// rangeWords describes the date range the report covers: the month, or
// the dates, of which at least one is set.
func rangeWords(apiMonth, since, until string) string {
	switch {
	case apiMonth != "":
		return "in " + dates.ShortMonth(apiMonth)
	case since != "" && until != "":
		return "from " + since + " to " + until
	case since != "":
		return "since " + since
	}
	return "through " + until
}

func newReportsSpending(a *app) *cobra.Command {
	var output outputFlags
	var by, since, until, month, account string
	command := &cobra.Command{
		Use: "spending", Short: "Total outflows and inflows by category or payee",
		Long: `Total the outflows and inflows of the configured plan's transactions
over a date range, one row per category (with its group) or, with --by
payee, per payee, sorted by net with the largest outflow first. Each row
carries the count of transactions touching it, and the total line
carries the counts and totals of the whole range. A split's lines count
toward their own categories and payees, a line without a payee taking
the parent's. Transfers between two on-plan accounts are left out, as
whole transactions or as split lines, since they move money without
spending it. Transactions in tracking accounts are left out too, so a
transfer to one counts once, under its category on the plan side.
Amounts without a category or payee gather on an "Uncategorized" or "No
payee" row.

Without --since, --until, or --month the range is the current month.
--month is that month's range and cannot combine with --since or
--until. With --since alone the range has no end, and with --until
alone it starts one year back, the API's default window. --account
narrows the range to one account by ID or exact name. Three requests:
the plans endpoint, the accounts endpoint (which marks on-plan accounts
and resolves --account), then the listing, served from the most specific
of the account, month, and plan listings; --by category adds one for the
categories endpoint, which supplies the group names.

` + planHelp + "\n\n" + dateHelp + "\n\n" + monthHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab reports spending
  ynab reports spending --by payee --since 2026-01-01 --csv > payees.csv
  ynab reports spending --month 2026-08 --account Visa
  ynab reports spending --jsonl | jq 'select(.net < -100)'`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			filters := register.Query{}
			var err error
			if filters.Since, err = input.OptionalDate(since, a.deps.now()); err != nil {
				return err
			}
			if filters.Until, err = input.OptionalDate(until, a.deps.now()); err != nil {
				return err
			}
			if filters.Since != "" && filters.Until != "" && filters.Since > filters.Until {
				return fmt.Errorf("--since %s is after --until %s", filters.Since, filters.Until)
			}
			if filters.Since == "" && filters.Until == "" {
				if filters.Month, err = dates.Month(month, a.deps.now()); err != nil {
					return err
				}
			}

			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			plan, err := a.plan(cmd.Context(), client, loaded.Config)
			if err != nil {
				return err
			}
			accounts, err := client.Accounts(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}
			if account != "" {
				found, err := selection.Account(account, accounts)
				if err != nil {
					return err
				}
				filters.AccountID = found.ID
			}
			groupNames := map[string]string{}
			if by == byCategory {
				groups, err := client.Categories(cmd.Context(), plan.ID)
				if err != nil {
					return err
				}
				for _, group := range groups {
					for _, category := range group.Categories {
						groupNames[category.ID] = group.Name
					}
				}
			}
			transactions, err := filters.Listing().Fetch(cmd.Context(), client, plan.ID, filters)
			if err != nil {
				return err
			}

			onPlan := make(map[string]bool, len(accounts))
			for _, account := range accounts {
				onPlan[account.ID] = account.OnPlan
			}
			report := newSpendingReport(by, transactions, onPlan, groupNames)
			summary := report.summary(rangeWords(filters.Month, filters.Since, filters.Until), plan.CurrencyFormat)
			noteSummary(cmd, summary)
			since, until := filters.Range()
			noteDetails(cmd, spendingDetails{
				Rows: len(report.records), Transactions: report.transactions, Since: since, Until: until,
				Outflows: report.outflows, Inflows: report.inflows, Net: report.outflows + report.inflows,
			})
			report.records = limitRecords(&output, report.records)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, report.records)
			}
			if err := render.Table(out, report.columns(), report.rows(plan.CurrencyFormat)); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	bindEnumFlag(command, &by, "by", "grouping", "Group rows by category or payee", byCategory, byPayee)
	useCommandDefault(command.Flags().Lookup("by"))
	command.Flags().StringVar(&since, "since", "", "Earliest date: YYYY-MM-DD, today, yesterday")
	command.Flags().StringVar(&until, "until", "", "Latest date: YYYY-MM-DD, today, yesterday")
	bindMonthFlag(command, &month)
	command.Flags().StringVar(&account, "account", "", "Account ID or exact name")
	command.MarkFlagsMutuallyExclusive("month", "since")
	command.MarkFlagsMutuallyExclusive("month", "until")
	completeFlags(command, a.completeAccounts(), "account")
	return command
}

var reportsSpendingTool = mcpTool{
	description: `Total outflows and inflows over a date range, one row per category with its group or, with by payee, one row per payee, sorted by net with the largest outflow first. Each row counts the transactions touching it, and details totals the whole range, with the dates it covers, even when rows stop at limit. Without since, until, or month the range is the current month; since alone has no end, and until alone starts one year back. Split lines count toward their own category and payee. Transfers between plan accounts and transactions in tracking accounts are left out, so the totals are real spending and income. Use it to answer how much went where; use transactions_list for the transactions themselves.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[spendingRecord](),
	recordDoc:   "Spending report",
	details:     reflect.TypeFor[spendingDetails](),
	args: map[string]mcpArg{
		"month":   {description: "Report this month: current, YYYY-MM, or YYYY-MM-01"},
		"account": {description: "Only this account: an account ID or exact name"},
	},
}
