package cli

import (
	"fmt"
	"reflect"
	"sort"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// reviewRecord is a transaction record plus what it needs: approve,
// categorize, or both.
type reviewRecord struct {
	transactionRecord
	Needs string `json:"needs"`
}

// Values of a review record's needs field.
const (
	needsApprove    = "approve"
	needsBoth       = "both"
	needsCategorize = "categorize"
)

// reviewList merges the unapproved and uncategorized listings, oldest
// first, marking a transaction in both as needing both.
func reviewList(unapproved, uncategorized []ynab.Transaction, accounts selection.AccountNames) []reviewRecord {
	var records []reviewRecord
	index := map[string]int{}
	for _, tx := range unapproved {
		index[tx.ID] = len(records)
		records = append(records, reviewRecord{transactionRecord: newTransactionRecord(tx, accounts), Needs: needsApprove})
	}
	for _, tx := range uncategorized {
		if i, ok := index[tx.ID]; ok {
			records[i].Needs = needsBoth
			continue
		}
		records = append(records, reviewRecord{transactionRecord: newTransactionRecord(tx, accounts), Needs: needsCategorize})
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].Date < records[j].Date })
	return records
}

// reviewSummary counts what needs attention.
func reviewSummary(records []reviewRecord) string {
	if len(records) == 0 {
		return "nothing needs attention"
	}
	approve, categorize := 0, 0
	for _, record := range records {
		if record.Needs != needsCategorize {
			approve++
		}
		if record.Needs != needsApprove {
			categorize++
		}
	}
	verb := "need"
	if len(records) == 1 {
		verb = "needs"
	}
	return fmt.Sprintf("%s %s attention: %d to approve, %d to categorize", render.TransactionCount(len(records)), verb, approve, categorize)
}

var reviewColumns = []render.Column{
	{Name: "DATE"}, {Name: "ACCOUNT"}, {Name: "PAYEE"}, {Name: "CATEGORY"}, {Name: "MEMO"},
	{Name: "AMOUNT", Right: true}, {Name: "NEEDS"},
}

// reviewRows renders each record as transactionRows does, without the
// cleared, approved, and flag columns and with needs on the parent row.
func reviewRows(records []reviewRecord, currency *ynab.CurrencyFormat) [][]render.Cell {
	var rows [][]render.Cell
	for _, record := range records {
		rows = append(rows, []render.Cell{
			render.Plain(record.Date), render.Plain(record.Account), render.Plain(record.Payee), render.Plain(record.Category), render.Plain(record.Memo),
			render.Amount(record.Amount, currency), render.Plain(record.Needs),
		})
		for _, line := range record.Subtransactions {
			rows = append(rows, []render.Cell{
				render.Plain(""), render.Plain(""), render.Plain(line.Payee), render.Plain("  " + line.Category), render.Plain(line.Memo),
				render.Amount(line.Amount, currency), render.Plain(""),
			})
		}
	}
	return rows
}

func newTransactionsReview(a *app) *cobra.Command {
	var output outputFlags
	command := &cobra.Command{
		Use: "review", Short: "List the transactions awaiting approval or a category",
		Long: `List the configured plan's unapproved and uncategorized transactions in
one table, oldest first, with a needs column saying approve, categorize,
or both, and a summary line with the counts. The API's one-year default
window applies. Exit 0 whether or not anything needs attention; the
counts are the payload. Tracking-account transactions and transfers
between plan accounts do not need categories; unapproved ones still
appear for approval. Four requests: the plans endpoint, the accounts
endpoint, then the unapproved and uncategorized listings. Machine output
carries the transaction record plus needs; CSV keeps split lines as
compact JSON in the subtransactions cell.

` + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions review
  ynab transactions review --jsonl | jq -r 'select(.needs == "both") | .id'`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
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
			unapproved, err := client.Transactions(cmd.Context(), plan.ID, ynab.TransactionFilter{Type: ynab.TypeUnapproved})
			if err != nil {
				return err
			}
			uncategorized, err := client.Transactions(cmd.Context(), plan.ID, ynab.TransactionFilter{Type: ynab.TypeUncategorized})
			if err != nil {
				return err
			}

			records := reviewList(unapproved, ynab.TransactionsNeedingCategory(uncategorized, accounts), selection.NewAccountNames(accounts))
			summary := reviewSummary(records)
			noteSummary(cmd, summary)
			records = limitRecords(&output, records)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, records)
			}
			if err := render.Table(out, reviewColumns, reviewRows(records, plan.CurrencyFormat)); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	return command
}

var transactionsReviewTool = mcpTool{
	description: `List the transactions that need approval or a category, oldest first, each with needs: approve, categorize, or both. The API's one-year window applies. Tracking-account transactions and transfers between plan accounts never need a category.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[reviewRecord](),
	recordDoc:   "Transaction",
	brief:       transactionBrief,
}
