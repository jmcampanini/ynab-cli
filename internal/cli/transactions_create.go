package cli

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/input"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// maxImportIDLength is the API's limit on import_id.
const maxImportIDLength = 36

// splitLine is one parsed --split value before its category is resolved.
type splitLine struct {
	amount   string
	category string
	memo     string
}

// parseSplit parses CATEGORY=AMOUNT[:memo]. The first "=" ends the
// category, so "Group: Name" is fine, and the first ":" after it starts
// the memo, which an amount never contains.
func parseSplit(text string) (splitLine, error) {
	category, rest, found := strings.Cut(text, "=")
	if !found || category == "" || rest == "" {
		return splitLine{}, flagErrorf("invalid --split %q: use CATEGORY=AMOUNT or CATEGORY=AMOUNT:memo", text)
	}
	amount, memo, _ := strings.Cut(rest, ":")
	return splitLine{amount: amount, category: category, memo: memo}, nil
}

// parseSplits parses every --split value. A split has two lines or more:
// one line would only lock a single category into a split whose lines
// the API can never change.
func parseSplits(texts []string) ([]splitLine, error) {
	if len(texts) == 1 {
		return nil, flagErrorf("a split needs two or more --split lines; for one category, use --category")
	}
	lines := make([]splitLine, len(texts))
	for i, text := range texts {
		var err error
		if lines[i], err = parseSplit(text); err != nil {
			return nil, err
		}
	}
	return lines, nil
}

