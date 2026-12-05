package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpTool is what an agent needs to call a command as an MCP tool beyond
// what the command's flags already say. It lives beside the command it
// describes; mcpRegistry exposes it, and mcpSpec derives the tool from
// both.
type mcpTool struct {
	// description says what the tool does, when to use it, and what it
	// returns, naming arguments rather than flags.
	description string
	effect      mcpEffect
	// record is the Go type of one record the command prints in its
	// machine formats.
	record reflect.Type
	// recordDoc is the section of the output-formats topic that documents
	// the record's fields, such as "Transaction".
	recordDoc string
	// details is the Go type of the facts the command notes behind its
	// summary line through noteDetails; nil when it notes none.
	details reflect.Type
	// operand names the command's positional arguments; nil when the
	// command takes none.
	operand *mcpOperand
	// args overrides the argument derived from a flag, keyed by flag name.
	args map[string]mcpArg
}

// mcpEffect is what a tool does to the plan, which fixes its MCP
// annotations. Every tool's domain is the one configured plan, so none is
// open-world.
type mcpEffect int

const (
	// mcpReads changes nothing.
	mcpReads mcpEffect = iota + 1
	// mcpCreates adds records; repeating a call adds more.
	mcpCreates
	// mcpSets overwrites existing fields with the values given; repeating
	// a call changes nothing more.
	mcpSets
	// mcpAdjusts changes existing amounts relative to their current
	// values; repeating a call can change them again.
	mcpAdjusts
)

func (e mcpEffect) annotations(title string) *mcp.ToolAnnotations {
	annotations := &mcp.ToolAnnotations{Title: title, OpenWorldHint: new(false)}
	switch e {
	case mcpReads:
		annotations.ReadOnlyHint = true
	case mcpCreates:
		annotations.DestructiveHint = new(false)
	case mcpSets:
		annotations.DestructiveHint = new(true)
		annotations.IdempotentHint = true
	case mcpAdjusts:
		annotations.DestructiveHint = new(true)
	}
	return annotations
}

// mcpOperand names a command's positional arguments.
type mcpOperand struct {
	name        string
	description string
	// many is one or more values, given as an array; otherwise exactly one.
	many bool
}

// mcpArg overrides what a flag's definition gives its argument. Zero
// fields keep the derived value.
type mcpArg struct {
	// name replaces the flag name with underscores for hyphens.
	name string
	// description replaces the flag's usage.
	description string
	// value replaces the value kind the flag's type implies.
	value mcpValue
}

// mcpValue is the JSON shape of an argument and how a validated JSON value
// becomes the flag's command-line values.
type mcpValue interface {
	schema() *jsonschema.Schema
	// flagValues returns one value per use of the flag; none leaves the
	// flag unset.
	flagValues(raw json.RawMessage) ([]string, error)
}

// textValue is a string passed as given, at most maxLength characters
// when that is set.
type textValue struct{ maxLength int }

func (v textValue) schema() *jsonschema.Schema {
	schema := &jsonschema.Schema{Type: "string"}
	if v.maxLength > 0 {
		schema.MaxLength = new(v.maxLength)
	}
	return schema
}

func (v textValue) flagValues(raw json.RawMessage) ([]string, error) {
	var text string
	err := json.Unmarshal(raw, &text)
	return []string{text}, err
}

// choiceValue is one of a fixed set of words.
type choiceValue struct{ allowed []string }

func (v choiceValue) schema() *jsonschema.Schema {
	enum := make([]any, len(v.allowed))
	for i, word := range v.allowed {
		enum[i] = word
	}
	return &jsonschema.Schema{Type: "string", Enum: enum}
}

func (choiceValue) flagValues(raw json.RawMessage) ([]string, error) {
	return textValue{}.flagValues(raw)
}

// switchValue is a flag that is either set or absent: false leaves it
// unset, so it never conflicts with a flag it excludes. A switch that
// selects a mode, such as approving every unapproved transaction,
// accepts only true.
type switchValue struct{ onlyTrue bool }

func (v switchValue) schema() *jsonschema.Schema {
	schema := &jsonschema.Schema{Type: "boolean"}
	if v.onlyTrue {
		schema.Enum = []any{true}
	}
	return schema
}

func (v switchValue) flagValues(raw json.RawMessage) ([]string, error) {
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil || !on {
		return nil, err
	}
	return []string{"true"}, nil
}

// boolValue is a flag whose false is a value of its own, such as approved:
// false to mark a transaction unapproved.
type boolValue struct{}

func (boolValue) schema() *jsonschema.Schema { return &jsonschema.Schema{Type: "boolean"} }

func (boolValue) flagValues(raw json.RawMessage) ([]string, error) {
	var value bool
	err := json.Unmarshal(raw, &value)
	return []string{strconv.FormatBool(value)}, err
}

// countValue is a whole number of zero or more.
type countValue struct{}

func (countValue) schema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "integer", Minimum: new(0.0)}
}

func (countValue) flagValues(raw json.RawMessage) ([]string, error) {
	var count int
	err := json.Unmarshal(raw, &count)
	return []string{strconv.Itoa(count)}, err
}

// listValue is an array of strings, one flag use each.
type listValue struct{}

func (listValue) schema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "string"}}
}

func (listValue) flagValues(raw json.RawMessage) ([]string, error) {
	var values []string
	err := json.Unmarshal(raw, &values)
	return values, err
}

// amountValue is a currency amount as a JSON number, passed with the
// digits the caller wrote so the command's precision check sees them. A
// positive amount must be greater than zero.
type amountValue struct{ positive bool }

func (v amountValue) schema() *jsonschema.Schema {
	schema := &jsonschema.Schema{Type: "number"}
	if v.positive {
		schema.ExclusiveMinimum = new(0.0)
	}
	return schema
}

func (v amountValue) flagValues(raw json.RawMessage) ([]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var amount json.Number
	if err := decoder.Decode(&amount); err != nil {
		return nil, err
	}
	return []string{amount.String()}, nil
}

// splitLinesValue is the lines of a split as objects, each passed as one
// CATEGORY=AMOUNT[:memo] use of --split.
type splitLinesValue struct{}

func (splitLinesValue) schema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:     "array",
		MinItems: new(2),
		Items: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"category": {Type: "string", Description: `Category ID, exact name, or "Group: Name"`},
				"amount":   {Type: "number", Description: "Line amount in currency units, outflows negative"},
				"memo":     {Type: "string", Description: "Line memo"},
			},
			PropertyOrder:        []string{"category", "amount", "memo"},
			Required:             []string{"category", "amount"},
			AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
		},
	}
}

func (splitLinesValue) flagValues(raw json.RawMessage) ([]string, error) {
	var lines []struct {
		Amount   json.RawMessage `json:"amount"`
		Category string          `json:"category"`
		Memo     string          `json:"memo"`
	}
	if err := json.Unmarshal(raw, &lines); err != nil {
		return nil, err
	}
	values := make([]string, len(lines))
	for i, line := range lines {
		amount, err := amountValue{}.flagValues(line.Amount)
		if err != nil {
			return nil, fmt.Errorf("split line %d amount: %w", i+1, err)
		}
		values[i] = line.Category + "=" + amount[0]
		if line.Memo != "" {
			values[i] += ":" + line.Memo
		}
	}
	return values, nil
}
