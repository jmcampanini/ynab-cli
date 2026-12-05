package cli

import (
	"fmt"
	"reflect"

	"github.com/jmcampanini/ynab-cli/internal/input"
	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/jmcampanini/ynab-cli/internal/selection"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

func newCategoryGroupsRename(a *app) *cobra.Command {
	var output outputFlags
	var dryRun bool
	command := &cobra.Command{
		Use: "rename GROUP NAME", Short: "Rename a category group",
		Long: `Rename one category group and print it as stored, in the shape of
'category-groups list'. GROUP is a group ID or its exact name, matched
case-insensitively; hidden groups match too, and the groups the API
owns, Credit Card Payments and the master group, are refused.
NAME is at most 50 characters, and a name another group already has,
ignoring case, is refused. Three requests: the plans endpoint, the
categories endpoint, then the update.

` + writeHelp + "\n\n" + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab category-groups rename Bills "Monthly Bills" --dry-run
  ynab category-groups rename 7a3e... Fun --allow-writes`,
		Args: cobra.ExactArgs(2),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			if err := input.NameLength(args[1], maxCategoryGroupNameLength); err != nil {
				return err
			}

			s, err := a.openWrite(cmd, dryRun)
			if err != nil {
				return err
			}
			groups, err := s.client.Categories(cmd.Context(), s.plan.ID)
			if err != nil {
				return err
			}
			group, err := selection.CategoryGroup(args[0], groups)
			if err != nil {
				return err
			}
			if ynab.OwnedGroup(group) {
				return fmt.Errorf("group %q belongs to the API; it is not renamed", group.Name)
			}
			if err := checkGroupName(args[1], groups, group.ID); err != nil {
				return err
			}

			rest := fmt.Sprintf(" category group %q to %q", group.Name, args[1])
			renamed := group
			renamed.Name = args[1]
			if !s.dryRun {
				if renamed, err = s.client.UpdateCategoryGroup(cmd.Context(), s.plan.ID, group.ID, args[1]); err != nil {
					return err
				}
				if renamed.Categories == nil {
					// The update answer omits the categories; the count comes from the listing.
					renamed.Categories = group.Categories
				}
			}
			return s.printCategoryGroup(cmd, output, renamed, render.WriteSummary(s.dryRun, "renamed", "rename", rest))
		}),
	}
	output.bind(command, false)
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Print the group as it would be without renaming it")
	command.ValidArgsFunction = firstOperand(a.completeCategoryGroups())
	return command
}

var categoryGroupsRenameTool = mcpTool{
	description: `Rename a category group and return it as stored. Hidden groups match; the Credit Card Payments and internal groups are refused, as is a name another group has.`,
	effect:      mcpSets,
	record:      reflect.TypeFor[categoryGroupWriteRecord](),
	recordDoc:   "Category group",
	operands: []mcpOperand{
		{name: "group", description: "Group ID or exact name, matched ignoring case"},
		{name: "name", value: textValue{maxLength: 50}, description: "The group's new name"},
	},
}
