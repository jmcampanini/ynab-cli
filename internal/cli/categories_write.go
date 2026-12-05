package cli

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"
	"github.com/jmcampanini/ynab-cli/internal/dates"
	"github.com/jmcampanini/ynab-cli/internal/input"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// Shared machinery for categories create and update: the target flags
// and the spec's rules for them, the dry-run preview, and the printing.

// targetFrequencies are the cadences the API's goal_frequency accepts.
var targetFrequencies = []string{"monthly", "weekly", "yearly"}

// targetCadences are the cadence codes a category reports for each
// frequency, as 'categories get' decodes them.
var targetCadences = map[string]int{"monthly": 1, "weekly": 2, "yearly": 13}

// targetFlags are the target flags create and update share, as typed.
type targetFlags struct {
	amount, date, frequency    string
	needsWholeAmount, noTarget bool
}

// targetFieldFlags are the target flags that set a field. create binds
// these; update binds --no-target alongside them.
var targetFieldFlags = []string{"target", "target-date", "target-frequency", "needs-whole-amount"}

func (f *targetFlags) bind(cmd *cobra.Command, update bool) {
	cmd.Flags().StringVar(&f.amount, "target", "", "Target amount in currency units")
	cmd.Flags().StringVar(&f.date, "target-date", "", "Target date: YYYY-MM-DD or YYYY-MM")
	bindEnumFlag(cmd, &f.frequency, "target-frequency", "frequency", "Repeat the target: monthly, weekly, yearly", targetFrequencies...)
	cmd.Flags().BoolVar(&f.needsWholeAmount, "needs-whole-amount", false, "Set aside the full amount each period")
	if update {
		cmd.Flags().BoolVar(&f.noTarget, "no-target", false, "Remove the target")
		for _, name := range targetFieldFlags {
			cmd.MarkFlagsMutuallyExclusive("no-target", name)
		}
	}
}

// validate applies the rules that need no read: the date's form, a
// weekly target takes no date, and on create a yearly one needs a date and
// every other target flag requires --target, since there is no target yet
// to change. On update a yearly target without --target-date is checked
// after the read, since it may keep the stored date.
func (f *targetFlags) validate(cmd *cobra.Command, create bool) error {
	flags := cmd.Flags()
	if flags.Changed("target-date") {
		if _, err := targetDate(f.date); err != nil {
			return err
		}
	}
	switch {
	case f.frequency == "weekly" && flags.Changed("target-date"):
		return flagErrorf("a weekly target has no date; drop --target-date or choose monthly or yearly")
	case create && f.frequency == "yearly" && !flags.Changed("target-date"):
		return errYearlyNeedsDate
	}
	if flags.Changed("target") {
		return nil
	}
	if create {
		for _, name := range []string{"target-date", "target-frequency", "needs-whole-amount"} {
			if flags.Changed(name) {
				return flagErrorf("%s requires --target on create", flagName(name))
			}
		}
	}
	return nil
}

// resolve fills the target fields of a save from the flags given. On a
// credit card payment category the API supports only the amount, so
// --target-frequency and --needs-whole-amount are refused there.
func (f *targetFlags) resolve(cmd *cobra.Command, s *writeSession, save *ynab.SaveCategory, creditCard bool) error {
	flags := cmd.Flags()
	if creditCard {
		for _, name := range []string{"target-frequency", "needs-whole-amount"} {
			if flags.Changed(name) {
				return flagErrorf("%s is not supported on a credit card payment category; the API allows only --target there", flagName(name))
			}
		}
	}
	if f.noTarget {
		save.TargetAmount = ynab.NullValue[int64]()
		return nil
	}

	if flags.Changed("target") {
		amount, err := input.Amount(f.amount, s.plan)
		if err != nil {
			return err
		}
		if amount <= 0 {
			return flagErrorf("--target must be positive")
		}
		save.SetTargetAmount(amount)
	}
	if flags.Changed("target-date") {
		// validate has already accepted the form.
		date, _ := targetDate(f.date)
		save.TargetDate = &date
	}
	if flags.Changed("target-frequency") {
		save.TargetFrequency = f.frequency
	}
	if flags.Changed("needs-whole-amount") {
		needsWhole := f.needsWholeAmount
		save.TargetNeedsWholeAmt = &needsWhole
	}
	return nil
}

