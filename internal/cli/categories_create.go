package cli

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/categoryview"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newCategoriesCreate(a *app) *cobra.Command {
	var output outputFlags
	var target targetFlags
	var groupText, note string
	var dryRun bool
	command := &cobra.Command{
		Use: "create NAME --group GROUP [--note TEXT] [target flags]", Short: "Create a category in a group",
		Long: `Create a category named NAME in GROUP and print it as stored, in the
shape of 'categories get', with the current month's amounts. GROUP is a
category group ID or its exact name, matched case-insensitively; the
groups the API owns, Credit Card Payments and the master group, are
refused. A name another category of the group already has, ignoring
case, is refused, since the CLI could not then tell them apart. --note
sets the note. The target flags need --target. Three requests: the
plans endpoint, the categories endpoint, then the create. The API cannot
delete a category afterwards; it can hide one only in the app.

` + targetHelp + "\n\n" + writeHelp + "\n\n" + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab categories create Water --group Bills --dry-run
  ynab categories create Vacation --group Savings --target 1200 \
    --target-date 2027-06 --allow-writes
  ynab categories create Groceries --group Everyday --target 600 \
    --target-frequency monthly --needs-whole-amount=false`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return errors.New("NAME must not be empty")
			}
			if err := target.validate(cmd, true); err != nil {
				return err
			}

			s, err := a.openWrite(cmd, dryRun)
			if err != nil {
				return err
			}
			if s.categories, err = s.client.Categories(cmd.Context(), s.plan.ID); err != nil {
				return err
			}
			group, err := s.writableGroup(groupText)
			if err != nil {
				return err
			}
			if err := checkCategoryName(args[0], group, ""); err != nil {
				return err
			}
			save := ynab.SaveCategory{GroupID: group.ID, Name: args[0]}
			if cmd.Flags().Changed("note") {
				save.Note = &note
			}
			if err := target.resolve(cmd, s, &save, false); err != nil {
				return err
			}

			rest := fmt.Sprintf(" category %q", group.Name+": "+args[0])
			category := previewCategory(ynab.Category{}, save, group, false)
			s.notePreviewedTarget(cmd, save, category)
			if !s.dryRun {
				if category, err = s.client.CreateCategory(cmd.Context(), s.plan.ID, save); err != nil {
					return err
				}
			}
			return s.printCategory(cmd, output, category, group, render.WriteSummary(s.dryRun, "created", "create", rest))
		}),
	}
	output.bind(command, false)
	command.Flags().StringVar(&groupText, "group", "", "Category group ID or exact name")
	command.Flags().StringVar(&note, "note", "", "Note text")
	target.bind(command, false)
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the category without creating it")
	_ = command.MarkFlagRequired("group")
	completeFlags(command, a.completeCategoryGroups(), "group")
	return command
}

var categoriesCreateTool = mcpTool{
	description: `Create a category in a group and return it as stored with this month's amounts, optionally with a note and a target. Every target argument needs target_amount. The API cannot make a balance-by-date target: target_amount with target_date makes a monthly plan-your-spending target due that date. The API cannot delete a category afterwards. A name the group already has, ignoring case, is refused, as are the Credit Card Payments and internal groups.`,
	effect:      mcpCreates,
	record:      reflect.TypeFor[categoryview.WriteRecord](),
	recordDoc:   "Category",
	operands:    []mcpOperand{{name: "name", description: "The new category's name"}},
	args:        targetArgs(map[string]mcpArg{"group": {description: "Category group ID or exact name, matched ignoring case"}}),
}
