package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// Shared machinery for the month writes: the session with one month
// loaded, the ready-to-assign operand, the checks against available
// money, and the sequenced assigned-amount writes with their
// partial-failure report.

// readyToAssignOperand is the operand that names the plan's unassigned money
// where --from or --to expects a category.
const readyToAssignOperand = "ready-to-assign"

// monthSession is a write session with the categories endpoint and one
// month loaded, so every category's amounts for that month and the
// month's ready to assign are in hand before any write.
type monthSession struct {
	*writeSession
	apiMonth string
	month    ynab.Month
	rows     map[string]ynab.Category
}

// openMonth parses the month operand, applies the write gate, and reads
// the plan, the categories, and the month.
func (a *app) openMonth(cmd *cobra.Command, dryRun bool, monthText string) (*monthSession, error) {
	apiMonth, err := dates.Month(monthText, a.deps.now())
	if err != nil {
		return nil, err
	}
	s, err := a.openWrite(cmd, dryRun)
	if err != nil {
		return nil, err
	}

	ctx := cmd.Context()
	if s.categories, err = s.client.Categories(ctx, s.plan.ID); err != nil {
		return nil, err
	}
	month, err := s.client.Month(ctx, s.plan.ID, apiMonth)
	if err != nil {
		return nil, err
	}
	return &monthSession{writeSession: s, apiMonth: apiMonth, month: month, rows: ynab.CategoriesByID(month.Categories)}, nil
}

// shortMonth is the session's month as YYYY-MM.
func (ms *monthSession) shortMonth() string {
	return dates.ShortMonth(ms.apiMonth)
}

// monthCategory is a category with its group and its amounts for the
// session's month.
type monthCategory struct {
	category ynab.Category
	group    ynab.CategoryGroup
}

// qualifiedName is the "Group: Name" form, which names the category
// unambiguously in summaries and reversal commands.
func (m monthCategory) qualifiedName() string {
	return m.group.Name + ": " + m.category.Name
}

// category resolves an operand as 'categories get' does and returns the
// category with the month's amounts. Internal categories, which the API
// assigns to itself, are refused. Credit card payment categories are
// allowed, since assigning to them funds the card's payment.
func (ms *monthSession) category(query string) (monthCategory, error) {
	category, group, err := selection.Category(query, ms.categories)
	if err != nil {
		return monthCategory{}, err
	}
	if category.Internal {
		return monthCategory{}, fmt.Errorf("category %q is internal; the API assigns to it itself", query)
	}
	row, ok := ms.rows[category.ID]
	if !ok {
		return monthCategory{}, fmt.Errorf("category %q is missing from month %s", category.Name, ms.shortMonth())
	}
	return monthCategory{category: row, group: group}, nil
}

// moneySource is where a move takes money from or sends it to: a
// category, or the month's ready to assign.
type moneySource struct {
	category      monthCategory
	readyToAssign bool
}

// source resolves a --from or --to operand.
func (ms *monthSession) source(query string) (moneySource, error) {
	if strings.EqualFold(query, readyToAssignOperand) {
		return moneySource{readyToAssign: true}, nil
	}
	category, err := ms.category(query)
	if err != nil {
		return moneySource{}, err
	}
	return moneySource{category: category}, nil
}

func (m moneySource) name() string {
	if m.readyToAssign {
		return "ready to assign"
	}
	return m.category.qualifiedName()
}

// same reports whether both operands name the same category.
func (m moneySource) same(other moneySource) bool {
	return !m.readyToAssign && !other.readyToAssign && m.category.category.ID == other.category.category.ID
}

// available is what the source can give: the category's available
// amount, or the month's ready to assign.
func (ms *monthSession) available(source moneySource) ynab.Amount {
	if source.readyToAssign {
		return ms.month.ReadyToAssign
	}
	return source.category.category.Available
}

// checkAvailable refuses taking amount from a source that has less,
// unless --force was given. smaller names the smaller request the command
// can make instead, such as "fund fewer categories"; empty when it has
// none.
func (ms *monthSession) checkAvailable(source moneySource, amount ynab.Amount, force bool, smaller string) error {
	available := ms.available(source)
	if force || available >= amount {
		return nil
	}
	if smaller != "" {
		smaller += ", or "
	}
	currency := ms.plan.CurrencyFormat
	return fmt.Errorf("no money moved: %s has %s available in %s, less than the %s needed; %stake it from another source with --from; --force takes it anyway and leaves %s negative",
		source.name(), available.Format(currency), ms.shortMonth(), amount.Format(currency), smaller, source.name())
}

