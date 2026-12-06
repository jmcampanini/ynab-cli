package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newCategoriesList(a *app) *cobra.Command {
	var output outputFlags
	var monthText string
	var includeHidden bool
	command := &cobra.Command{
		Use: "list", Short: "List the plan's categories by group for one month",
		Long: `List the configured plan's categories grouped by category group in the
plan's order. Each group row carries the subtotals of the categories shown
beneath it. Columns: assigned, activity, available, the target as its type
code and amount (see 'ynab categories get --help' for the codes), and the
amount still needed this month to stay on track. Hidden categories and
the categories of hidden groups are left out
unless --hidden is given, which shows them faint with a "(hidden)" suffix.
Internal groups, such as Credit Card Payments, are shown. Negative
available is red when color is on. Without --month, two requests: the
plans endpoint, then the categories endpoint, which carries the current
month. With --month, a third request fetches that month.

` + futureRefillHelp + "\n\n" + planHelp + "\n\n" + monthHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab categories list
  ynab categories list --month 2026-08
  ynab categories list --hidden
  ynab categories list --jsonl | jq 'select(.available < 0)'
  ynab categories list --csv > categories.csv`,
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
			groups, err := client.Categories(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}
			var monthValues map[string]ynab.Category
			if cmd.Flags().Changed("month") {
				month, err := client.Month(cmd.Context(), plan.ID, apiMonth)
				if err != nil {
					return err
				}
				monthValues = ynab.CategoriesByID(month.Categories)
			}

			listing, err := categoryview.List(groups, monthValues, apiMonth, includeHidden)
			if err != nil {
				return err
			}

			a.warnFutureRefill(cmd, listing.Records(), plan.CurrencyFormat)
			summary := listing.Summary()
			records := limitRecords(&output, listing.Records())
			listing = listing.First(len(records))
			noteSummary(cmd, summary)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, records)
			}
			if err := render.Table(out, categoryview.Columns, listing.Rows(plan.CurrencyFormat, a.palette(cmd))); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	bindMonthFlag(command, &monthText)
	command.Flags().BoolVar(&includeHidden, "hidden", false, "Include hidden categories and groups")
	return command
}

var categoriesListTool = mcpTool{
	description: `List the plan's categories for one month, group by group, each with assigned, activity, and available amounts and its target with what it still needs this month (target.underfunded). Use it to find category names and IDs, what is overspent (available below zero), and which targets need money. Hidden categories are left out unless hidden is set; internal ones, such as Inflow: Ready to Assign, are included and marked internal.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[categoryview.Record](),
	recordDoc:   "Category",
	brief: []string{
		"group_id", "target.cadence", "target.cadence_frequency", "target.day", "target.needs_whole_amount",
		"target.created_month", "target.months_to_assign", "target.overall_funded", "target.overall_left",
		"target.percent_complete", "target.snoozed_at",
	},
	args: map[string]mcpArg{
		"month": {description: "Month whose amounts to return: current, YYYY-MM, or YYYY-MM-01"},
	},
}
