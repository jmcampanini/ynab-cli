package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/spf13/cobra"
)

// importRecord is the --jsonl shape of an import.
type importRecord struct {
	Count          int      `json:"count"`
	TransactionIDs []string `json:"transaction_ids"`
}

func newTransactionsImport(a *app) *cobra.Command {
	var output outputFlags
	var dryRun bool
	command := &cobra.Command{
		Use: "import", Short: "Import transactions from the linked accounts",
		Long: `Ask YNAB to import from every account linked to a bank, as the app's
import button does, and print how many transactions arrived; --jsonl
prints one object with the count and the transaction ids. Exit 0 whether
that is zero or more. Nothing is imported for accounts without a link or
in import error; 'accounts list' shows the link state. Three requests:
the plans endpoint, the accounts endpoint, then the import. A dry run
prints only the summary line, since the API offers no preview, and
prints nothing with --jsonl.

` + writeHelp + "\n\n" + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions import --allow-writes
  ynab transactions import --allow-writes --jsonl | jq .count`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			s, err := a.openTransactionWrite(cmd, dryRun)
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			if s.dryRun {
				summary := "dry run, nothing changed: would import from the linked accounts"
				noteSummary(cmd, summary)
				if output.jsonl {
					return nil
				}
				_, err := fmt.Fprintln(out, summary)
				return err
			}
			ids, err := s.client.ImportTransactions(cmd.Context(), s.plan.ID)
			if err != nil {
				return err
			}
			if ids == nil {
				ids = []string{}
			}
			summary := "imported " + render.TransactionCount(len(ids))
			noteSummary(cmd, summary)
			if output.jsonl {
				return render.JSONL(out, []importRecord{{Count: len(ids), TransactionIDs: ids}})
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bind(command, false)
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the summary line without importing")
	return command
}

var transactionsImportTool = mcpTool{
	description: `Ask YNAB to import from every account linked to a bank, as the app's import button does, and return one record with the count and IDs of the transactions that arrived. Accounts without a link or in import error are skipped; accounts_list shows the link state. The API has no preview, so a dry run returns only a summary and no records.`,
	effect:      mcpCreates,
	record:      reflect.TypeFor[importRecord](),
	recordDoc:   "Import",
}