// errYearlyNeedsDate refuses a yearly target with no date to be due on.
var errYearlyNeedsDate = flagErrorf("a yearly target needs --target-date, the date it is due each year")

// targetDate parses YYYY-MM-DD, or YYYY-MM as the first of that month,
// since by-date targets are month-granular. An invalid form fails before any request.
func targetDate(text string) (string, error) {
	if parsed, err := time.Parse(time.DateOnly, text); err == nil {
		return parsed.Format(time.DateOnly), nil
	}
	if parsed, err := time.Parse("2006-01", text); err == nil {
		return parsed.Format(time.DateOnly), nil
	}
	return "", flagErrorf("invalid --target-date %q: use YYYY-MM-DD or YYYY-MM", text)
}

// previewCategory applies a save to a category as the API does, for a
// dry run: an amount on a category without a target makes a "plan your
// spending" target, or a "monthly funding" one on a credit card payment
// category; a date changes the due date without changing the type; a frequency
// makes it repeat; null removes it. When the target changes, the progress
// the API computes from it, such as the underfunded amount, is left out.
func previewCategory(category ynab.Category, save ynab.SaveCategory, group ynab.CategoryGroup, creditCard bool) ynab.Category {
	if changesTarget(save) {
		category.TargetUnderfunded, category.TargetOverallFunded, category.TargetOverallLeft = nil, nil, nil
		category.TargetPercentComplete, category.TargetMonthsToAssign = nil, nil
	}
	if save.Name != "" {
		category.Name = save.Name
	}
	if save.Note != nil {
		category.Note = save.Note
	}
	category.GroupID, category.GroupName = group.ID, group.Name

	if save.TargetAmount.Set && save.TargetAmount.Value == nil {
		category.TargetType, category.TargetAmount, category.TargetDate = nil, 0, nil
		category.TargetCadence, category.TargetCadenceFreq, category.TargetNeedsWholeAmt = nil, nil, nil
		return category
	}
	if save.TargetAmount.Set {
		category.TargetAmount = ynab.Amount(*save.TargetAmount.Value)
		if category.TargetType == nil {
			targetType := "NEED"
			if creditCard {
				targetType = "MF"
			}
			category.TargetType = &targetType
		}
	}
	if save.TargetDate != nil {
		category.TargetDate = save.TargetDate
	}
	if save.TargetFrequency != "" {
		targetType, cadence, every := "NEED", targetCadences[save.TargetFrequency], 1
		category.TargetType, category.TargetCadence, category.TargetCadenceFreq, category.TargetDate = &targetType, &cadence, &every, save.TargetDate
		category.TargetDay = nil
		if category.TargetNeedsWholeAmt == nil {
			needsWhole := true
			category.TargetNeedsWholeAmt = &needsWhole
		}
	}
	if save.TargetNeedsWholeAmt != nil {
		category.TargetNeedsWholeAmt = save.TargetNeedsWholeAmt
	}
	return category
}

// changesTarget reports whether a save changes any target field.
func changesTarget(save ynab.SaveCategory) bool {
	return save.TargetAmount.Set || save.TargetDate != nil || save.TargetFrequency != "" || save.TargetNeedsWholeAmt != nil
}

// categoryPreviewNote is the diagnostic a category dry run prints when the
// target it previews changes.
const categoryPreviewNote = "dry run: target underfunded, overall_funded, overall_left, percent_complete, and months_to_assign are left out because only the API computes them from the changed target"

