package cli

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jmcampanini/ynab-cli/internal/config"
	"github.com/jmcampanini/ynab-cli/internal/ynab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// serverOwnedFlags are the flags no tool exposes, because the server
// decides them for every call: the configuration and plan fixed at
// start, writes always on, and records returned in the result.
var serverOwnedFlags = []string{
	"allow-writes", "color", "config", "csv", "help", "json", "jsonl",
	"no-header", "output-file", "overwrite", "plan",
}

// sharedArgs are the overrides every tool gets for flags many commands
// share; a tool's own mcpTool.args take precedence.
var sharedArgs = map[string]mcpArg{
	"dry-run": {description: "Preview: resolve names, validate, and return the records as the write would leave them, each marked dry_run, without changing anything"},
	"limit":   {description: "Maximum records to return", value: countValue{}},
	"all":     {description: "Return every matching record instead of at most limit; large results may be cut by the client"},
}

// offsetArg is the argument the server adds to every collection tool, so
// an agent can page through a result that limit cut short.
const offsetArg = "offset"

// Cobra keeps flag rules in flag annotations under these keys.
const (
	cobraRequired          = cobra.BashCompOneRequiredFlag
	cobraMutuallyExclusive = "cobra_annotation_mutually_exclusive"
)

// mcpSpec is an exposed command compiled into an MCP tool: the definition
// clients list, and what a call needs to become the command line.
type mcpSpec struct {
	tool *mcp.Tool
	// path is the command's words after the root, such as
	// ["transactions", "list"].
	path   []string
	params []mcpParam
	input  *jsonschema.Resolved
	// exclusive holds argument names that cannot be combined, from the
	// command's mutually exclusive flags.
	exclusive [][]string
	// format is the machine format flag the server selects.
	format     string
	writes     bool
	collection bool
}

// mcpParam is one argument of a tool and where its value goes.
type mcpParam struct {
	name string
	// flag is the command flag the value sets; empty for the operand and
	// for offset.
	flag    string
	operand bool
	value   mcpValue
}

// mcpToolName is the tool's name for a command path after the root, such
// as transactions_list for "transactions list".
func mcpToolName(path string) string {
	return strings.NewReplacer(" ", "_", "-", "_").Replace(path)
}

func commandWords(cmd *cobra.Command) []string {
	return strings.Fields(cmd.CommandPath())[1:]
}

// newMCPSpec derives the tool for cmd from its flags and the metadata
// beside it. It fails when the metadata disagrees with the flags.
func newMCPSpec(cmd *cobra.Command, meta mcpTool) (mcpSpec, error) {
	spec := mcpSpec{path: commandWords(cmd)}
	name := mcpToolName(strings.Join(spec.path, " "))
	flags := cmd.Flags()
	switch {
	case flags.Lookup("json") != nil:
		spec.format = "--json"
	case flags.Lookup("jsonl") != nil:
		spec.format = "--jsonl"
	default:
		return spec, fmt.Errorf("%s: the command has no --json or --jsonl to return records", name)
	}
	spec.writes = flags.Lookup("dry-run") != nil
	if spec.writes != (meta.effect != mcpReads) {
		return spec, fmt.Errorf("%s: the effect says writes=%t, but the command has --dry-run=%t", name, meta.effect != mcpReads, spec.writes)
	}
	spec.collection = flags.Lookup("limit") != nil
	if meta.description == "" || meta.record == nil {
		return spec, fmt.Errorf("%s: the metadata needs a description and a record type", name)
	}
	for flag := range meta.args {
		if flags.Lookup(flag) == nil || slices.Contains(serverOwnedFlags, flag) {
			return spec, fmt.Errorf("%s: the metadata overrides --%s, which the command does not expose", name, flag)
		}
	}

	properties := map[string]*jsonschema.Schema{}
	var order, required []string
	argNames := map[string]string{}
	add := func(param mcpParam, schema *jsonschema.Schema) {
		spec.params = append(spec.params, param)
		properties[param.name] = schema
		order = append(order, param.name)
	}

	if meta.operand != nil {
		schema := &jsonschema.Schema{Type: "string", Description: meta.operand.description}
		value := mcpValue(textValue{})
		if meta.operand.many {
			value = listValue{}
			schema = &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "string"}, MinItems: new(1), Description: meta.operand.description}
		} else {
			required = append(required, meta.operand.name)
		}
		add(mcpParam{name: meta.operand.name, operand: true, value: value}, schema)
	}

	var problems []error
	flags.SortFlags = false
	flags.VisitAll(func(flag *pflag.Flag) {
		if slices.Contains(serverOwnedFlags, flag.Name) {
			return
		}
		arg := sharedArgs[flag.Name]
		if own, ok := meta.args[flag.Name]; ok {
			arg = mergeArg(arg, own)
		}
		param := mcpParam{name: arg.name, flag: flag.Name, value: arg.value}
		if param.name == "" {
			param.name = strings.ReplaceAll(flag.Name, "-", "_")
		}
		if param.value == nil {
			var err error
			if param.value, err = flagValue(flag); err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", name, err))
				return
			}
		}
		argNames[flag.Name] = param.name
		schema := param.value.schema()
		schema.Description = arg.description
		if schema.Description == "" {
			schema.Description = flag.Usage
		}
		if len(flag.Annotations[commandDefaultAnnotation]) > 0 && flag.Name != "limit" {
			schema.Default = []byte(fmt.Sprintf("%q", flag.DefValue))
		}
		if len(flag.Annotations[cobraRequired]) > 0 {
			required = append(required, param.name)
		}
		add(param, schema)
		if flag.Name == "limit" {
			schema.Default = []byte(fmt.Sprint(config.DefaultMCPRecordLimit))
			add(mcpParam{name: offsetArg, value: countValue{}}, &jsonschema.Schema{
				Type: "integer", Minimum: new(0.0), Default: []byte("0"),
				Description: "Skip this many matching records before returning up to limit; use it to page when hasMore is true",
			})
		}
	})
	if err := errors.Join(problems...); err != nil {
		return spec, err
	}

	for _, schema := range properties {
		schema.Description = strings.TrimSuffix(schema.Description, ".") + "."
	}
	spec.exclusive = exclusiveGroups(flags, argNames)
	excludes := map[string][]string{}
	for _, group := range spec.exclusive {
		for _, member := range group {
			for _, other := range group {
				if other != member && !slices.Contains(excludes[member], other) {
					excludes[member] = append(excludes[member], other)
				}
			}
		}
	}
	for member, others := range excludes {
		properties[member].Description += " Cannot be combined with " + strings.Join(others, " or ") + "."
	}

	input := &jsonschema.Schema{
		Type:                 "object",
		Properties:           properties,
		PropertyOrder:        order,
		Required:             required,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
	var err error
	if spec.input, err = input.Resolve(nil); err != nil {
		return spec, fmt.Errorf("%s input schema: %w", name, err)
	}
	output, err := resultSchema(meta.record, spec.collection)
	if err != nil {
		return spec, fmt.Errorf("%s output schema: %w", name, err)
	}
	docs, err := recordDocs(outputFormatsTopic().Long, meta.recordDoc)
	if err != nil {
		return spec, fmt.Errorf("%s: %w", name, err)
	}
	if err := describeRecord(output.Properties["records"].Items, docs, spec.argumentWords, ""); err != nil {
		return spec, fmt.Errorf("%s: %w", name, err)
	}
	spec.tool = &mcp.Tool{
		Name:         name,
		Title:        cmd.Short,
		Description:  toolDescription(meta, spec),
		InputSchema:  input,
		OutputSchema: output,
		Annotations:  meta.effect.annotations(cmd.Short),
	}
	return spec, nil
}

