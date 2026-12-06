package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/spf13/cobra"
)

// TestEveryLeafCommandHasAnMCPEntry keeps the registry complete: every
// runnable leaf is exposed or excluded with a reason, and the registry
// names nothing that is not a leaf.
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
			t.Errorf("%q has no MCP registry entry; expose it or exclude it with a reason", leaf)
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

// TestPiConfigHidesExactlyTheWriteTools runs 'ynab mcp --pi-config'
// without a token or a reachable API and checks the pi configuration it
// prints: the --listen address and codemode exposure; every tool whose
// readOnlyHint is false hidden, no more, unless --pi-writes; and the three
// read tools direct only with --pi-direct. Without --pi-writes, stderr
// says how to keep the write tools.
func TestPiConfigHidesExactlyTheWriteTools(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("YNAB_TOKEN", "")
	deps := dependencies{
		baseURL:    "http://127.0.0.1:1/v1",
		isTerminal: func(io.Writer) bool { return false },
		lookupEnv:  func(string) string { return "" },
		now:        time.Now,
	}
	specs, err := mcpSpecs(deps)
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, spec := range specs {
		if !spec.tool.Annotations.ReadOnlyHint {
			writes = append(writes, spec.tool.Name)
		}
	}
	slices.Sort(writes)
	note := "the write tools are hidden; ynab mcp --pi-config --pi-writes prints the same file with them available\n"
	for _, tc := range []struct {
		flags          []string
		hidden, direct []string
		stderr         string
	}{
		{nil, writes, nil, note},
		{[]string{"--pi-direct"}, writes, []string{"categories_list", "plans_status", "transactions_list"}, note},
		{[]string{"--pi-writes"}, nil, nil, ""},
		{[]string{"--pi-writes", "--pi-direct"}, nil, []string{"categories_list", "plans_status", "transactions_list"}, ""},
	} {
		t.Run(strings.Join(tc.flags, " "), func(t *testing.T) {
			root := newRoot(deps)
			var stdout, stderr bytes.Buffer
			root.SetArgs(append([]string{"mcp", "--pi-config", "--listen", "127.0.0.1:9999"}, tc.flags...))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			var config struct {
				Servers map[string]struct {
					URL          string            `json:"url"`
					Exposure     string            `json:"exposure"`
					ToolExposure map[string]string `json:"toolExposure"`
				} `json:"mcpServers"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &config); err != nil {
				t.Fatalf("--pi-config printed no JSON: %v\n%s", err, stdout.String())
			}
			server, ok := config.Servers["ynab"]
			if !ok || server.URL != "http://127.0.0.1:9999/mcp" || server.Exposure != "codemode" {
				t.Fatalf("server = %+v, want url http://127.0.0.1:9999/mcp with codemode exposure", server)
			}
			var hidden, direct []string
			for name, exposure := range server.ToolExposure {
				switch exposure {
				case "hidden":
					hidden = append(hidden, name)
				case "direct":
					direct = append(direct, name)
				default:
					t.Errorf("%s has exposure %q", name, exposure)
				}
			}
			slices.Sort(hidden)
			slices.Sort(direct)
			if !slices.Equal(hidden, tc.hidden) || !slices.Equal(direct, tc.direct) {
				t.Errorf("hidden = %v, direct = %v\nwant hidden %v, direct %v", hidden, direct, tc.hidden, tc.direct)
			}
			if stderr.String() != tc.stderr {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.stderr)
			}
		})
	}
	root := newRoot(deps)
	root.SetArgs([]string{"mcp", "--pi-writes"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	if err := root.Execute(); err == nil || err.Error() != "--pi-writes, --pi-direct, and --pi-url shape --pi-config; give --pi-config" {
		t.Errorf("--pi-writes alone = %v, want a refusal", err)
	}
}

// TestReadToolsNameNoWriteTool keeps a read-only deployment, one that
// hides the write tools, from being steered toward tools it lacks: no
// read tool's description, argument, or record field, and nothing in the
// server instructions, names a tool that writes. Write tools may name
// any tool.
func TestReadToolsNameNoWriteTool(t *testing.T) {
	specs, err := mcpSpecs(defaultDependencies())
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, spec := range specs {
		if !spec.tool.Annotations.ReadOnlyHint {
			writes = append(writes, spec.tool.Name)
		}
	}
	naming := regexp.MustCompile(`\b(` + strings.Join(writes, "|") + `)\b`)
	check := func(where, text string) {
		if found := naming.FindString(text); found != "" {
			t.Errorf("%s names the write tool %s: %q", where, found, text)
		}
	}
	check("the server instructions", mcpInstructions(ynab.Plan{ID: "p", Name: "Plan"}))
	for _, spec := range specs {
		if !spec.tool.Annotations.ReadOnlyHint {
			continue
		}
		check(spec.tool.Name, spec.tool.Description)
		for _, schema := range []any{spec.tool.InputSchema, spec.tool.OutputSchema} {
			raw, err := json.Marshal(schema)
			if err != nil {
				t.Fatal(err)
			}
			check(spec.tool.Name+" schema", string(raw))
		}
	}
}

// TestPiConfigDialsLoopbackForAnUnspecifiedHost checks the address a
// client dials for each form of --listen.
func TestPiConfigDialsLoopbackForAnUnspecifiedHost(t *testing.T) {
	for listen, want := range map[string]string{
		":8765":          "127.0.0.1:8765",
		"0.0.0.0:8765":   "127.0.0.1:8765",
		"[::]:8765":      "127.0.0.1:8765",
		"127.0.0.1:9000": "127.0.0.1:9000",
		"localhost:9000": "localhost:9000",
		"[::1]:9000":     "[::1]:9000",
	} {
		if got := clientAddress(listen); got != want {
			t.Errorf("clientAddress(%q) = %q, want %q", listen, got, want)
		}
	}
}
