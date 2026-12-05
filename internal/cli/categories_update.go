package cli

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newCategoriesUpdate(a *app) *cobra.Command {
	var output outputFlags
	var target targetFlags
	var name, groupText, note string
	var dryRun bool
	command := &cobra.Command{
		Use: "update CATEGORY", Short: "Change a category's name, note, group, or target",
		Long: `Change fields on one category and print it as stored, in the shape of
'categories get', with the current month's amounts. CATEGORY is an ID,
an exact name, or "Group: Name", matched case-insensitively; hidden
categories match too, internal ones are refused. At least one field flag
is required; fields not named keep their values. --name renames; a name
another category of the group already has, ignoring case, is refused.
--note sets the note and an empty value clears it. --group moves the
category to another group by ID or exact name; the groups the API owns
are refused. --no-target removes the target and excludes the other target
flags. Three requests: the plans endpoint, the categories endpoint, then
the update. The API cannot delete or hide a category.

` + targetHelp + "\n\n" + writeHelp + "\n\n" + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab categories update Groceries --target 600 --dry-run
  ynab categories update "Bills: Internet" --name Fiber --note "" --allow-writes
  ynab categories update Vacation --target 1500 --target-date 2027-06
  ynab categories update "Old Hobby" --no-target --group Archive`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			flags := cmd.Flags()
			fields := append([]string{"name", "note", "group", "no-target"}, targetFieldFlags...)
			if !slices.ContainsFunc(fields, flags.Changed) {
				return flagErrorf("give at least one field to change, such as --name or --target")
			}
			if flags.Changed("name") && name == "" {
				return flagErrorf("--name must not be empty")
			}
			if err := target.validate(cmd, false); err != nil {
				return err
			}

			s, err := a.openWrite(cmd, dryRun)
			if err != nil {
				return err
			}
			if s.categories, err = s.client.Categories(cmd.Context(), s.plan.ID); err != nil {
				return err
			}
			category, group, err := selection.Category(args[0], s.categories)
			if err != nil {
				return err
			}
			if category.Internal {
				return fmt.Errorf("category %q is internal; the API does not change it", args[0])
			}
			creditCard := group.Internal && group.Name == ynab.CreditCardPaymentsGroup
			var save ynab.SaveCategory
			if flags.Changed("group") {
				if group, err = s.writableGroup(groupText); err != nil {
					return err
				}
				save.GroupID = group.ID
			}
			if flags.Changed("name") {
				save.Name = name
			}
			newName := category.Name
			if save.Name != "" {
				newName = save.Name
			}
			if err := checkCategoryName(newName, group, category.ID); err != nil {
				return err
			}
			if flags.Changed("note") {
				save.Note = &note
			}
			if err := target.resolve(cmd, s, &save, creditCard); err != nil {
				return err
			}
			if save.TargetFrequency == "yearly" && save.TargetDate == nil {
				// A target that stays yearly keeps the date it has.
				if currentFrequency(category) != "yearly" || category.TargetDate == nil {
					return errYearlyNeedsDate
				}
				date := *category.TargetDate
				save.TargetDate = &date
			}
			if save.TargetFrequency != "" && !save.TargetAmount.Set {
				if category.TargetType == nil {
					return flagErrorf("category %q has no target to repeat; give --target with --target-frequency", args[0])
				}
				// The amount is per period, so it carries over only when
				// the period stays the same; the API requires goal_target
				// with goal_frequency, so that amount is sent.
				current := currentFrequency(category)
				if current != save.TargetFrequency {
					return flagErrorf("category %q has a target of %s %s; changing how often it repeats changes what the amount means, so give --target with --target-frequency %s",
						args[0], category.TargetAmount.Format(s.plan.CurrencyFormat), current, save.TargetFrequency)
				}
				save.SetTargetAmount(category.TargetAmount)
			}

			rest := fmt.Sprintf(" category %q", group.Name+": "+category.Name)
			after := previewCategory(category, save, group, creditCard)
			s.notePreviewedTarget(cmd, save, after)
			if !s.dryRun {
				if after, err = s.client.UpdateCategory(cmd.Context(), s.plan.ID, category.ID, save); err != nil {
					return err
				}
			}
			return s.printCategory(cmd, output, after, group, render.WriteSummary(s.dryRun, "updated", "update", rest))
		}),
	}
	output.bind(command, false)
	command.Flags().StringVar(&name, "name", "", "New name")
	command.Flags().StringVar(&note, "note", "", "Note text; an empty value clears it")
	command.Flags().StringVar(&groupText, "group", "", "New group, by ID or exact name")
	target.bind(command, true)
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the category without changing it")
	command.ValidArgsFunction = a.completeCategories()
	completeFlags(command, a.completeCategoryGroups(), "group")
	return command
}

var categoriesUpdateTool = mcpTool{
	description: `Change a category's name, note, group, or target, and return it as stored. Fields not given keep their values. target_amount alone on a category without a target makes a monthly plan-your-spending target. Credit card payment categories accept only target_amount. To change what is assigned in a month, use months_assign, months_move, or months_fund.`,
	effect:      mcpSets,
	record:      reflect.TypeFor[categoryview.WriteRecord](),
	recordDoc:   "Category",
	operands:    []mcpOperand{{name: "category", description: `Category ID, exact name, or "Group: Name", matched ignoring case; internal categories are refused`}},
	args: targetArgs(map[string]mcpArg{
		"name":      {description: "New name; a name another category of the group has, ignoring case, is refused"},
		"note":      {description: "Note text; an empty string clears it"},
		"group":     {description: "Move the category to this group, by ID or exact name"},
		"no-target": {description: "Remove the target"},
	}),
}

// targetArgs are the target arguments categories_create and
// categories_update share, with the tool's own arguments added.
func targetArgs(own map[string]mcpArg) map[string]mcpArg {
	args := map[string]mcpArg{
		"target":             {name: "target_amount", value: amountValue{positive: true}, description: "Target amount in currency units, greater than zero"},
		"target-date":        {description: "Target due date, YYYY-MM-DD or YYYY-MM; alone it keeps the target's type and frequency"},
		"target-frequency":   {description: "Make a plan-your-spending target that repeats monthly, weekly, or yearly, replacing any existing one, for target_amount or the current target's amount. Monthly may take target_date, weekly may not, and yearly requires it unless the target is already yearly with a date, which it keeps"},
		"needs-whole-amount": {value: boolValue{}, description: "For plan-your-spending targets: true sets aside the full amount each period, false refills up to it"},
	}
	maps.Copy(args, own)
	return args
}

// currentFrequency names how often a category's target repeats, as
// --target-frequency would: monthly, weekly, or yearly, or a description
// such as "every 2 months" or "with no repeat" for one it cannot name.
func currentFrequency(category ynab.Category) string {
	every := 1
	if category.TargetCadenceFreq != nil {
		every = *category.TargetCadenceFreq
	}
	if category.TargetCadence != nil && every == 1 {
		for frequency, cadence := range targetCadences {
			if cadence == *category.TargetCadence {
				return frequency
			}
		}
	}
	if category.TargetCadence == nil || *category.TargetCadence == 0 {
		return "with no repeat"
	}
	return "on another schedule"
}
