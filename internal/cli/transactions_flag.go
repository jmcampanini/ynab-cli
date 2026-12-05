package cli

import (
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newTransactionsFlag(a *app) *cobra.Command {
	var output outputFlags
	var dryRun bool
	var color string
	command := &cobra.Command{
		Use: "flag --flag COLOR|none ID...", Short: "Set or remove the flag on transactions",
		Long: `Set one flag color on the transactions named through one bulk update
and print the stored records in the shape of 'transactions list'.
--flag takes red, orange, yellow, green, blue, purple, or none, which
removes the flag. A flag's custom name belongs to the color in the app
and cannot be set here. --color controls terminal styling, as on every
other command.

Requests: the plans endpoint, the accounts endpoint, then one bulk
update per 100 transactions.

` + writeHelp + "\n\n" + bulkHelp + "\n\n" + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions flag --flag red 7a3e... --dry-run
  ynab transactions flag --flag none 7a3e... 9c1d... --allow-writes`,
		Args: cobra.MinimumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if err := requireIDs(args); err != nil {
				return err
			}
			s, err := a.openTransactionWrite(cmd, dryRun)
			if err != nil {
				return err
			}

			change := ynab.SaveTransaction{FlagColor: flagColorValue(color)}
			past := "flagged"
			if color == "none" {
				past = "unflagged"
			}
			return s.bulk(cmd, output, bulkWrite{base: "flag", change: change, ids: args, past: past})
		}),
	}
	output.bind(command, true)
	bindEnumFlag(command, &color, "flag", "color", "Flag color, or none to remove the flag", flagColors...)
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Preview the records without changing them")
	_ = command.MarkFlagRequired("flag")
	return command
}

var transactionsFlagTool = mcpTool{
	description: `Set one flag color on transactions, or none to remove the flag, and return them as stored.`,
	effect:      mcpSets,
	record:      reflect.TypeFor[writeRecord](),
	recordDoc:   "Transaction",
	operands:    []mcpOperand{{name: "ids", many: true, description: "IDs of the transactions to flag"}},
}
