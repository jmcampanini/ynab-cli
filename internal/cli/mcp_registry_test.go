package cli

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/spf13/cobra"
)

// TestEveryLeafCommandHasAnMCPEntry keeps the registry complete: every
// runnable leaf is exposed, excluded with a reason, or pending, and the
// registry names nothing that is not a leaf.
func TestEveryLeafCommandHasAnMCPEntry(t *testing.T) {
	var leaves []string
	var walk func(*cobra.Command)
	walk = func(command *cobra.Command) {
		for _, child := range command.Commands() {
			if child.HasSubCommands() {
				walk(child)
				continue
			}
			leaves = append(leaves, strings.Join(commandWords(child), " "))
		}
	}
	walk(newRoot(defaultDependencies()))

	for _, leaf := range leaves {
		entry, ok := mcpRegistry[leaf]
		if !ok {
			t.Errorf("%q has no MCP registry entry; expose, exclude, or mark it pending", leaf)
		}
		if excluded, ok := entry.(mcpExcluded); ok && excluded.reason == "" {
			t.Errorf("%q is excluded without a reason", leaf)
		}
	}
	for path := range mcpRegistry {
		if !slices.Contains(leaves, path) {
			t.Errorf("the MCP registry names %q, which is not a leaf command", path)
		}
	}
}

var (
	toolNameShape = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	flagSyntax    = regexp.MustCompile(`--[a-z]`)
)

// TestExposedToolsAgreeWithTheirCommands compiles every exposed tool from
// its command, which fails when the metadata names a flag the command
// lacks or claims an effect its flags contradict, and checks what an
// agent sees: a name pi keeps whole, descriptions in argument words, a
// positional operands that fit the command's grammar, dry_run on exactly
// the write tools, and readOnlyHint false on exactly the commands that
// can write.
func TestExposedToolsAgreeWithTheirCommands(t *testing.T) {
	root := newRoot(defaultDependencies())
	for _, path := range slices.Sorted(maps.Keys(mcpRegistry)) {
		exposed, ok := mcpRegistry[path].(mcpExposed)
		if !ok {
			continue
		}
		t.Run(path, func(t *testing.T) {
			cmd, _, err := root.Find(strings.Fields(path))
			if err != nil {
				t.Fatal(err)
			}
			spec, err := newMCPSpec(cmd, exposed.tool)
			if err != nil {
				t.Fatal(err)
			}
			tool := spec.tool
			if !toolNameShape.MatchString(tool.Name) || len(tool.Name) > 53 {
				t.Errorf("tool name %q must be lowercase letters, digits, and underscores, at most 53 characters", tool.Name)
			}

			canWrite := cmd.Flags().Lookup("dry-run") != nil
			if tool.Annotations.ReadOnlyHint == canWrite {
				t.Errorf("readOnlyHint = %t, but the command can write = %t", tool.Annotations.ReadOnlyHint, canWrite)
			}
			if !tool.Annotations.ReadOnlyHint && tool.Annotations.DestructiveHint == nil {
				t.Errorf("a write tool must state destructiveHint")
			}
			if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
				t.Errorf("openWorldHint must be false: every tool acts on the one configured plan")
			}

			input := tool.InputSchema.(*jsonschema.Schema)
			if _, ok := input.Properties["dry_run"]; ok != canWrite {
				t.Errorf("dry_run argument present = %t, command can write = %t", ok, canWrite)
			}
			for _, owned := range []string{"plan", "allow_writes", "config", "json", "jsonl", "csv", "output_file"} {
				if _, ok := input.Properties[owned]; ok {
					t.Errorf("the tool exposes %s, which the server owns", owned)
				}
			}
			if flagSyntax.MatchString(tool.Description) {
				t.Errorf("the description names a flag; use argument names:\n%s", tool.Description)
			}
			for name, property := range input.Properties {
				if flagSyntax.MatchString(property.Description) {
					t.Errorf("%s's description names a flag: %q", name, property.Description)
				}
				if property.Description == "" {
					t.Errorf("%s has no description", name)
				}
			}

			operands := exposed.tool.operands
			accepts := func(n int) bool {
				args := slices.Repeat([]string{"x"}, n)
				return cmd.Args == nil || cmd.Args(cmd, args) == nil
			}
			least, many := 0, false
			for _, operand := range operands {
				if !operand.optional {
					least++
				}
				many = many || operand.many
			}
			switch {
			case !accepts(least):
				t.Errorf("the command refuses %d operands, the least the metadata allows", least)
			case least > 0 && accepts(least-1):
				t.Errorf("the command accepts %d operands, fewer than the metadata requires", least-1)
			case !accepts(len(operands)):
				t.Errorf("the command refuses %d operands, the most the metadata allows", len(operands))
			case many && !accepts(len(operands)+1):
				t.Errorf("the metadata takes several %s, but the command refuses them", operands[len(operands)-1].name)
			case !many && accepts(len(operands)+1):
				t.Errorf("the command accepts %d operands, more than the metadata names", len(operands)+1)
			}
		})
	}
}
