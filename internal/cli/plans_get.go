package cli

import (
	"reflect"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/selection"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/spf13/cobra"
)

func newPlansGet(a *app) *cobra.Command {
	var output outputFlags
	command := &cobra.Command{
		Use: "get", Short: "Show the configured plan's summary and settings",
		Long: `Show the configured plan: name, ID, first and last month, last
modification, and the currency and date format that human tables use.
One request to the plans endpoint. --jsonl prints one object.

` + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab plans get
  ynab plans get --plan Household --jsonl`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			// The plan is printed, so it is always read fresh, never from
			// the copy a server resolved at start.
			plan, err := selection.Plan(cmd.Context(), client, loaded.Config)
			if err != nil {
				return err
			}

			record := newPlanRecord(plan, true)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, []planRecord{record})
			}
			currency, dateFormat := "unavailable", "unavailable"
			if plan.CurrencyFormat != nil {
				currency = plan.CurrencyFormat.ISOCode + " (" + plan.CurrencyFormat.ExampleFormat + ")"
			}
			if plan.DateFormat != nil {
				dateFormat = plan.DateFormat.Format
			}
			return render.Fields(out, [][2]string{
				{"name", record.Name},
				{"id", record.ID},
				{"first month", record.FirstMonth},
				{"last month", record.LastMonth},
				{"last modified", record.LastModifiedOn.UTC().Format(time.DateTime)},
				{"currency", currency},
				{"date format", dateFormat},
			})
		}),
	}
	output.bindRead(command, false)
	return command
}

var plansGetTool = mcpTool{
	description: `Return the server's plan: name, ID, first and last month, last modification, currency, and date format.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[planRecord](),
	recordDoc:   "Plan",
}
