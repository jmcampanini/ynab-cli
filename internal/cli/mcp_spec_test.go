package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// compiledTool compiles the exposed tool for a command path.
func compiledTool(t *testing.T, path string) mcpSpec {
	t.Helper()
	specs, err := mcpSpecs(defaultDependencies())
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		if strings.Join(spec.path, " ") == path {
			return spec
		}
	}
	t.Fatalf("%q is not an exposed tool", path)
	return mcpSpec{}
}

// inputJSON is the tool's input schema as a client receives it.
func inputJSON(t *testing.T, spec mcpSpec) map[string]any {
	t.Helper()
	raw, err := json.Marshal(spec.tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

// TestInputSchemasCarryTheCommandsRules checks the input schemas against
// the commands' grammar: operands become named properties, required
// flags become required properties, fixed-set flags become enums,
// amounts become numbers, command defaults become defaults, mutually
// exclusive flags say so, and nothing outside the schema is accepted.
func TestInputSchemasCarryTheCommandsRules(t *testing.T) {
	type property struct {
		types       string
		enum        []any
		defaultTo   any
		description string
	}
	tests := []struct {
		path       string
		required   []string
		properties map[string]property
		absent     []string
	}{
		{
			path:     "transactions create",
			required: []string{"account", "date", "amount"},
			properties: map[string]property{
				"amount":      {types: "number"},
				"cleared":     {types: "string", enum: []any{"uncleared", "cleared", "reconciled"}},
				"flag":        {types: "string", enum: []any{"red", "orange", "yellow", "green", "blue", "purple", "none"}},
				"approved":    {types: "boolean"},
				"payee":       {types: "string", description: "Not with transfer_to."},
				"transfer_to": {types: "string", description: "Not with payee."},
				"splits":      {types: "array"},
				"dry_run":     {types: "boolean"},
			},
			absent: []string{"split", "limit", "offset", "jsonl"},
		},
		{
			path: "transactions list",
			properties: map[string]property{
				"limit":      {types: "integer", defaultTo: 40.0, description: "Not with all."},
				"offset":     {types: "integer"},
				"all":        {types: "boolean", description: "Not with limit."},
				"min_amount": {types: "number"},
				"max_amount": {types: "number"},
				"month":      {types: "string"},
			},
			absent: []string{"min", "max", "dry_run", "json"},
		},
		{
			path:     "categories get",
			required: []string{"category"},
			properties: map[string]property{
				"category": {types: "string"},
				"month":    {types: "string", defaultTo: "current"},
			},
		},
		{
			path: "transactions approve",
			properties: map[string]property{
				"ids":            {types: "array"},
				"all_unapproved": {types: "boolean"},
			},
		},
		{
			path: "reports spending",
			properties: map[string]property{
				"by":    {types: "string", enum: []any{"category", "payee"}, defaultTo: "category"},
				"month": {types: "string", defaultTo: "current", description: "Not with since or until."},
			},
		},
		{
			path:     "categories update",
			required: []string{"category"},
			properties: map[string]property{
				"target_amount":      {types: "number", description: "Not with no_target."},
				"target_frequency":   {types: "string", enum: []any{"monthly", "weekly", "yearly"}},
				"needs_whole_amount": {types: "boolean"},
			},
			absent: []string{"target"},
		},
	}
	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			schema := inputJSON(t, compiledTool(t, test.path))
			if schema["type"] != "object" || schema["additionalProperties"] != false {
				t.Errorf("schema type %v, additionalProperties %v; want an object that allows nothing else", schema["type"], schema["additionalProperties"])
			}
			var required []string
			listed, _ := schema["required"].([]any)
			for _, name := range listed {
				required = append(required, name.(string))
			}
			slices.Sort(required)
			want := slices.Sorted(slices.Values(test.required))
			if !slices.Equal(required, want) {
				t.Errorf("required = %v, want %v", required, want)
			}
			properties := schema["properties"].(map[string]any)
			for name, want := range test.properties {
				got, ok := properties[name].(map[string]any)
				if !ok {
					t.Errorf("no %s property", name)
					continue
				}
				if got["type"] != want.types {
					t.Errorf("%s type = %v, want %s", name, got["type"], want.types)
				}
				if want.enum != nil && !slices.Equal(got["enum"].([]any), want.enum) {
					t.Errorf("%s enum = %v, want %v", name, got["enum"], want.enum)
				}
				if got["default"] != want.defaultTo {
					t.Errorf("%s default = %v, want %v", name, got["default"], want.defaultTo)
				}
				if !strings.Contains(got["description"].(string), want.description) {
					t.Errorf("%s description %q lacks %q", name, got["description"], want.description)
				}
			}
			for _, name := range test.absent {
				if _, ok := properties[name]; ok {
					t.Errorf("%s should not be a property", name)
				}
			}
		})
	}
}

