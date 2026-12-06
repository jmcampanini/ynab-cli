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
	"dry-run": {description: "Return the records the write would leave, marked dry_run, and change nothing"},
	"limit":   {description: "Most records to return; 0 returns only the counts and summary", value: countValue{}},
	"all":     {description: "Return every match instead of at most limit"},
}

// mcpTextBudget is the most bytes a result's text copy carries. Agent
// harnesses commonly cut text past 20 KB, losing records without saying
// which; past this budget the text keeps the records that fit and says
// how to reach the rest, while structuredContent keeps them all.
const mcpTextBudget = 16000

// offsetArg is the argument the server adds to every collection tool, so
// an agent can page through a result that limit cut short.
const offsetArg = "offset"

// fullArg is the argument a tool with brief records takes to return each
// record whole, so nothing the command prints is out of reach.
const fullArg = "full"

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
	// bulk is a write that can change many records; its dry run pages
	// with offset, and its text names the records it leaves out.
	bulk bool
	// brief is the record fields the tool leaves out, from mcpTool.brief.
	brief []string
	// catalog is every tool the server exposes, so a message can name
	// another tool's call.
	catalog mcpCatalog
}

// mcpParam is one argument of a tool and where its value goes.
type mcpParam struct {
	name string
	// flag is the command flag the value sets; empty for operands and for
	// offset.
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
	spec.bulk = spec.writes && flags.Lookup("csv") != nil
	spec.brief = meta.brief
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

	for i, operand := range meta.operands {
		if (operand.optional || operand.many) && i < len(meta.operands)-1 {
			return spec, fmt.Errorf("%s: operand %s is optional or many but not last", name, operand.name)
		}
		value := operand.value
		switch {
		case operand.many:
			value = listValue{}
		case value == nil:
			value = textValue{}
		}
		schema := value.schema()
		if operand.many {
			schema.MinItems = new(1)
		}
		// An operand names something, so it is never empty.
		for _, text := range []*jsonschema.Schema{schema, schema.Items} {
			if text != nil && text.Type == "string" && text.MinLength == nil {
				text.MinLength = new(1)
			}
		}
		schema.Description = operand.description
		if !operand.optional {
			required = append(required, operand.name)
		}
		add(mcpParam{name: operand.name, operand: true, value: value}, schema)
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
			// A flag's usage that lists its choices repeats the enum.
			if before, _, listed := strings.Cut(flag.Usage, ": "); listed && len(schema.Enum) > 0 {
				schema.Description = before
			}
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
				Type: "integer", Minimum: new(0.0), Maximum: new(float64(maxCount)),
				Description: "Skip this many matches; set it to nextOffset for the next page",
			})
		}
	})
	if len(meta.brief) > 0 {
		add(mcpParam{name: fullArg, value: switchValue{}}, &jsonschema.Schema{
			Type:        "boolean",
			Description: "Return each record whole, as the command prints it; without full, records leave out " + strings.Join(meta.brief, ", "),
		})
	}
	if spec.bulk {
		add(mcpParam{name: offsetArg, value: countValue{}}, &jsonschema.Schema{
			Type: "integer", Minimum: new(0.0), Maximum: new(float64(maxCount)),
			Description: "With dry_run, skip this many preview records, to read the rest of a cut preview",
		})
	}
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
		properties[member].Description += " Not with " + strings.Join(others, " or ") + "."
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
	output, err := resultSchema(meta, spec)
	if err != nil {
		return spec, fmt.Errorf("%s output schema: %w", name, err)
	}
	docs, err := mcpRecordDocs(meta.recordDoc)
	if err != nil {
		return spec, fmt.Errorf("%s: %w", name, err)
	}
	if err := describeRecord(output.Properties["records"].Items, docs, spec.argumentWords, ""); err != nil {
		return spec, fmt.Errorf("%s: %w", name, err)
	}
	for _, path := range meta.brief {
		if !briefProperty(output.Properties["records"].Items, strings.Split(path, ".")) {
			return spec, fmt.Errorf("%s: brief names %s, which the record does not have", name, path)
		}
	}
	spec.tool = &mcp.Tool{
		Name:         name,
		Title:        cmd.Short,
		Description:  strings.TrimSpace(meta.description),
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

// resultSchema is the structured result every tool returns: the records,
// the summary line with the details behind it, the notices, and how to
// reach records left out.
func resultSchema(meta mcpTool, spec mcpSpec) (*jsonschema.Schema, error) {
	amounts := &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[ynab.Amount](): {Type: "number", Description: "Currency units, outflows negative"},
	}}
	records, err := jsonschema.ForType(meta.record, amounts)
	if err != nil {
		return nil, err
	}
	properties := map[string]*jsonschema.Schema{
		"summary": {Type: "string", Description: "The command's closing line: counts and totals over every match, or what a write did or would do"},
		"notices": {Type: "array", Items: &jsonschema.Schema{Type: "string"}, Description: "Warnings, diagnostics, and how to reach what the text left out"},
		"records": {Type: "array", Items: records},
	}
	order := []string{"summary"}
	required := []string{"records"}
	if meta.details != nil {
		details, err := jsonschema.ForType(meta.details, amounts)
		if err != nil {
			return nil, err
		}
		details.Description = "The facts behind the summary as numbers"
		properties["details"] = details
		order = append(order, "details")
		required = append(required, "details")
	}
	if spec.collection {
		properties["matched"] = &jsonschema.Schema{Type: "integer", Description: "How many records matched, before limit and offset"}
		properties["returned"] = &jsonschema.Schema{Type: "integer", Description: "How many records this result holds"}
		properties["hasMore"] = &jsonschema.Schema{Type: "boolean", Description: "True when matches remain past this page"}
		properties["nextOffset"] = &jsonschema.Schema{Type: "integer", Description: "The offset of the next page; present when hasMore is true"}
		order = append(order, "matched", "returned", "hasMore", "nextOffset")
		required = append(required, "matched", "returned", "hasMore")
	}
	if spec.bulk {
		properties["omittedIds"] = &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "string"}, Description: fmt.Sprintf("Only in a text copy cut to stay under %d bytes: the first ids it leaves out", mcpTextBudget)}
		order = append(order, "omittedIds")
	}
	order = append(order, "notices", "records")
	return &jsonschema.Schema{Type: "object", Properties: properties, PropertyOrder: order, Required: required}, nil
}