func mergeArg(shared, own mcpArg) mcpArg {
	if own.name != "" {
		shared.name = own.name
	}
	if own.description != "" {
		shared.description = own.description
	}
	if own.value != nil {
		shared.value = own.value
	}
	return shared
}

// flagValue is the value kind a flag's type implies.
func flagValue(flag *pflag.Flag) (mcpValue, error) {
	if choice, ok := flag.Value.(enumValue); ok {
		return choiceValue{allowed: choice.allowed}, nil
	}
	switch flag.Value.Type() {
	case "string":
		return textValue{}, nil
	case "bool":
		return switchValue{}, nil
	case "int":
		return countValue{}, nil
	case "stringArray":
		return listValue{}, nil
	}
	return nil, fmt.Errorf("--%s has type %s, which needs an mcpArg value", flag.Name, flag.Value.Type())
}

// exclusiveGroups returns the command's mutually exclusive flags as
// argument names, leaving out groups of server-owned flags.
func exclusiveGroups(flags *pflag.FlagSet, argNames map[string]string) [][]string {
	var groups [][]string
	seen := map[string]bool{}
	flags.VisitAll(func(flag *pflag.Flag) {
		for _, group := range flag.Annotations[cobraMutuallyExclusive] {
			if seen[group] {
				continue
			}
			seen[group] = true
			var names []string
			for _, member := range strings.Fields(group) {
				if name, ok := argNames[member]; ok {
					names = append(names, name)
				}
			}
			if len(names) > 1 {
				groups = append(groups, names)
			}
		}
	})
	return groups
}

// toolDescription is the metadata's description followed by the contract
// every tool of its kind shares.
func toolDescription(meta mcpTool, spec mcpSpec) string {
	parts := []string{strings.TrimSpace(meta.description)}
	if spec.collection {
		parts = append(parts, fmt.Sprintf("Returns at most limit records (default %d). hasMore is true when more matched: page with offset, raise limit, set all, or narrow the filters.", config.DefaultMCPRecordLimit))
	}
	if spec.writes {
		parts = append(parts, "Writes apply immediately and cannot be undone; set dry_run to preview the result first.")
	}
	parts = append(parts, "The result has records, plus summary and notices when the command reports them; read every notice.")
	return strings.Join(parts, "\n\n")
}

// resultSchema is the structured result every tool returns: the records,
// the summary line, the notices, and for collections whether more matched.
func resultSchema(record reflect.Type, collection bool) (*jsonschema.Schema, error) {
	records, err := jsonschema.ForType(record, &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[ynab.Amount](): {Type: "number", Description: "Currency units, outflows negative"},
	}})
	if err != nil {
		return nil, err
	}
	properties := map[string]*jsonschema.Schema{
		"summary": {Type: "string", Description: "The command's closing line: counts and totals over every match, or what a write did or would do"},
		"notices": {Type: "array", Items: &jsonschema.Schema{Type: "string"}, Description: "Warnings and progress the command reported, such as [future-refill-funding]"},
		"records": {Type: "array", Items: records},
	}
	order := []string{"summary", "notices", "records"}
	required := []string{"records"}
	if collection {
		properties["hasMore"] = &jsonschema.Schema{Type: "boolean", Description: "True when more records matched than were returned"}
		order = []string{"summary", "hasMore", "notices", "records"}
		required = append(required, "hasMore")
	}
	return &jsonschema.Schema{Type: "object", Properties: properties, PropertyOrder: order, Required: required}, nil
}
