package descriptor

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Strict decoding. A document, JSON or YAML, is read into one tree of
// map[string]any, []any, string, json.Number, bool and nil. The tree is
// checked against the Go type it decodes into, so an unknown field, a wrong
// type and a key given twice are refused with the JSON path of the field.
// encoding/json alone reports no path, matches names in any letter case and
// keeps the last of two equal keys.

var pathName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// member returns the JSON path of the field name of the object at path.
func member(path, name string) string {
	switch {
	case !pathName.MatchString(name):
		return path + "[" + strconv.Quote(name) + "]"
	case path == "":
		return name
	default:
		return path + "." + name
	}
}

// element returns the JSON path of the element i of the list at path.
func element(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }

// treeReader builds the tree of one document within the size limits.
type treeReader struct{ nodes int }

// enter counts one value at the given depth.
func (r *treeReader) enter(depth int) error {
	if depth > maxDepth {
		return invalid("", "the document is nested more than %d levels deep", maxDepth)
	}
	if r.nodes++; r.nodes > maxNodes {
		return invalid("", "the document holds more than %d values", maxNodes)
	}
	return nil
}

// parseTree reads one JSON or YAML document.
func parseTree(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, invalid("", "the document is not UTF-8")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, invalid("", "the document is empty")
	}
	if json.Valid(trimmed) {
		return parseJSON("", trimmed)
	}
	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, invalid("", "the document is empty")
	} else if err != nil {
		return nil, invalid("", "the document is neither JSON nor YAML: %v", err)
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, invalid("", "trailing data after the document: one document is expected")
	}
	if len(doc.Content) != 1 {
		return nil, invalid("", "the document is empty")
	}
	return new(treeReader).yaml("", doc.Content[0], 0)
}

// parseJSON reads one JSON value found at path.
func parseJSON(path string, data []byte) (any, error) {
	if !json.Valid(data) {
		return nil, invalid(path, "not one JSON value")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return new(treeReader).json(path, dec, 0)
}

func (r *treeReader) json(path string, dec *json.Decoder, depth int) (any, error) {
	if err := r.enter(depth); err != nil {
		return nil, err
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, invalid(path, "malformed JSON: %v", err)
	}
	switch tok {
	case json.Delim('{'):
		m := map[string]any{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, invalid(path, "malformed JSON: %v", err)
			}
			name, ok := key.(string)
			if !ok {
				return nil, invalid(path, "a field name must be a string")
			}
			at := member(path, name)
			if _, dup := m[name]; dup {
				return nil, invalid(at, "given twice")
			}
			if m[name], err = r.json(at, dec, depth+1); err != nil {
				return nil, err
			}
		}
		if _, err := dec.Token(); err != nil {
			return nil, invalid(path, "malformed JSON: %v", err)
		}
		return m, nil
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			v, err := r.json(element(path, len(list)), dec, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		if _, err := dec.Token(); err != nil {
			return nil, invalid(path, "malformed JSON: %v", err)
		}
		return list, nil
	default:
		return tok, nil
	}
}

func (r *treeReader) yaml(path string, n *yaml.Node, depth int) (any, error) {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if err := r.enter(depth); err != nil {
		return nil, err
	}
	switch tag := n.ShortTag(); {
	case n.Kind == yaml.MappingNode && tag == "!!map":
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			key := n.Content[i]
			for key.Kind == yaml.AliasNode {
				key = key.Alias
			}
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
				return nil, invalid(path, "line %d: a field name must be a string; a merge key is not supported", key.Line)
			}
			at := member(path, key.Value)
			if _, dup := m[key.Value]; dup {
				return nil, invalid(at, "given twice")
			}
			v, err := r.yaml(at, n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			m[key.Value] = v
		}
		return m, nil
	case n.Kind == yaml.SequenceNode && tag == "!!seq":
		list := make([]any, 0, len(n.Content))
		for i, c := range n.Content {
			v, err := r.yaml(element(path, i), c, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		return list, nil
	case n.Kind == yaml.ScalarNode:
		return yamlScalar(path, n, tag)
	default:
		return nil, invalid(path, "YAML tag %q is not supported", n.Tag)
	}
}

// yamlScalar returns the value JSON would hold. A date stays the text that
// was written, since JSON has no date.
func yamlScalar(path string, n *yaml.Node, tag string) (any, error) {
	switch tag {
	case "!!str", "!!timestamp":
		return n.Value, nil
	case "!!null":
		return nil, nil
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			return nil, invalid(path, "%v", err)
		}
		return b, nil
	case "!!int", "!!float":
		if c := n.Value; c != "" && (c[0] == '-' || c[0] >= '0' && c[0] <= '9') && json.Valid([]byte(c)) {
			return json.Number(c), nil
		}
		var v any
		if err := n.Decode(&v); err != nil {
			return nil, invalid(path, "%v", err)
		}
		out, err := json.Marshal(v)
		if err != nil {
			return nil, invalid(path, "%q has no JSON form", n.Value)
		}
		return json.Number(out), nil
	default:
		return nil, invalid(path, "YAML tag %q is not supported", n.Tag)
	}
}

// decodeTree decodes the tree found at path into v, a non-nil pointer.
func decodeTree(path string, tree, v any) error {
	if err := checkShape(path, tree, reflect.TypeOf(v).Elem()); err != nil {
		return err
	}
	data, err := json.Marshal(tree)
	if err != nil {
		return invalid(path, "%v", err)
	}
	// checkShape does not look inside a type with its own decoder.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid(path, "%v", err)
	}
	return nil
}

