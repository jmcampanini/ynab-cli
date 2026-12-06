package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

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
	// operands name the command's positional arguments in the order the
	// command takes them; empty when it takes none.
	operands []mcpOperand
	// brief lists record fields, as dotted paths such as
	// "subtransactions.payee_id", that the tool leaves out of its records:
	// IDs beside the names a listing already gives, and provenance the get
	// tools return in full.
	brief []string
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
	// mcpRemoves deletes a record; repeating a call finds nothing more to
	// delete.
	mcpRemoves
)

// String is the effect as the help's tool list names it.
func (e mcpEffect) String() string {
	return map[mcpEffect]string{mcpReads: "reads", mcpCreates: "creates", mcpSets: "sets", mcpAdjusts: "adjusts", mcpRemoves: "removes"}[e]
}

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
	case mcpRemoves:
		annotations.DestructiveHint = new(true)
		annotations.IdempotentHint = true
	}
	return annotations
}

// mcpOperand is one of a command's positional arguments.
type mcpOperand struct {
	name        string
	description string
	// value is the operand's JSON shape; nil is a string.
	value mcpValue
	// optional lets a call leave the operand out; only the last operand
	// may be optional.
	optional bool
	// many is one or more values, given as an array, and must be the last
	// operand.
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
	// jsonValue is the argument, as JSON, that gives the flag these
	// command-line values: the reverse of flagValues.
	jsonValue(values []string) (string, error)
}

// jsonText is a value as JSON, or an error when it cannot be one.
func jsonText(value any) (string, error) {
	text, err := json.Marshal(value)
	return string(text), err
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

func (textValue) jsonValue(values []string) (string, error) {
	return jsonText(values[len(values)-1])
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

func (choiceValue) jsonValue(values []string) (string, error) {
	return textValue{}.jsonValue(values)
}

// switchValue is a flag that is either set or absent: false leaves it
// unset, so it never conflicts with a flag it excludes.
type switchValue struct{}

func (switchValue) schema() *jsonschema.Schema { return &jsonschema.Schema{Type: "boolean"} }

func (switchValue) flagValues(raw json.RawMessage) ([]string, error) {
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil || !on {
		return nil, err
	}
	return []string{"true"}, nil
}

func (switchValue) jsonValue(values []string) (string, error) {
	if len(values) == 0 || values[len(values)-1] == "" {
		return "true", nil
	}
	return boolValue{}.jsonValue(values)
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

func (boolValue) jsonValue(values []string) (string, error) {
	value, err := strconv.ParseBool(values[len(values)-1])
	return strconv.FormatBool(value), err
}

// countValue is a whole number from zero to maxCount. A whole number
// written with a fraction, such as 5.0, counts.
type countValue struct{}

// maxCount bounds limit and offset, far past any plan's record count, so
// offset plus limit cannot overflow.
const maxCount = 1_000_000

func (countValue) schema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "integer", Minimum: new(0.0), Maximum: new(float64(maxCount))}
}

func (countValue) flagValues(raw json.RawMessage) ([]string, error) {
	var count float64
	if err := json.Unmarshal(raw, &count); err != nil {
		return nil, err
	}
	return []string{strconv.Itoa(int(count))}, nil
}

func (countValue) jsonValue(values []string) (string, error) {
	count, err := strconv.Atoi(values[len(values)-1])
	return strconv.Itoa(count), err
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

func (listValue) jsonValue(values []string) (string, error) { return jsonText(values) }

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

func (amountValue) jsonValue(values []string) (string, error) {
	amount := values[len(values)-1]
	if _, err := strconv.ParseFloat(amount, 64); err != nil {
		return "", fmt.Errorf("amount %q is not a number", amount)
	}
	return amount, nil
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
				"category": {Type: "string", MinLength: new(1), Pattern: "^[^=]*$", Description: `Category ID, exact name, or "Group: Name"; a name containing = must be given by ID`},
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

func (splitLinesValue) jsonValue(values []string) (string, error) {
	lines := make([]string, len(values))
	for i, value := range values {
		category, rest, _ := strings.Cut(value, "=")
		amount, memo, _ := strings.Cut(rest, ":")
		number, err := amountValue{}.jsonValue([]string{amount})
		if err != nil {
			return "", err
		}
		line := map[string]any{"category": category, "amount": json.RawMessage(number)}
		if memo != "" {
			line["memo"] = memo
		}
		if lines[i], err = jsonText(line); err != nil {
			return "", err
		}
	}
	return "[" + strings.Join(lines, ",") + "]", nil
}
