package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

var scheduledColumns = []render.Column{
	{Name: "NEXT DATE"}, {Name: "FREQUENCY"}, {Name: "ACCOUNT"}, {Name: "PAYEE"}, {Name: "CATEGORY"}, {Name: "MEMO"},
	{Name: "AMOUNT", Right: true},
}

// scheduledRows renders each scheduled transaction as a row with a
// split's lines indented beneath it.
func scheduledRows(records []scheduledRecord, currency *ynab.CurrencyFormat) [][]render.Cell {
	var rows [][]render.Cell
	for _, record := range records {
		rows = append(rows, []render.Cell{
			render.Plain(record.NextDate), render.Plain(record.Frequency), render.Plain(record.Account), render.Plain(record.Payee),
			render.Plain(record.Category), render.Plain(record.Memo), render.Amount(record.Amount, currency),
		})
		for _, line := range record.Subtransactions {
			rows = append(rows, []render.Cell{
				render.Plain(""), render.Plain(""), render.Plain(""), render.Plain(line.Payee), render.Plain("  " + line.Category), render.Plain(line.Memo),
				render.Amount(line.Amount, currency),
			})
		}
	}
	return rows
}

func newScheduledList(a *app) *cobra.Command {
	var output outputFlags
	command := &cobra.Command{
		Use: "list", Short: "List the plan's scheduled transactions",
		Long: `List the configured plan's scheduled transactions in the API's order.
Columns: next date, frequency in the API's spelling (such as monthly or
everyOtherWeek), account, payee, category, memo, and amount. A split
shows its lines indented beneath it under the category "Split". Three
requests: the plans endpoint, the accounts endpoint (which names transfer
targets), then the scheduled transactions endpoint. --csv keeps split
lines as compact JSON in the subtransactions cell.

` + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab scheduled list
  ynab scheduled list --jsonl | jq 'select(.frequency == "monthly")'`,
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
			scheduled, err := client.ScheduledTransactions(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}

			names := selection.NewAccountNames(accounts)
			records := make([]scheduledRecord, len(scheduled))
			for i, entry := range scheduled {
				records[i] = newScheduledRecord(entry, names)
			}

			summary := render.CountNoun(len(records), "scheduled transaction", "scheduled transactions")
			noteSummary(cmd, summary)
			records = limitRecords(&output, records)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, records)
			}
			if err := render.Table(out, scheduledColumns, scheduledRows(records, plan.CurrencyFormat)); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	return command
}

var scheduledListTool = mcpTool{
	description: `List the plan's scheduled transactions in the API's order, with next date, frequency, account, payee, category, memo, and amount; a split carries its lines.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[scheduledRecord](),
	recordDoc:   "Scheduled transaction",
	brief:       []string{"account_id", "payee_id", "category_id", "transfer_account_id", "subtransactions.payee_id", "subtransactions.category_id", "subtransactions.transfer_account_id"},
}
