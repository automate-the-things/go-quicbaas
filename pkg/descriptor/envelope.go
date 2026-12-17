package descriptor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"gopkg.in/yaml.v3"
)

// DefaultNamespace is the namespace of a document that names none.
const DefaultNamespace = "default"

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Metadata is a descriptor's metadata (§1.1). The tenant is not a field: it
// is the tenant the document is applied in.
type Metadata struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Document is one native descriptor: the envelope of §1 with its spec left
// to the kind that serves it.
type Document struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   Metadata        `json:"metadata"`
	Spec       json.RawMessage `json:"spec"`
}

// Ref names the object a document declares.
func (d *Document) Ref() Ref {
	return Ref{APIVersion: d.APIVersion, Kind: d.Kind, Namespace: d.Metadata.Namespace, Name: d.Metadata.Name}
}

// Ref identifies one stored object of a tenant: its kind and full name.
type Ref struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
}

// FullName is the object's `<name>.<namespace>`.
func (r Ref) FullName() string { return r.Name + "." + r.Namespace }

// Key is the object's unique key in its tenant.
func (r Ref) Key() string { return r.APIVersion + "/" + r.Kind + "/" + r.FullName() }

func (r Ref) String() string { return r.Kind + " " + r.FullName() }

func invalid(field, format string, args ...any) error {
	return &orchestration.InputValidationError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// toJSON returns raw as JSON: a JSON document as is, a YAML document
// converted.
func toJSON(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, invalid("", "the document is empty")
	}
	if trimmed[0] == '{' {
		return trimmed, nil
	}
	var v any
	if err := yaml.Unmarshal(trimmed, &v); err != nil {
		return nil, invalid("", "the document is neither JSON nor YAML: %v", err)
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, invalid("", "the document is not an object")
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, invalid("", "the YAML document has no JSON form: %v", err)
	}
	return out, nil
}

// decodeStrict decodes data into v, refusing an unknown field and trailing
// data.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after the document")
	}
	return nil
}

// decodeEnvelope decodes and validates the envelope and metadata of raw,
// applying the metadata defaults. The spec is not validated here.
func decodeEnvelope(raw []byte) (*Document, error) {
	data, err := toJSON(raw)
	if err != nil {
		return nil, err
	}
	var doc Document
	if err := decodeStrict(data, &doc); err != nil {
		return nil, invalid("", "%v", err)
	}
	if doc.APIVersion == "" {
		return nil, invalid("apiVersion", "required")
	}
	if group, version, ok := strings.Cut(doc.APIVersion, "/"); !ok || group == "" || version == "" || strings.Contains(version, "/") {
		return nil, invalid("apiVersion", "%q is not <group>/<version>", doc.APIVersion)
	}
	if doc.Kind == "" {
		return nil, invalid("kind", "required")
	}
	if err := validateMetadata(&doc.Metadata); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(doc.Spec)) == 0 || bytes.Equal(bytes.TrimSpace(doc.Spec), []byte("null")) {
		return nil, invalid("spec", "required")
	}
	return &doc, nil
}

func validateMetadata(m *Metadata) error {
	if m.Name == "" {
		return invalid("metadata.name", "required")
	}
	if !dnsLabel.MatchString(m.Name) {
		return invalid("metadata.name", "%q is not a DNS label", m.Name)
	}
	if m.Namespace == "" {
		m.Namespace = DefaultNamespace
	}
	if !dnsLabel.MatchString(m.Namespace) {
		return invalid("metadata.namespace", "%q is not a DNS label", m.Namespace)
	}
	if strings.HasPrefix(m.Namespace, "sys-") || strings.HasPrefix(m.Namespace, "ext-") {
		return invalid("metadata.namespace", "%q is reserved: namespaces beginning sys- and ext- are refused to a tenant's own descriptors", m.Namespace)
	}
	return nil
}