var (
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// checkShape checks the tree at path against the type it decodes into. The
// first violation, in field-name order, is returned.
func checkShape(path string, tree any, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if p := reflect.PointerTo(t); tree == nil || p.Implements(jsonUnmarshaler) || p.Implements(textUnmarshaler) {
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		return checkObject(path, tree, structFields(t), nil)
	case reflect.Map:
		return checkObject(path, tree, nil, t.Elem())
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return nil // base64 text, which encoding/json checks
		}
		list, ok := tree.([]any)
		if !ok {
			return invalid(path, "must be a list")
		}
		for i, v := range list {
			if err := checkShape(element(path, i), v, t.Elem()); err != nil {
				return err
			}
		}
	case reflect.String:
		if _, ok := tree.(string); !ok && t != reflect.TypeFor[json.Number]() {
			return invalid(path, "must be a string")
		}
	case reflect.Bool:
		if _, ok := tree.(bool); !ok {
			return invalid(path, "must be true or false")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := tree.(json.Number)
		if _, err := strconv.ParseInt(n.String(), 10, t.Bits()); !ok || err != nil {
			return invalid(path, "must be an integer of %d bits", t.Bits())
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, ok := tree.(json.Number)
		if _, err := strconv.ParseUint(n.String(), 10, t.Bits()); !ok || err != nil {
			return invalid(path, "must be an integer of %d bits, 0 or more", t.Bits())
		}
	case reflect.Float32, reflect.Float64:
		n, ok := tree.(json.Number)
		if _, err := strconv.ParseFloat(n.String(), t.Bits()); !ok || err != nil {
			return invalid(path, "must be a number")
		}
	}
	return nil
}

// checkObject checks an object whose fields are given by name, or are all of
// the type elem when it is not nil.
func checkObject(path string, tree any, fields map[string]reflect.Type, elem reflect.Type) error {
	m, ok := tree.(map[string]any)
	if !ok {
		return invalid(path, "must be an object")
	}
	for _, name := range sortedKeys(m) {
		t, at := elem, member(path, name)
		if t == nil {
			if t, ok = fields[name]; !ok {
				return invalid(at, "unknown field")
			}
		}
		if err := checkShape(at, m[name], t); err != nil {
			return err
		}
	}
	return nil
}

// structFields returns the JSON fields of the struct type t.
func structFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for _, f := range reflect.VisibleFields(t) {
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if tag == "-" || !f.IsExported() || f.Anonymous && name == "" {
			continue // an embedded struct's fields are visible themselves
		}
		if name == "" {
			name = f.Name
		}
		out[name] = f.Type
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// labelName is a Kubernetes label name, or a label value that is not empty.
var labelName = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)

// validateLabels applies the Kubernetes rules for label keys and values.
func validateLabels(path string, labels map[string]string) error {
	for _, key := range sortedKeys(labels) {
		at := member(path, key)
		prefix, name, prefixed := strings.Cut(key, "/")
		if !prefixed {
			name = key
		} else if err := checkSubdomain(prefix); err != nil {
			return invalid(at, "the prefix of a label key %v", err)
		}
		if !labelName.MatchString(name) {
			return invalid(at, "%q is not a label key: 1 to 63 letters, digits, '-', '_' and '.', starting and ending with a letter or digit", key)
		}
		if v := labels[key]; v != "" && !labelName.MatchString(v) {
			return invalid(at, "%q is not a label value: at most 63 letters, digits, '-', '_' and '.', starting and ending with a letter or digit", v)
		}
	}
	return nil
}

// checkSubdomain checks a DNS subdomain: DNS labels joined by dots.
func checkSubdomain(s string) error {
	if len(s) > 253 {
		return fmt.Errorf("is longer than 253 characters")
	}
	for _, l := range strings.Split(s, ".") {
		if !dnsLabel.MatchString(l) {
			return fmt.Errorf("is not a DNS name: %q", s)
		}
	}
	return nil
}
