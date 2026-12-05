package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// recordField is one field line of a record section in the output-formats
// topic: two spaces per nesting level, the field name, then its
// description, which may continue on more deeply indented lines.
var recordField = regexp.MustCompile(`^((?:  )+)([a-z_]+)(?:\s{2,}(.*))?$`)

// recordDocs reads one record section of the output-formats topic, such
// as "Transaction", into descriptions keyed by field path, with nested
// fields as "target.type" or "subtransactions.memo". The topic stays the
// one place record fields are documented.
func recordDocs(topic, section string) (map[string]string, error) {
	lines := strings.Split(topic, "\n")
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, section+" (") {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("the output-formats topic has no %q section", section)
	}
	for !strings.HasSuffix(lines[start], "):") {
		start++
	}

	docs := map[string]string{}
	var parents []string
	last := ""
	for _, line := range lines[start+1:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		if match := recordField.FindStringSubmatch(line); match != nil && len(match[1]) <= 4 {
			depth := len(match[1])/2 - 1
			parents = append(parents[:min(depth, len(parents))], match[2])
			last = strings.Join(parents, ".")
			docs[last] = match[3]
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent > 4 && last != "" {
			docs[last] += " " + strings.TrimSpace(line)
			continue
		}
		last = ""
	}
	return docs, nil
}

// describeRecord gives every property of a record schema its description
// from docs, with flags rewritten by words, and fails on a field the
// topic does not document.
func describeRecord(schema *jsonschema.Schema, docs map[string]string, words func(string) string, prefix string) error {
	for name, property := range schema.Properties {
		path := prefix + name
		doc, ok := docs[path]
		if !ok {
			return fmt.Errorf("the output-formats topic does not document %s", path)
		}
		doc = words(doc)
		if rest, isAmount := strings.CutPrefix(doc, "amount"); isAmount && property.Description != "" {
			switch {
			case rest == "" || strings.HasPrefix(rest, ";") || strings.HasPrefix(rest, ","):
				doc = property.Description + rest
			default:
				doc = property.Description + ";" + rest
			}
		}
		property.Description = doc
		nested := property
		if property.Items != nil {
			nested = property.Items
		}
		if nested.Properties != nil {
			if err := describeRecord(nested, docs, words, path+"."); err != nil {
				return err
			}
		}
	}
	return nil
}

// mcpFieldDocs replace field descriptions from the output-formats topic
// that describe CLI formats rather than the tool result, keyed by section
// and field path.
var mcpFieldDocs = map[string]string{
	"Transaction.dry_run": "true when the record is a dry-run preview; omitted otherwise",
	"Category.dry_run":    "true when the record is a dry-run preview; omitted otherwise. A month write's preview applies the change to assigned, available, and target.underfunded; a category update's preview shows the target's type, amount, and date. Either leaves out the target progress the API computes",
}

// mcpIDKinds say what an ID field identifies and which arguments take
// it, replacing the topic's bare "string". Keys are a field name, or a
// section and path for an id whose meaning depends on the record.
var mcpIDKinds = map[string]string{
	"Plan.id":                        "plan ID",
	"Account.id":                     "account ID; any account argument takes it",
	"Category.id":                    "category ID; any category argument takes it",
	"Category group.id":              "category group ID; any group argument takes it",
	"Transaction.id":                 "transaction ID; the transactions_* tools take it",
	"Transaction.subtransactions.id": "split line ID",
	"Payee.id":                       "payee ID; any payee argument takes it",
	"Scheduled transaction.id":       "scheduled transaction ID for scheduled_get",
	"Scheduled transaction.subtransactions.id": "split line ID",
	"Money movement.id":                        "money movement ID",
	"Funding report.id":                        "category ID; any category argument takes it",
	"account_id":                               "account ID",
	"transfer_account_id":                      "account ID",
	"payee_id":                                 "payee ID",
	"transfer_payee_id":                        "payee ID",
	"category_id":                              "category ID",
	"group_id":                                 "category group ID",
	"matched_transaction_id":                   "transaction ID",
	"transfer_transaction_id":                  "transaction ID",
	"import_id":                                "bank import ID; transactions_list import_id finds it",
	"from_id":                                  "category ID",
	"to_id":                                    "category ID",
}

// mcpRecordDocs are the field descriptions of one output-formats section
// as a tool result gives them: an ID field says what it identifies, and
// mcpFieldDocs replace what describes CLI formats.
func mcpRecordDocs(section string) (map[string]string, error) {
	docs, err := recordDocs(outputFormatsTopic().Long, section)
	if err != nil {
		return nil, err
	}
	for path, doc := range docs {
		leaf := path[strings.LastIndex(path, ".")+1:]
		rest, bare := strings.CutPrefix(doc, "string")
		if (leaf != "id" && !strings.HasSuffix(leaf, "_id")) || !bare {
			continue
		}
		kind, ok := mcpIDKinds[section+"."+path]
		if !ok {
			kind, ok = mcpIDKinds[leaf]
		}
		if !ok {
			return nil, fmt.Errorf("mcpIDKinds does not say what %s.%s identifies", section, path)
		}
		docs[path] = kind + rest
	}
	for key, doc := range mcpFieldDocs {
		if field, ok := strings.CutPrefix(key, section+"."); ok {
			docs[field] = doc
		}
	}
	return docs, nil
}

// dropProperty removes the property at path from an object schema, or
// from the items of an array property along the way, and reports whether
// it was there.
func dropProperty(schema *jsonschema.Schema, path []string) bool {
	if schema.Items != nil {
		schema = schema.Items
	}
	property, ok := schema.Properties[path[0]]
	if !ok {
		return false
	}
	if len(path) > 1 {
		return dropProperty(property, path[1:])
	}
	delete(schema.Properties, path[0])
	schema.Required = slices.DeleteFunc(schema.Required, func(name string) bool { return name == path[0] })
	schema.PropertyOrder = slices.DeleteFunc(schema.PropertyOrder, func(name string) bool { return name == path[0] })
	return true
}