// assignment is one assigned-amount write: the category's row before the
// write and the value to write.
type assignment struct {
	assigned ynab.Amount
	before   monthCategory
}

// delta is the change the write makes to the assigned amount.
func (w assignment) delta() ynab.Amount {
	return w.assigned - w.before.category.Assigned
}

// preview applies the write arithmetically, as a dry run shows it:
// available moves by the delta, and an underfunded amount shrinks by it
// down to zero. The target's overall funded and left amounts and percent
// complete are left out, since only the API computes them.
func (w assignment) preview() ynab.Category {
	after := w.before.category
	delta := w.delta()
	after.Assigned = w.assigned
	after.Available += delta
	if after.TargetUnderfunded != nil {
		underfunded := max(0, *after.TargetUnderfunded-delta)
		after.TargetUnderfunded = &underfunded
	}
	after.TargetOverallFunded, after.TargetOverallLeft, after.TargetPercentComplete = nil, nil, nil
	return after
}

// monthPreviewNote is the diagnostic a month write's dry run prints when
// a row it previews has a target.
const monthPreviewNote = "dry run: target overall_funded, overall_left, and percent_complete are left out because only the API computes them; underfunded shrinks by the amount assigned"

// monthWriteDetails are the facts behind a month write's summary: the
// money's source with its balance before and after, and each category's
// assigned amount before and after.
type monthWriteDetails struct {
	Month   string           `json:"month" jsonschema:"YYYY-MM the write changes"`
	Total   ynab.Amount      `json:"total" jsonschema:"the total amount assigned"`
	Source  moneyBalance     `json:"source" jsonschema:"where the money came from"`
	Changes []assignedChange `json:"changes" jsonschema:"each category's assigned amount, in the order written; empty when nothing needed money"`
}

// moneyBalance is a money source with what it had available before the
// write and what it has after.
type moneyBalance struct {
	ID              string      `json:"id,omitempty" jsonschema:"category id; omitted for ready to assign"`
	Name            string      `json:"name" jsonschema:"\"Group: Name\", or \"ready to assign\""`
	AvailableBefore ynab.Amount `json:"available_before" jsonschema:"amount available before the write"`
	AvailableAfter  ynab.Amount `json:"available_after" jsonschema:"amount available after the write; negative when the write overdraws it"`
}

// assignedChange is one category's assigned amount before and after.
type assignedChange struct {
	ID             string      `json:"id" jsonschema:"category id"`
	Name           string      `json:"name" jsonschema:"\"Group: Name\""`
	AssignedBefore ynab.Amount `json:"assigned_before" jsonschema:"amount assigned before the write"`
	AssignedAfter  ynab.Amount `json:"assigned_after" jsonschema:"amount assigned after the write"`
	Change         ynab.Amount `json:"change" jsonschema:"assigned_after minus assigned_before"`
}

// noteMoneyMove reports a month write's source balance and assigned
// changes to a caller that asked for details.
func (ms *monthSession) noteMoneyMove(cmd *cobra.Command, source moneySource, total ynab.Amount, writes []assignment) {
	balance := moneyBalance{Name: source.name(), AvailableBefore: ms.available(source), AvailableAfter: ms.available(source) - total}
	if !source.readyToAssign {
		balance.ID = source.category.category.ID
	}
	changes := []assignedChange{}
	for _, write := range writes {
		if !source.readyToAssign && source.same(moneySource{category: write.before}) {
			continue
		}
		changes = append(changes, assignedChange{
			ID: write.before.category.ID, Name: write.before.qualifiedName(),
			AssignedBefore: write.before.category.Assigned, AssignedAfter: write.assigned, Change: write.delta(),
		})
	}
	noteDetails(cmd, monthWriteDetails{Month: ms.shortMonth(), Total: total, Source: balance, Changes: changes})
}

// reversal is the assign command that undoes the write, with the plan,
// the month, and --allow-writes spelled out so it runs as pasted from
// any shell. The category is named by ID, which needs no quoting.
func (w assignment) reversal(planID, month string, digits int) string {
	mode, amount := "--subtract", w.delta()
	if amount < 0 {
		mode, amount = "--add", -amount
	}
	return fmt.Sprintf("ynab months assign %s %s %s --plan %s --month %s --allow-writes", w.before.category.ID, amount.Decimal(digits), mode, planID, month)
}