// TestInputSchemasRefuseMalformedArguments checks that the schema a
// call is validated against rejects what the command could not take, in
// words that name the argument.
func TestInputSchemasRefuseMalformedArguments(t *testing.T) {
	tests := []struct{ path, args, want string }{
		{"transactions create", `{"account":"Checking","date":"today","amount":"-12.34"}`, `amount: type: -12.34 has type "string", want "number"`},
		{"transactions list", `{"limit":-1}`, "limit: minimum: -1 is less than 0"},
		{"categories get", `{}`, `required: missing properties: ["category"]`},
		{"reports spending", `{"by":"merchant"}`, "by: enum: merchant does not equal any of: [category payee]"},
		{"transactions approve", `{"ids":[]}`, "ids: minItems"},
		{"plans status", `{"plan":"Household"}`, `unexpected additional properties ["plan"]`},
		{"transactions create", `{"account":"A","date":"today","amount":-1,"import_id":"0123456789012345678901234567890123456"}`, "import_id: maxLength"},
		{"transactions create", `{"account":"A","date":"today","amount":-1,"splits":[{"category":"C","amount":-1}]}`, "splits: minItems"},
		{"categories update", `{"category":"C","target_amount":0}`, "target_amount: exclusiveMinimum"},
		{"transactions list", `{"offset":1000001}`, "offset: maximum: 1000001 is greater than 1000000"},
		{"transactions list", `{"limit":2.5}`, `limit: type: 2.5 has type "number", want "integer"`},
		{"transactions get", `{"id":""}`, "id: minLength"},
		{"transactions create", `{"account":"A","date":"today","amount":-2,"splits":[{"category":"C=-1:","amount":-1},{"category":"D","amount":-1}]}`, "splits: "},
	}
	for _, test := range tests {
		_, err := compiledTool(t, test.path).commandLine(json.RawMessage(test.args), nil)
		if err == nil || !strings.HasPrefix(err.Error(), test.want) {
			t.Errorf("%s %s: error %v, want one starting %q", test.path, test.args, err, test.want)
		}
	}
	// A switch given false is left out, so it never conflicts, and a whole
	// number written as 5.0 is a whole number.
	for path, args := range map[string]string{
		"transactions approve": `{"all_unapproved":false,"ids":["t1"]}`,
		"months fund":          `{"all_underfunded":false,"categories":["c"]}`,
		"transactions list":    `{"limit":5.0}`,
	} {
		if _, err := compiledTool(t, path).commandLine(json.RawMessage(args), nil); err != nil {
			t.Errorf("%s %s: %v", path, args, err)
		}
	}
}

// TestOutputSchemasDescribeTheRecords checks the declared result shape
// against what the commands print: amounts are numbers, absent optional
// fields are optional, and collections say whether more matched.
func TestOutputSchemasDescribeTheRecords(t *testing.T) {
	list := compiledTool(t, "transactions list").tool.OutputSchema.(*jsonschema.Schema)
	if !slices.Contains(list.Required, "hasMore") || !slices.Contains(list.Required, "records") {
		t.Errorf("transactions_list result requires %v, want hasMore and records", list.Required)
	}
	record := list.Properties["records"].Items
	if record.Properties["amount"].Type != "number" {
		t.Errorf("amount is %q, want number", record.Properties["amount"].Type)
	}
	if slices.Contains(record.Required, "memo") || !slices.Contains(record.Required, "date") {
		t.Errorf("record requires %v; memo is optional and date is not", record.Required)
	}
	status := compiledTool(t, "plans status").tool.OutputSchema.(*jsonschema.Schema)
	if _, ok := status.Properties["hasMore"]; ok {
		t.Errorf("plans_status is not a collection, but its result has hasMore")
	}
}

// TestBriefFieldsAreOptionalAndSaySo checks a listing tool's schemas for
// brief records: full is an argument that names the fields brief leaves
// out, and each of those fields stays in the output schema, not required,
// with a description saying only full returns it.
func TestBriefFieldsAreOptionalAndSaySo(t *testing.T) {
	spec := compiledTool(t, "transactions list")
	full := inputJSON(t, spec)["properties"].(map[string]any)["full"].(map[string]any)
	if full["type"] != "boolean" || !strings.HasSuffix(full["description"].(string), "subtransactions.transfer_account_id, subtransactions.transfer_transaction_id.") {
		t.Errorf("full = %v, want a boolean naming the brief fields", full)
	}
	record := spec.tool.OutputSchema.(*jsonschema.Schema).Properties["records"].Items
	line := record.Properties["subtransactions"].Items
	for _, field := range []struct {
		schema *jsonschema.Schema
		name   string
	}{{record, "payee_id"}, {record, "import_payee_name_original"}, {line, "category_id"}} {
		property, ok := field.schema.Properties[field.name]
		if !ok {
			t.Errorf("%s is missing from the output schema", field.name)
			continue
		}
		if slices.Contains(field.schema.Required, field.name) || !strings.HasSuffix(property.Description, ". Returned only with full.") {
			t.Errorf("%s is required %t and described %q; want optional and saying only full returns it",
				field.name, slices.Contains(field.schema.Required, field.name), property.Description)
		}
	}
	if _, ok := inputJSON(t, compiledTool(t, "transactions get"))["properties"].(map[string]any)["full"]; ok {
		t.Errorf("transactions_get returns whole records, so it takes no full")
	}
}
