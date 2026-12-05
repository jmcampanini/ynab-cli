package cli

import (
	"fmt"
	"regexp"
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
