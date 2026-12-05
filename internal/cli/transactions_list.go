package cli

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/input"
	"github.com/jmcampanini/ynab-cli/internal/register"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// transactionFilters is every list filter after name resolution and date
// parsing. Empty strings and nil amounts mean the filter is off.
type transactionFilters struct {
	register.Query
	categoryID string
	cleared    string
	flag       string
	max        *ynab.Amount
	memo       string
	importID   string
	min        *ynab.Amount
	payeeID    string
}

// byName reports whether a category or payee filter is on, which is when
// the summary totals matching lines rather than whole transactions.
func (f transactionFilters) byName() bool {
	return f.categoryID != "" || f.payeeID != ""
}

// matching applies the client-side filters and returns the amount the
// summary counts: the transaction's amount, or under a category or payee
// filter the total of the lines that match. A line without a payee
// inherits the parent's. A split whose own payee matches while every line
// names another payee is kept with its whole amount.
func (f transactionFilters) matching(tx ynab.Transaction) (ynab.Amount, bool) {
	if f.Unapproved && tx.Approved ||
		f.cleared != "" && tx.Cleared != f.cleared ||
		f.flag != "" && !f.flagMatches(tx) ||
		f.min != nil && tx.Amount < *f.min ||
		f.max != nil && tx.Amount > *f.max ||
		f.memo != "" && !memoMatches(tx, f.memo) ||
		f.importID != "" && render.Text(tx.ImportID) != f.importID {
		return 0, false
	}
	if !f.byName() {
		return tx.Amount, true
	}
	if len(tx.Subtransactions) == 0 {
		if f.nameMatches(tx.CategoryID, tx.PayeeID) {
			return tx.Amount, true
		}
		return 0, false
	}
	var total ynab.Amount
	matched := false
	for _, line := range tx.Subtransactions {
		payeeID := line.PayeeID
		if payeeID == nil {
			payeeID = tx.PayeeID
		}
		if f.nameMatches(line.CategoryID, payeeID) {
			total += line.Amount
			matched = true
		}
	}
	if !matched && f.nameMatches(tx.CategoryID, tx.PayeeID) {
		return tx.Amount, true
	}
	return total, matched
}

func (f transactionFilters) nameMatches(categoryID, payeeID *string) bool {
	return (f.categoryID == "" || categoryID != nil && *categoryID == f.categoryID) &&
		(f.payeeID == "" || payeeID != nil && *payeeID == f.payeeID)
}

func (f transactionFilters) flagMatches(tx ynab.Transaction) bool {
	color := render.Text(tx.FlagColor)
	if f.flag == "none" {
		return color == ""
	}
	return color == f.flag
}

func memoMatches(tx ynab.Transaction, memo string) bool {
	if containsFold(render.Text(tx.Memo), memo) {
		return true
	}
	for _, line := range tx.Subtransactions {
		if containsFold(render.Text(line.Memo), memo) {
			return true
		}
	}
	return false
}

