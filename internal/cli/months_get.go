package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newMonthsGet(a *app) *cobra.Command {
	var output outputFlags
	command := &cobra.Command{
		Use: "get [MONTH]", Short: "Show one month's totals and its category rows",
		Long: `Show one month of the configured plan: its income, assigned, activity,
ready to assign, and age of money, then its category rows grouped and
subtotaled as 'ynab categories list --month MONTH' shows them, without
hidden categories. MONTH defaults to current. Three requests: the plans
endpoint, the categories endpoint for the group order, then the month.
--jsonl prints one object with the month's totals; the category rows come
from 'ynab categories list --month MONTH --jsonl'.

` + futureRefillHelp + "\n\n" + planHelp + "\n\n" + monthHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab months get
  ynab months get 2026-08
  ynab months get --jsonl | jq .ready_to_assign`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			monthText := config.DefaultMonth
			if len(args) == 1 {
				monthText = args[0]
			}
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
			groups, err := client.Categories(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}
			month, err := client.Month(cmd.Context(), plan.ID, apiMonth)
			if err != nil {
				return err
			}

			record := newMonthRecord(month)
			listing, err := categoryview.List(groups, ynab.CategoriesByID(month.Categories), month.Month, false)
			if err != nil {
				return err
			}

			a.warnFutureRefill(cmd, listing.Records(), plan.CurrencyFormat)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, []monthRecord{record})
			}
			currency := plan.CurrencyFormat
			err = render.Fields(out, [][2]string{
				{"month", record.Month},
				{"note", record.Note},
				{"income", record.Income.Format(currency)},
				{"assigned", record.Assigned.Format(currency)},
				{"activity", record.Activity.Format(currency)},
				{"ready to assign", record.ReadyToAssign.Format(currency)},
				{"age of money", render.OptionalInt(record.AgeOfMoney)},
			})
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintln(out); err != nil {
				return err
			}
			if err := render.Table(out, categoryview.Columns, listing.Rows(currency, a.palette(cmd))); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, listing.Summary())
			return err
		}),
	}
	output.bindRead(command, false)
	return command
}

var monthsGetTool = mcpTool{
	description: `Return one month's totals: income, assigned, activity, ready to assign, and age of money. categories_list with month gives its category rows.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[monthRecord](),
	recordDoc:   "Month",
	operands:    []mcpOperand{{name: "month", optional: true, description: "current (the default), YYYY-MM, or YYYY-MM-01"}},
}
