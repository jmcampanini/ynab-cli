package cli

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/jmcampanini/ynab-cli/internal/render"
	"github.com/spf13/cobra"
)

func newCategoryGroupsList(a *app) *cobra.Command {
	var output outputFlags
	var includeHidden bool
	command := &cobra.Command{
		Use: "list", Short: "List the plan's category groups with their category counts",
		Long: `List the configured plan's category groups in the plan's order with each
group's ID and the number of categories 'categories list' would show in
it. Hidden groups are left out and hidden categories are not counted
unless --hidden is given, which shows hidden groups faint with a
"(hidden)" suffix and counts every category. Internal groups are shown.
Two requests: the plans endpoint, then the categories endpoint.

` + planHelp + "\n\n" + configHelp + "\n\n" + outputHelp,
		Example: `  ynab category-groups list
  ynab category-groups list --hidden --jsonl`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			loaded, client, err := a.connect(cmd)
			if err != nil {
				return err
			}
			plan, err := a.plan(cmd.Context(), client, loaded.Config)
			if err != nil {
				return err
			}
			groups, err := client.Categories(cmd.Context(), plan.ID)
			if err != nil {
				return err
			}

			var records []categoryGroupRecord
			hiddenOut := 0
			for _, group := range groups {
				if group.Hidden && !includeHidden {
					hiddenOut++
					continue
				}
				records = append(records, newCategoryGroupRecord(group, includeHidden))
			}

			records = limitRecords(&output, records)
			summary := render.CountNoun(len(records), "group", "groups")
			if hiddenOut > 0 {
				summary += fmt.Sprintf(", %d hidden not shown", hiddenOut)
			}
			noteSummary(cmd, summary)
			out := cmd.OutOrStdout()
			if output.machine() {
				return writeRecords(out, output, records)
			}
			columns := []render.Column{{Name: "NAME"}, {Name: "CATEGORIES", Right: true}, {Name: "ID"}}
			rows := make([][]render.Cell, len(records))
			colors := a.palette(cmd)
			for i, record := range records {
				row := []render.Cell{render.Plain(render.HiddenSuffix(record.Name, record.Hidden)), render.Plain(strconv.Itoa(record.CategoryCount)), render.Plain(record.ID)}
				rows[i] = render.PaintRow(row, record.Hidden, colors)
			}
			if err := render.Table(out, columns, rows); err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, summary)
			return err
		}),
	}
	output.bindRead(command, true)
	command.Flags().BoolVar(&includeHidden, "hidden", false, "Include hidden groups and count hidden categories")
	return command
}

var categoryGroupsListTool = mcpTool{
	description: `List the plan's category groups with how many categories each holds: the groups categories_update can move a category into, and the "Group" part of a "Group: Name" category name. Hidden groups are left out unless hidden is set.`,
	effect:      mcpReads,
	record:      reflect.TypeFor[categoryGroupRecord](),
	recordDoc:   "Category group",
}