func newTransactionsList(a *app) *cobra.Command {
	var output outputFlags
	var account, category, payee, since, until, month, cleared, flag, memo, importID, minText, maxText string
	var unapproved, uncategorized bool
	command := &cobra.Command{
		Use: "list", Short: "List the plan's transactions with filters",
		Long: `List the configured plan's transactions, oldest first, with one row per
transaction and a split's lines indented beneath it under the category
"Split". Columns: date, account, payee, category, memo, amount, cleared,
approved, and flag. The summary line carries the count and the net total.

Filters combine with AND. --account, --category, and --payee take an ID
or the exact name, matched case-insensitively; categories also take
"Group: Name". --category and --payee match a transaction whose own
category or payee matches, or any line of a split that does; the whole
transaction is shown and the summary totals only the matching lines.
--since and --until bound the date range; --month is that month's range,
and with --since or --until the range is where they overlap. Without
--since or --month the API returns one year back. --unapproved
and --uncategorized keep transactions awaiting approval or a category.
--uncategorized excludes tracking-account transactions and transfers
between plan accounts, since those do not need categories.
--cleared takes uncleared, cleared, or reconciled. --flag takes a color or
none for unflagged. --memo keeps memos containing the text, ignoring
case, on the transaction or any line. --import-id keeps the transaction
with that import ID, such as one 'transactions create --import-id' gave.
--min and --max bound the signed amount: outflows are negative, so --max
-100 keeps outflows of 100 or more and --min 0 keeps inflows.

The API serves the request from the most specific of the account, month,
and plan listings, with --since, --until, and one of --unapproved or
--uncategorized applied by the API and the rest applied here. Three
requests: the plans endpoint, the accounts endpoint (which names transfer
targets and resolves --account), then the listing. --category and --payee
each add one request to resolve the name. --csv keeps a split's lines as
compact JSON in the subtransactions cell, with one row per transaction.

` + planHelp + "\n\n" + dateHelp + "\n\n" + monthHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions list --since 2026-08-01 --until 2026-08-31 --csv
  ynab transactions list --account Visa --unapproved
  ynab transactions list --category Groceries --month 2026-08
  ynab transactions list --payee Costco --min -200 --max -50
  ynab transactions list --memo refund --jsonl | jq .amount
  ynab transactions list --jsonl >> history.jsonl`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			filters := transactionFilters{cleared: cleared, flag: flag, memo: memo, importID: importID, Query: register.Query{Unapproved: unapproved, Uncategorized: uncategorized}}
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
			if cmd.Flags().Changed("month") {
				if filters.Month, err = dates.Month(month, a.deps.now()); err != nil {
					return err
				}
			}
			if filters.min, err = optionalAmountFlag(minText); err != nil {
				return err
			}
			if filters.max, err = optionalAmountFlag(maxText); err != nil {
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
			if category != "" {
				groups, err := client.Categories(cmd.Context(), plan.ID)
				if err != nil {
					return err
				}
				found, _, err := selection.Category(category, groups)
				if err != nil {
					return err
				}
				filters.categoryID = found.ID
			}
			if payee != "" {
				payees, err := client.Payees(cmd.Context(), plan.ID)
				if err != nil {
					return err
				}
				found, err := selection.Payee(payee, payees)
				if err != nil {
					return err
				}
				filters.payeeID = found.ID
			}
			transactions, err := filters.Listing().Fetch(cmd.Context(), client, plan.ID, filters.Query)
			if err != nil {
				return err
			}

			if filters.Uncategorized {
				transactions = ynab.TransactionsNeedingCategory(transactions, accounts)
			}
			names := selection.NewAccountNames(accounts)
			var records []transactionRecord
			var total ynab.Amount
			for _, tx := range transactions {
				amount, ok := filters.matching(tx)
				if !ok {
					continue
				}
				total += amount
				records = append(records, newTransactionRecord(tx, names))
			}

			summary := transactionSummary(len(records), total, filters.byName(), plan.CurrencyFormat)
			noteSummary(cmd, summary)
			since, until := filters.Range()
			noteDetails(cmd, listDetails{Total: total, MatchingLinesOnly: filters.byName(), Since: since, Until: until})
			records = limitRecords(&output, records)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, records)
			}
			if err := render.Table(out, transactionColumns, transactionRows(records, plan.CurrencyFormat)); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	command.Flags().StringVar(&account, "account", "", "Account ID or exact name")
	command.Flags().StringVar(&category, "category", "", "Category ID, exact name, or \"Group: Name\"")
	command.Flags().StringVar(&payee, "payee", "", "Payee ID or exact name")
	command.Flags().StringVar(&since, "since", "", "Earliest date: YYYY-MM-DD, today, yesterday")
	command.Flags().StringVar(&until, "until", "", "Latest date: YYYY-MM-DD, today, yesterday")
	command.Flags().StringVar(&month, "month", "", "Month: current, YYYY-MM, YYYY-MM-01")
	command.Flags().BoolVar(&unapproved, "unapproved", false, "Only transactions awaiting approval")
	command.Flags().BoolVar(&uncategorized, "uncategorized", false, "Only transactions without a category")
	bindEnumFlag(command, &cleared, "cleared", "state", "Cleared state: uncleared, cleared, reconciled", clearedStates...)
	bindEnumFlag(command, &flag, "flag", "color", "Flag color, or none for unflagged", flagColors...)
	command.Flags().StringVar(&memo, "memo", "", "Memo contains this text, ignoring case")
	command.Flags().StringVar(&importID, "import-id", "", "Only the transaction with this import ID")
	command.Flags().StringVar(&minText, "min", "", "Smallest signed amount, such as -100 or 0")
	command.Flags().StringVar(&maxText, "max", "", "Largest signed amount, such as -50")
	completeFlags(command, a.completeAccounts(), "account")
	completeFlags(command, a.completeCategories(), "category")
	completeFlags(command, a.completePayees(), "payee")
	return command
}

// optionalAmountFlag parses an amount flag at milliunit precision, nil
// when the flag is unset. An invalid value fails before any request.
func optionalAmountFlag(text string) (*ynab.Amount, error) {
	if text == "" {
		return nil, nil
	}
	amount, err := ynab.ParseAmount(text, 3)
	if err != nil {
		return nil, err
	}
	return &amount, nil
}

// containsFold reports whether text contains substring ignoring case.
func containsFold(text, substring string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(substring))
}

// listDetails are the facts behind the summary line of a transaction
// listing, for every match whatever the limit.
type listDetails struct {
	Total             ynab.Amount `json:"total" jsonschema:"net amount of every match, or of the matching split lines when matching_lines_only"`
	MatchingLinesOnly bool        `json:"matching_lines_only" jsonschema:"true when a category or payee filter makes total count only the matching split lines"`
	Since             string      `json:"since,omitempty" jsonschema:"first date searched, YYYY-MM-DD; omitted when the API's one-year default window applies"`
	Until             string      `json:"until,omitempty" jsonschema:"last date searched, YYYY-MM-DD; omitted when the range has no end"`
}

// transactionSummary is the count line under a transaction table: the
// count and the net total, or the total of the matching lines when a
// category or payee filter selected them.
func transactionSummary(count int, total ynab.Amount, matchingLines bool, currency *ynab.CurrencyFormat) string {
	if matchingLines {
		return fmt.Sprintf("%s, matching lines total %s", render.TransactionCount(count), total.Format(currency))
	}
	return fmt.Sprintf("%s, total %s", render.TransactionCount(count), total.Format(currency))
}

var transactionsListTool = mcpTool{
	description: `Search the register and return the matching transactions. Filters combine with AND. Records come oldest first, and without since or month the API looks back one year, so set since or month to see recent activity. month with since or until searches the dates where they overlap, which details echoes. A split is one record with its lines in subtransactions; category and payee filters match it by any line. details totals every match, even past limit, counting only the matching lines under a category or payee filter. For totals by category or payee, reports_spending is cheaper.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[transactionRecord](),
	recordDoc:   "Transaction",
	details:     reflect.TypeFor[listDetails](),
	brief:       transactionBrief,
	args: map[string]mcpArg{
		"account":       {description: "Only this account: an account ID or exact name, matched ignoring case"},
		"category":      {description: `Only transactions in this category, or splits with a line in it: a category ID, exact name, or "Group: Name"`},
		"payee":         {description: "Only transactions with this payee, or splits with a line for it: a payee ID or exact name"},
		"month":         {description: "Only this month: current, YYYY-MM, or YYYY-MM-01"},
		"uncategorized": {description: "Only transactions that need a category; tracking-account transactions and transfers between plan accounts never do"},
		"min":           {name: "min_amount", value: amountValue{}, description: "Smallest signed amount to keep; outflows are negative, so 0 keeps only inflows and -100 drops outflows larger than 100"},
		"import-id":     {description: "Only the transaction with this import ID; set since for one older than a year"},
		"max":           {name: "max_amount", value: amountValue{}, description: "Largest signed amount to keep; outflows are negative, so -100 keeps outflows of 100 or more"},
	},
}

// transactionBrief are the transaction fields a listing tool leaves out:
// the IDs beside the names the record gives, and import provenance.
// transactions_get returns them.
var transactionBrief = []string{
	"account_id", "payee_id", "category_id", "transfer_account_id", "transfer_transaction_id",
	"matched_transaction_id", "import_id", "import_payee_name", "import_payee_name_original",
	"subtransactions.payee_id", "subtransactions.category_id", "subtransactions.transfer_account_id",
	"subtransactions.transfer_transaction_id",
}
