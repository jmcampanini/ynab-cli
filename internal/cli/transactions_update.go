package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newTransactionsUpdate(a *app) *cobra.Command {
	var output outputFlags
	var fields transactionFields
	var splits []string
	var dryRun bool
	command := &cobra.Command{
		Use: "update ID... [field flags]", Short: "Change fields on one or more transactions",
		Long: `Apply the same field changes to every transaction named, through one
bulk update, and print the stored records in the shape of 'transactions
list'. At least one field flag is required; fields not named keep their
values. The flags are those of 'transactions create': --account, --date,
--amount, --payee or --transfer-to, --category, --memo (an empty value
clears it), --cleared, --approved (or --approved=false), and --flag (none
removes the flag).

--split CATEGORY=AMOUNT[:memo], given two or more times as for
'transactions create', turns one transaction that is not a split into
one, keeping its ID, cleared state, approval, and flag, as checked
against the real API. The lines must total its amount, or --amount when
given, and --category is refused. The API cannot change a split's lines
once it exists, and refuses a split on a tracking account or on a
transfer between plan accounts. There is no --import-id, because the API
treats it as a way to name a transaction rather than a field to set.
Bulk updates reject changes to a split's date or amount; --category is
ignored. Dry runs reject those date and amount changes too.
--transfer-to with --category is refused when the transaction and the
target are both plan accounts.

Requests: the plans endpoint, the accounts endpoint, the payees endpoint
with --payee, the categories endpoint with --category or --split, then
one bulk update per 100 transactions. --split, and --transfer-to with
--category and without --account, read the current records first, as a
dry run does; --split to check the transaction, --transfer-to to find
each transaction's account. --split sends category_id as null with the
lines, as the API asks when making a split.

` + writeHelp + "\n\n" + bulkHelp + "\n\n" + planHelp + "\n\n" + dateFlagHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions update 7a3e... --memo "reimbursed" --flag green --dry-run
  ynab transactions update 7a3e... 9c1d... --category "Bills: Internet"
  ynab transactions update 7a3e... --cleared reconciled --allow-writes`,
		Args: cobra.MinimumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if err := requireIDs(args); err != nil {
				return err
			}
			if !fields.given(cmd) && len(splits) == 0 {
				return flagErrorf("give at least one field to change, such as --memo or --category")
			}
			if len(splits) > 0 && len(uniqueIDs(args)) != 1 {
				return flagErrorf("--split takes one transaction; name one ID")
			}
			lines, err := parseSplits(splits)
			if err != nil {
				return err
			}

			s, err := a.openTransactionWrite(cmd, dryRun)
			if err != nil {
				return err
			}
			change, transfer, err := fields.resolve(cmd, s)
			if err != nil {
				return err
			}
			if change.Subtransactions, err = s.resolveSplits(cmd, lines, nil); err != nil {
				return err
			}
			write := bulkWrite{base: "update", change: change, ids: args, past: "updated"}
			if len(lines) > 0 {
				write.check = func(tx ynab.Transaction) error { return splitCheck(tx, change, s.plan.CurrencyFormat) }
			}
			if change.PayeeName != nil {
				write.note = fmt.Sprintf("and created the payee %q", *change.PayeeName)
			}
			if transfer != nil && change.CategoryID != nil {
				if change.AccountID != "" {
					if err := transferCategoryConflict(s.accountByID(change.AccountID), *transfer); err != nil {
						return err
					}
				} else {
					splitting := write.check
					write.check = func(tx ynab.Transaction) error {
						if splitting != nil {
							if err := splitting(tx); err != nil {
								return err
							}
						}
						return transferCategoryConflict(s.accountByID(tx.AccountID), *transfer)
					}
				}
			}
			return s.bulk(cmd, output, write)
		}),
	}
	output.bind(command, true)
	fields.bind(command)
	command.Flags().StringArrayVar(&splits, "split", nil, "Split line CATEGORY=AMOUNT[:memo]; repeatable")
	command.MarkFlagsMutuallyExclusive("split", "category")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Preview the records without changing them")
	completeTransactionFields(command, a)
	return command
}

// transactionFieldFlags are the flag names transactionFields binds.
var transactionFieldFlags = []string{"account", "date", "amount", "payee", "transfer-to", "category", "memo", "cleared", "approved", "flag"}

// given reports whether any field flag was set.
func (f *transactionFields) given(cmd *cobra.Command) bool {
	for _, name := range transactionFieldFlags {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

var transactionsUpdateTool = mcpTool{
	description: `Apply the same field changes to each transaction named and return them as stored; fields not given keep their values. A payee name that matches nothing creates the payee. splits turns one transaction into a split; the API cannot change a split's lines afterwards.`,
	effect:      mcpSets,
	record:      reflect.TypeFor[writeRecord](),
	recordDoc:   "Transaction",
	operands:    []mcpOperand{{name: "ids", many: true, description: "IDs of the transactions to change"}},
	args: map[string]mcpArg{
		"account":     {description: "Move to this account: ID or exact name"},
		"date":        {description: "YYYY-MM-DD, today, or yesterday"},
		"amount":      {value: amountValue{}, description: "Amount in currency units, outflows negative"},
		"payee":       {description: "Payee ID or name; a name that matches nothing creates the payee"},
		"transfer-to": {description: "Make it a transfer to this account: ID or exact name"},
		"category":    {description: `Category ID, exact name, or "Group: Name"`},
		"memo":        {description: "Memo text; an empty string clears it"},
		"approved":    {value: boolValue{}, description: "true marks approved, false unapproved"},
		"flag":        {description: "Flag color, or none to remove the flag"},
		"split":       {name: "splits", value: splitLinesValue{}, description: "Make one transaction that is not a split into one, keeping its ID, cleared state, approval, and flag, with these lines, which must total its amount or amount"},
	},
}

// splitCheck refuses splitting a transaction that is already a split, or
// whose amount, after the change, the lines do not total.
func splitCheck(tx ynab.Transaction, change ynab.SaveTransaction, currency *ynab.CurrencyFormat) error {
	if len(tx.Subtransactions) > 0 {
		return fmt.Errorf("transaction %s is already a split; the API cannot change its lines", tx.ID)
	}
	amount := tx.Amount
	if change.Milliunits != nil {
		amount = ynab.Amount(*change.Milliunits)
	}
	var sum ynab.Amount
	for _, line := range change.Subtransactions {
		sum += ynab.Amount(line.Milliunits)
	}
	if sum != amount {
		return fmt.Errorf("split lines total %s but transaction %s's amount is %s", sum.Format(currency), tx.ID, amount.Format(currency))
	}
	return nil
}