// apply performs the writes in order and prints the resulting rows. A
// dry run previews every row without writing. When a later write fails,
// the rows already written are printed, and the error names each write
// applied with the command that reverses it, so nothing succeeds
// silently.
func (ms *monthSession) apply(cmd *cobra.Command, output outputFlags, writes []assignment, summary string) error {
	ctx := cmd.Context()
	var records []categoryview.Record
	for i, write := range writes {
		after := write.preview()
		if !ms.dryRun {
			var err error
			after, err = ms.client.UpdateMonthCategory(ctx, ms.plan.ID, ms.apiMonth, write.before.category.ID, write.assigned)
			if err != nil {
				err = fmt.Errorf("write %d of %d, %s: %w", i+1, len(writes), write.before.qualifiedName(), err)
				if i == 0 {
					return err
				}
				return errors.Join(ms.partialFailure(err, writes[:i]), ms.printCategories(cmd, output, records, fmt.Sprintf("%s of %d applied before the failure", render.CountNoun(i, "write", "writes"), len(writes))))
			}
		}
		records = append(records, categoryview.NewRecord(after, write.before.group, ms.apiMonth))
	}
	if ms.dryRun && slices.ContainsFunc(records, func(record categoryview.Record) bool { return record.Target != nil }) {
		// The note is a diagnostic; losing it must not fail the command.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), monthPreviewNote)
	}
	return ms.printCategories(cmd, output, records, summary)
}

// partialFailure extends a write error with the writes already applied
// and the commands that reverse them, in the order to run them.
func (ms *monthSession) partialFailure(err error, applied []assignment) error {
	reversals := make([]string, len(applied))
	for i, write := range applied {
		reversals[i] = write.reversal(ms.plan.ID, ms.shortMonth(), ynab.DecimalDigits(ms.plan))
	}
	return fmt.Errorf("%w; %s already applied, reverse with: %s", err, render.CountNoun(len(applied), "write", "writes"), strings.Join(reversals, " && "))
}

// printCategories writes the rows in the chosen format; human output is
// a flat table in the 'categories list' columns followed by the summary.
// Machine output carries no summary, so when there are no rows to
// print the summary goes to stderr as a diagnostic.
func (ms *monthSession) printCategories(cmd *cobra.Command, output outputFlags, records []categoryview.Record, summary string) error {
	noteSummary(cmd, summary)
	out := cmd.OutOrStdout()
	marked := categoryview.WriteRecords(records, ms.dryRun)
	if (output.jsonl || output.csv) && len(records) == 0 {
		// Losing the diagnostic must not fail the command.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), summary)
	}
	switch {
	case output.jsonl:
		return render.JSONL(out, marked)
	case output.csv:
		return render.CSV(out, marked)
	}

	colors := ms.app.palette(cmd)
	rows := make([][]render.Cell, len(records))
	for i, record := range records {
		rows[i] = categoryview.Row(record, "", ms.plan.CurrencyFormat, colors)
	}
	if err := render.Table(out, categoryview.Columns, rows); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, summary)
	return err
}

// monthWriteHelp is the requests and checks paragraph the month writes
// share.
const monthWriteHelp = `Month writes:
  Every month write reads the plans endpoint, the categories endpoint,
  and the month, then sends one request per category changed, in the
  order the command states. Writes are not atomic: when a later one
  fails, the rows already written are printed, the exit status is 1, and
  the error names each write applied with the exact 'ynab months assign'
  command that reverses it, by category ID with the plan and month set.
  When there is nothing to write, the summary goes to stdout in human
  output and to stderr with --jsonl or --csv, which print no records. A
  dry run makes the reads, applies the arithmetic, and prints the rows as
  they would be: assigned and available move by the change, and an
  underfunded amount shrinks by it; the target's overall_funded,
  overall_left, and percent_complete, which only the API computes, are
  left out, with a note on stderr. CATEGORY is an ID, an exact name, or
  "Group: Name" as in 'categories get'; credit card payment categories
  are allowed, internal ones are not. ready-to-assign, matched ignoring
  case, names the month's unassigned money.`

// transfer plans the writes of a move: the source's subtraction first,
// then the target's addition, each left out for ready to assign.
func (ms *monthSession) transfer(source, target moneySource, amount ynab.Amount) []assignment {
	var writes []assignment
	if !source.readyToAssign {
		writes = append(writes, assignment{assigned: source.category.category.Assigned - amount, before: source.category})
	}
	if !target.readyToAssign {
		writes = append(writes, assignment{assigned: target.category.category.Assigned + amount, before: target.category})
	}
	return writes
}
