package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
)

// jsonNode is a JSON value that keeps its object keys in the order they
// came, so a tool can drop or shorten parts of a record and still print
// it in the command's field order. Scalars keep their bytes.
type jsonNode struct {
	// kind is '{' for an object, '[' for an array, and 0 for a scalar.
	kind   byte
	keys   []string
	values []*jsonNode
	raw    json.RawMessage
}

func parseJSONNode(raw json.RawMessage) (*jsonNode, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("empty JSON value")
	}
	if raw[0] != '{' && raw[0] != '[' {
		return &jsonNode{raw: raw}, nil
	}
	node := &jsonNode{kind: raw[0]}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	for decoder.More() {
		if node.kind == '{' {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			node.keys = append(node.keys, key.(string))
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		child, err := parseJSONNode(value)
		if err != nil {
			return nil, err
		}
		node.values = append(node.values, child)
	}
	return node, nil
}

func (n *jsonNode) MarshalJSON() ([]byte, error) {
	if n.kind == 0 {
		return n.raw, nil
	}
	var out bytes.Buffer
	out.WriteByte(n.kind)
	for i, value := range n.values {
		if i > 0 {
			out.WriteByte(',')
		}
		if n.kind == '{' {
			key, _ := json.Marshal(n.keys[i])
			out.Write(key)
			out.WriteByte(':')
		}
		encoded, err := value.MarshalJSON()
		if err != nil {
			return nil, err
		}
		out.Write(encoded)
	}
	out.WriteByte(map[byte]byte{'{': '}', '[': ']'}[n.kind])
	return out.Bytes(), nil
}

// field returns an object's value for key, or nil.
func (n *jsonNode) field(key string) *jsonNode {
	if i := slices.Index(n.keys, key); i >= 0 {
		return n.values[i]
	}
	return nil
}

// drop removes the field at path, applying the rest of the path to every
// item of an array along the way.
func (n *jsonNode) drop(path []string) {
	switch n.kind {
	case '[':
		for _, item := range n.values {
			item.drop(path)
		}
	case '{':
		i := slices.Index(n.keys, path[0])
		switch {
		case i < 0:
		case len(path) == 1:
			n.keys = slices.Delete(n.keys, i, i+1)
			n.values = slices.Delete(n.values, i, i+1)
		default:
			n.values[i].drop(path[1:])
		}
	}
}

// longestArray finds the array with the most items at or below n, with
// its path, such as records[0].underfunded.
func (n *jsonNode) longestArray(path string) (*jsonNode, string) {
	var best *jsonNode
	bestPath := ""
	consider := func(node *jsonNode, at string) {
		if found, foundPath := node.longestArray(at); found != nil && (best == nil || len(found.values) > len(best.values)) {
			best, bestPath = found, foundPath
		}
	}
	switch n.kind {
	case '[':
		best, bestPath = n, path
		for i, item := range n.values {
			consider(item, path+"["+strconv.Itoa(i)+"]")
		}
	case '{':
		for i, key := range n.keys {
			consider(n.values[i], path+"."+key)
		}
	}
	return best, bestPath
}