// notePreviewedTarget prints categoryPreviewNote when a dry run previews
// a target the save changes.
func (s *writeSession) notePreviewedTarget(cmd *cobra.Command, save ynab.SaveCategory, preview ynab.Category) {
	if s.dryRun && changesTarget(save) && preview.TargetType != nil {
		// The note is a diagnostic; losing it must not fail the command.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), categoryPreviewNote)
	}
}

// printCategory writes one category as 'categories get' does, followed
// in human output by the summary line.
func (s *writeSession) printCategory(cmd *cobra.Command, output outputFlags, category ynab.Category, group ynab.CategoryGroup, summary string) error {
	noteSummary(cmd, summary)
	apiMonth, err := dates.Month("current", s.app.deps.now())
	if err != nil {
		return err
	}
	records := categoryview.WriteRecords([]categoryview.Record{categoryview.NewRecord(category, group, apiMonth)}, s.dryRun)
	out := cmd.OutOrStdout()
	if output.jsonl {
		return render.JSONL(out, records)
	}

	fields := categoryFields(records[0].Record, s.plan.CurrencyFormat)
	if s.dryRun {
		// A preview leaves out the progress only the API computes; its
		// rows would be blank, so they are not printed.
		fields = slices.DeleteFunc(fields, func(field [2]string) bool {
			return field[1] == "" && slices.Contains(computedTargetRows, field[0])
		})
	}
	if err := render.Fields(out, fields); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "\n%s\n", summary)
	return err
}

// computedTargetRows are the target rows only the API computes, which a
// dry run cannot fill.
var computedTargetRows = []string{"target progress", "target months left", "target underfunded", "target funded", "target left"}

// writableGroup resolves a --group operand and refuses a group the API
// owns, which it does not place categories in.
func (s *writeSession) writableGroup(query string) (ynab.CategoryGroup, error) {
	group, err := selection.CategoryGroup(query, s.categories)
	if err != nil {
		return ynab.CategoryGroup{}, err
	}
	if ynab.OwnedGroup(group) {
		return ynab.CategoryGroup{}, fmt.Errorf("group %q belongs to the API; it does not place categories there", group.Name)
	}
	return group, nil
}

// checkCategoryName refuses a name another category of the group already
// has, ignoring case, since the CLI could not then tell them apart by
// name. exceptID is the category being renamed.
func checkCategoryName(name string, group ynab.CategoryGroup, exceptID string) error {
	for _, category := range group.Categories {
		if category.ID != exceptID && strings.EqualFold(category.Name, name) {
			return fmt.Errorf("group %q already has a category named %q (%s)", group.Name, category.Name, category.ID)
		}
	}
	return nil
}

// targetHelp is the target flags paragraph create and update share.
const targetHelp = `Targets:
  --target AMOUNT sets the target amount. Alone on a category without a
  target it makes a monthly "plan your spending" target, or a "monthly
  funding" target on a credit card payment category. --target-date sets
  the due date without changing the target's type or frequency; the date
  is YYYY-MM-DD or YYYY-MM. The API cannot choose a target's type, so
  --target with --target-date on a category without a target makes a
  monthly "plan your spending" target due that date; a "have a balance
  by date" target can be made only in the app.
  --target-frequency monthly, weekly, or yearly makes a repeating "plan
  your spending" target, replacing any existing one, with the --target
  amount or, on update, the current target's amount. A monthly target may
  take --target-date, a weekly one may not, and a yearly one requires it,
  except on update of a target that is already yearly with a date, which
  keeps that date.
  --needs-whole-amount sets aside the full amount each period and
  --needs-whole-amount=false refills up to it; the API applies it to "plan
  your spending" targets only. On a credit card payment category the API
  supports only --target, so --target-frequency and --needs-whole-amount
  are refused there. A dry run previews the target's type, amount, and
  date from these rules and leaves out the progress the API computes from
  the target: underfunded, overall_funded, overall_left, percent_complete,
  and months_to_assign, with a note on stderr.`