func newTransactionsCreate(a *app) *cobra.Command {
	var output outputFlags
	var fields transactionFields
	var dryRun bool
	var importID string
	var splits []string
	command := &cobra.Command{
		Use: "create --account A --date D --amount N [flags]", Short: "Create a transaction, split, or transfer",
		Long: `Create one transaction in the configured plan and print it as stored,
in the shape of 'transactions get'. --account, --date, and --amount are
required; the amount is in currency units with outflows negative, at the
plan's decimal precision, and the API rejects a future date.

--payee takes a payee ID or name; a name that matches no payee creates
one. --transfer-to instead makes the transaction a transfer to that
account, and --category is then refused when both accounts are plan
accounts, since the API ignores it. --category takes an ID, an exact
name, or "Group: Name"; a Credit Card Payments category is refused, since
the API ignores it and a card payment is a transfer. --cleared defaults
to uncleared and --approved to false, as in the API. --flag sets a color.
--import-id is at most 36 characters. The API refuses one already on a
transaction of the account, and the error names that transaction, so a
create retried after an uncertain result never records it twice.
'transactions list --import-id' also finds it.

--split CATEGORY=AMOUNT[:memo], given two or more times, creates a split;
the amounts must sum to --amount and --category is then refused. The
category ends at the first =, so a category whose name holds = is named
by ID. The API cannot change the lines of a split once it exists.

Requests: the plans endpoint, the accounts endpoint, the payees endpoint
with --payee, the categories endpoint with --category or --split, then
the create. A dry run makes every read and skips the create. When the
API refuses a duplicate --import-id, the account's transactions since
the create's date are read to name the one that has it, and if it is
older, the account's transactions since the plan's first month.

` + writeHelp + "\n\n" + planHelp + "\n\n" + dateFlagHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab transactions create --account "Cash on Hand" --date today \
    --amount -1.00 --payee "CLI test" --category Groceries --dry-run
  ynab transactions create --account Checking --date 2026-09-14 --amount -100 \
    --payee Costco --split "Groceries=-60" --split "Household=-40:paper towels"
  ynab transactions create --account Checking --date today --amount -500 \
    --transfer-to Savings --allow-writes`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			if len(importID) > maxImportIDLength {
				return flagErrorf("--import-id is %d characters; the API allows at most %d", len(importID), maxImportIDLength)
			}
			if len(splits) > 0 && cmd.Flags().Changed("category") {
				return flagErrorf("--split and --category cannot be combined; a split's lines carry the categories")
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
			if transfer != nil && change.CategoryID != nil {
				if err := transferCategoryConflict(s.accountByID(change.AccountID), *transfer); err != nil {
					return err
				}
			}
			change.ImportID = importID
			if change.Subtransactions, err = s.resolveSplits(cmd, lines, new(ynab.Amount(*change.Milliunits))); err != nil {
				return err
			}

			if s.dryRun {
				summary := s.summary("created", "create", 1)
				if change.PayeeName != nil {
					summary += fmt.Sprintf(" and the payee %q", *change.PayeeName)
				}
				return s.printTransaction(cmd, output, s.preview(ynab.Transaction{}, change), summary)
			}
			stored, err := s.client.CreateTransaction(cmd.Context(), s.plan.ID, change)
			if err != nil {
				var apiErr *ynab.Error
				if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && importID != "" {
					return s.duplicateImport(cmd, change, err)
				}
				return err
			}
			// Only a payee name can create a payee, and the API may have
			// matched it to an existing one through a rename rule, so
			// creation is claimed from the stored record.
			summary := s.summary("created", "create", 1)
			if change.PayeeName != nil && stored.PayeeID != nil && !s.knownPayee(*stored.PayeeID) {
				summary += fmt.Sprintf(" and the payee %q", render.Text(stored.PayeeName))
			}
			return s.printTransaction(cmd, output, stored, summary)
		}),
	}
	output.bind(command, false)
	fields.bind(command)
	command.Flags().StringVar(&importID, "import-id", "", "Import id, at most 36 characters")
	command.Flags().StringArrayVar(&splits, "split", nil, "Split line CATEGORY=AMOUNT[:memo]; repeatable")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print what would be created without creating it")
	for _, name := range []string{"account", "date", "amount"} {
		_ = command.MarkFlagRequired(name)
	}
	completeTransactionFields(command, a)
	return command
}

// resolveSplits resolves each line's category and amount. total, when
// set, is the amount the lines must sum to.
func (s *writeSession) resolveSplits(cmd *cobra.Command, lines []splitLine, total *ynab.Amount) ([]ynab.SaveSubtransaction, error) {
	if len(lines) == 0 {
		return nil, nil
	}

	subtransactions := make([]ynab.SaveSubtransaction, len(lines))
	var sum ynab.Amount
	for i, line := range lines {
		category, err := s.category(cmd.Context(), line.category)
		if err != nil {
			return nil, err
		}
		amount, err := input.Amount(line.amount, s.plan)
		if err != nil {
			return nil, err
		}
		sum += amount
		subtransactions[i] = ynab.SaveSubtransaction{CategoryID: &category.ID, Milliunits: int64(amount)}
		if line.memo != "" {
			memo := line.memo
			subtransactions[i].Memo = &memo
		}
	}
	if total != nil && sum != *total {
		return nil, flagErrorf("--split lines total %s but --amount is %s", sum, *total)
	}
	return subtransactions, nil
}

// knownPayee reports whether the loaded payees carry the ID.
func (s *writeSession) knownPayee(id string) bool {
	for _, payee := range s.payees {
		if payee.ID == id {
			return true
		}
	}
	return false
}

var transactionsCreateTool = mcpTool{
	description: `Record one transaction and return it as stored. amount is in currency units, outflows negative, so a 12.50 purchase is -12.5. A payee name that matches nothing creates the payee. To move money between accounts, give transfer_to instead of payee; category is then refused between two plan accounts. For a split, give splits instead of category; they must sum to amount, and the API cannot change a split's lines later. A new transaction is uncleared and unapproved unless cleared or approved say otherwise. Future dates are refused.`,
	effect:      mcpCreates,
	record:      reflect.TypeFor[writeRecord](),
	recordDoc:   "Transaction",
	args: map[string]mcpArg{
		"amount":    {value: amountValue{}, description: "Amount in currency units, outflows negative"},
		"category":  {description: `Category ID, exact name, or "Group: Name"; credit card payment categories are refused, since a card payment is a transfer. Not with splits`},
		"memo":      {description: "Memo text"},
		"approved":  {value: boolValue{}, description: "Whether the transaction is approved; false, awaiting approval, by default"},
		"flag":      {description: "Flag color"},
		"import-id": {value: textValue{maxLength: maxImportIDLength}, description: "Import ID, at most 36 characters. Give one to retry safely after an uncertain result: a repeat is refused and names the transaction that has it"},
		"split":     {name: "splits", value: splitLinesValue{}, description: "The lines of a split transaction, two or more, which must sum to amount. Not with category"},
	},
}

// duplicateImport is the error for a create the API refused because the
// account already has a transaction with importID: it names that
// transaction, so a create retried after an uncertain result can be
// reconciled. When the lookup fails, the API's error stands.
func (s *writeSession) duplicateImport(cmd *cobra.Command, change ynab.SaveTransaction, err error) error {
	// A retried create carries the same date, so the account's
	// transactions since that date usually hold the duplicate; only when
	// they do not is the account read back to the plan's first month.
	for _, since := range []string{change.Date, s.plan.FirstMonth} {
		existing, lookupErr := s.client.AccountTransactions(cmd.Context(), s.plan.ID, change.AccountID, ynab.TransactionFilter{SinceDate: since})
		if lookupErr != nil {
			break
		}
		for _, tx := range existing {
			if render.Text(tx.ImportID) == change.ImportID {
				return fmt.Errorf("nothing created: import id %q is already on transaction %s (%s, %s, %s); see it with %w",
					change.ImportID, tx.ID, tx.Date, render.Text(tx.PayeeName), tx.Amount.Format(s.plan.CurrencyFormat), &commandHint{commands: [][]string{{"transactions", "get", tx.ID}}})
			}
		}
	}
	return fmt.Errorf("nothing created: import id %q is already on a transaction of the account: %w", change.ImportID, err)
}
