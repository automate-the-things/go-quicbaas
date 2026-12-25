package descriptor

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

type parsePort struct {
	Name string `json:"name"`
	Port int32  `json:"port"`
}

type parseSpec struct {
	Containers []struct {
		Image string            `json:"image"`
		Env   map[string]string `json:"env,omitempty"`
		Ports []parsePort       `json:"ports,omitempty"`
	} `json:"containers"`
	Scale *struct {
		Replicas int `json:"replicas"`
	} `json:"scale,omitempty"`
	Ratio float64 `json:"ratio,omitempty"`
	Since string  `json:"since,omitempty"`
	Ready bool    `json:"ready,omitempty"`
}

func parseRegistry(t testing.TB) *Registry {
	t.Helper()
	r, err := NewRegistry(&TypedKind[parseSpec]{Version: APIVersion, KindName: KindService, WriterClass: ClassDescriptor})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// specDoc returns a JSON document with the spec given.
func specDoc(spec string) string {
	return `{"apiVersion":"quicbaas/v1","kind":"Service","metadata":{"name":"a"},"spec":` + spec + `}`
}

// metaDoc returns a JSON document with the metadata given.
func metaDoc(meta string) string {
	return `{"apiVersion":"quicbaas/v1","kind":"Service","metadata":` + meta + `,"spec":{"containers":[]}}`
}

// wantField fails unless raw is refused at the JSON path field.
func wantField(t *testing.T, raw, field string) {
	t.Helper()
	doc, _, err := parseRegistry(t).Parse([]byte(raw))
	var iv *orchestration.InputValidationError
	if !errors.As(err, &iv) {
		t.Fatalf("want InputValidationError, got doc %+v, error %v", doc, err)
	}
	if iv.Field != field {
		t.Fatalf("field %q, want %q (%v)", iv.Field, field, err)
	}
}

func TestParse_UnknownFieldRefusedWithItsPath(t *testing.T) {
	for name, c := range map[string]struct{ doc, field string }{
		"envelope":          {`{"apiVersion":"quicbaas/v1","kind":"Service","metadata":{"name":"a"},"spec":{},"status":{}}`, "status"},
		"metadata":          {metaDoc(`{"name":"a","uid":"1"}`), "metadata.uid"},
		"metadata tenant":   {metaDoc(`{"name":"a","tenant":"t2"}`), "metadata.tenant"},
		"spec":              {specDoc(`{"hostNetwork":true}`), "spec.hostNetwork"},
		"in a list":         {specDoc(`{"containers":[{"image":"x"},{"image":"y","privileged":true}]}`), "spec.containers[1].privileged"},
		"in a nested list":  {specDoc(`{"containers":[{"ports":[{"hostPort":1}]}]}`), "spec.containers[0].ports[0].hostPort"},
		"behind a pointer":  {specDoc(`{"scale":{"max":1}}`), "spec.scale.max"},
		"other letter case": {specDoc(`{"Containers":[]}`), "spec.Containers"},
		"not an identifier": {specDoc(`{"a b":1}`), `spec["a b"]`},
		"yaml":              {"apiVersion: quicbaas/v1\nkind: Service\nmetadata: {name: a}\nspec:\n  containers:\n  - image: x\n    tty: true\n", "spec.containers[0].tty"},
	} {
		t.Run(name, func(t *testing.T) { wantField(t, c.doc, c.field) })
	}
}

func TestParse_WrongTypeRefusedWithItsPath(t *testing.T) {
	for name, c := range map[string]struct{ doc, field string }{
		"string":           {specDoc(`{"containers":[{"image":1}]}`), "spec.containers[0].image"},
		"integer":          {specDoc(`{"scale":{"replicas":"2"}}`), "spec.scale.replicas"},
		"fraction":         {specDoc(`{"scale":{"replicas":1.5}}`), "spec.scale.replicas"},
		"integer range":    {specDoc(`{"containers":[{"ports":[{"port":2147483648}]}]}`), "spec.containers[0].ports[0].port"},
		"number":           {specDoc(`{"ratio":"1"}`), "spec.ratio"},
		"boolean":          {specDoc(`{"ready":"true"}`), "spec.ready"},
		"list":             {specDoc(`{"containers":{}}`), "spec.containers"},
		"object":           {specDoc(`{"scale":[]}`), "spec.scale"},
		"map":              {specDoc(`{"containers":[{"env":[]}]}`), "spec.containers[0].env"},
		"map value":        {specDoc(`{"containers":[{"env":{"A":1}}]}`), "spec.containers[0].env.A"},
		"spec not object":  {specDoc(`[]`), "spec"},
		"yaml boolean key": {"apiVersion: quicbaas/v1\nkind: Service\nmetadata: {name: a}\nspec: {since: true}\n", "spec.since"},
	} {
		t.Run(name, func(t *testing.T) { wantField(t, c.doc, c.field) })
	}
}

func TestParse_UnregisteredKindNamesTheKind(t *testing.T) {
	_, _, err := parseRegistry(t).Parse([]byte(`{"apiVersion":"acme.db/v1","kind":"Database","metadata":{"name":"a"},"spec":{}}`))
	var uk *UnregisteredKindError
	if !errors.As(err, &uk) || uk.Kind != "Database" || uk.APIVersion != "acme.db/v1" || !errors.Is(err, ErrUnregisteredKind) {
		t.Fatalf("want UnregisteredKindError for Database, got %v", err)
	}
	if !strings.Contains(err.Error(), `"Database"`) {
		t.Fatalf("the error does not name the kind: %v", err)
	}
	var iv *orchestration.InputValidationError
	if !errors.As(err, &iv) || iv.Field != "kind" {
		t.Fatalf("not an invalid argument at kind: %v", err)
	}
}

func TestParse_UnservedVersionRefused(t *testing.T) {
	for _, av := range []string{"quicbaas/v2", "other/v1"} {
		_, _, err := parseRegistry(t).Parse([]byte(`{"apiVersion":"` + av + `","kind":"Service","metadata":{"name":"a"},"spec":{}}`))
		var iv *orchestration.InputValidationError
		if !errors.Is(err, ErrAPIVersion) || !errors.As(err, &iv) || iv.Field != "apiVersion" {
			t.Fatalf("%s: want ErrAPIVersion at apiVersion, got %v", av, err)
		}
		if !strings.Contains(err.Error(), APIVersion) {
			t.Fatalf("%s: the error does not list the served version: %v", av, err)
		}
	}
}

func TestParse_ReservedNamespaceRefusedForATenant(t *testing.T) {
	for _, ns := range []string{"sys-core", "ext-pg", "sys-", "ext-"} {
		t.Run(ns, func(t *testing.T) { wantField(t, metaDoc(`{"name":"a","namespace":"`+ns+`"}`), "metadata.namespace") })
	}
	if _, _, err := parseRegistry(t).Parse([]byte(metaDoc(`{"name":"a","namespace":"system"}`))); err != nil {
		t.Fatalf("a namespace outside the reserved prefixes is refused: %v", err)
	}
}

func TestParse_LabelsFollowTheKubernetesRules(t *testing.T) {
	long := strings.Repeat("a", 64)
	for name, c := range map[string]struct{ key, value, field string }{
		"empty key":        {"", "v", `metadata.labels[""]`},
		"bad key":          {"-tier", "v", `metadata.labels["-tier"]`},
		"long key":         {long, "v", `metadata.labels.` + long},
		"empty prefix":     {"/tier", "v", `metadata.labels["/tier"]`},
		"bad prefix":       {"A_b/tier", "v", `metadata.labels["A_b/tier"]`},
		"long prefix":      {strings.Repeat("a.", 126) + "ab/tier", "v", `metadata.labels["` + strings.Repeat("a.", 126) + `ab/tier"]`},
		"two slashes":      {"a/b/c", "v", `metadata.labels["a/b/c"]`},
		"bad value":        {"tier", "a b", `metadata.labels.tier`},
		"long value":       {"tier", long, `metadata.labels.tier`},
		"value ends badly": {"tier", "web-", `metadata.labels.tier`},
	} {
		t.Run(name, func(t *testing.T) {
			wantField(t, metaDoc(`{"name":"a","labels":{"`+c.key+`":"`+c.value+`"}}`), c.field)
		})
	}
	doc, _, err := parseRegistry(t).Parse([]byte(metaDoc(`{"name":"a","labels":{"example.com/tier":"Web_1.x","empty":""},"annotations":{"any key":"any text\n"}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Metadata.Labels["example.com/tier"] != "Web_1.x" || doc.Metadata.Annotations["any key"] != "any text\n" {
		t.Fatalf("metadata %+v", doc.Metadata)
	}
}

func TestParse_YAMLAndJSONGiveTheSameDocument(t *testing.T) {
	r := parseRegistry(t)
	yamlDoc := `---
# a comment
apiVersion: quicbaas/v1
kind: Service
metadata:
  name: web
  labels: &l {tier: "1"}
  annotations: *l
spec:
  since: 2026-01-02
  ratio: 2.50
  ready: true
  scale: {replicas: 0x10}
  containers:
  - image: 'x'
    env: {A: "yes", B: ~}
`
	jsonDoc := `{"spec":{"containers":[{"env":{"B":null,"A":"yes"},"image":"x"}],"scale":{"replicas":16},"ready":true,"ratio":2.50,"since":"2026-01-02"},
		"metadata":{"name":"web","labels":{"tier":"1"},"annotations":{"tier":"1"}},"kind":"Service","apiVersion":"quicbaas/v1"}`
	fromYAML, _, err := r.Parse([]byte(yamlDoc))
	if err != nil {
		t.Fatal(err)
	}
	fromJSON, _, err := r.Parse([]byte(jsonDoc))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromYAML, fromJSON) {
		t.Fatalf("documents differ:\n%s\n%s", fromYAML.Spec, fromJSON.Spec)
	}
	flow, _, err := r.Parse([]byte(`{apiVersion: quicbaas/v1, kind: Service, metadata: {name: web}, spec: {}}`))
	if err != nil || flow.Metadata.Name != "web" {
		t.Fatalf("a YAML flow mapping is refused: %v", err)
	}
}

func TestParse_DuplicateYAMLKeyRefused(t *testing.T) {
	head := "apiVersion: quicbaas/v1\nkind: Service\n"
	for name, c := range map[string]struct{ doc, field string }{
		"envelope":    {head + "kind: Job\nmetadata: {name: a}\nspec: {}\n", "kind"},
		"metadata":    {head + "metadata: {name: a, name: b}\nspec: {}\n", "metadata.name"},
		"spec":        {head + "metadata: {name: a}\nspec:\n  containers:\n  - image: x\n    image: y\n", "spec.containers[0].image"},
		"json":        {specDoc(`{"containers":[{"image":"x","image":"y"}]}`), "spec.containers[0].image"},
		"json escape": {metaDoc(`{"name":"a","n\u0061me":"b"}`), "metadata.name"},
	} {
		t.Run(name, func(t *testing.T) { wantField(t, c.doc, c.field) })
	}
}

func TestParse_MalformedDocumentRefused(t *testing.T) {
	good := "apiVersion: quicbaas/v1\nkind: Service\nmetadata: {name: a}\nspec: {}\n"
	bomb := "a: &a [x,x,x,x,x,x,x,x,x]\n"
	for c := 'b'; c <= 'i'; c++ {
		p := string(c - 1)
		bomb += string(c) + ": &" + string(c) + " [" + strings.TrimSuffix(strings.Repeat("*"+p+",", 9), ",") + "]\n"
	}
	for name, c := range map[string]struct{ doc, field string }{
		"second document": {good + "---\n" + good, ""},
		"trailing JSON":   {specDoc(`{}`) + specDoc(`{}`), ""},
		"broken YAML":     {"a: [", ""},
		"scalar":          {"text", ""},
		"list":            {"- a", ""},
		"comment only":    {"# nothing", ""},
		"not UTF-8":       {metaDoc("{\"name\":\"a\",\"annotations\":{\"k\":\"\xff\"}}"), ""},
		"alias bomb":      {bomb, ""},
		"self alias":      {"spec: &s\n  a: *s\n", ""},
		"merge key":       {"spec: &s {}\nmetadata:\n  <<: *s\n", "metadata"},
		"key not string":  {"spec: {1: a}\n", "spec"},
		"custom tag":      {"spec: !secret x\n", "spec"},
		"not a number":    {"spec: {ratio: .nan}\n", "spec.ratio"},
	} {
		t.Run(name, func(t *testing.T) { wantField(t, c.doc, c.field) })
	}
	deep := strings.Repeat(`{"a":`, maxDepth+1) + "1" + strings.Repeat("}", maxDepth+1)
	if _, _, err := parseRegistry(t).Parse([]byte(specDoc(deep))); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Fatalf("a document nested too deep is accepted: %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(specDoc(`{"containers":[{"image":"x"}],"scale":{"replicas":2}}`)))
	f.Add([]byte("apiVersion: quicbaas/v1\nkind: Service\nmetadata: {name: a, labels: {a/b: c}}\nspec: {since: 2026-01-02, ratio: 1e3}\n"))
	f.Add([]byte("a: &a [*a]"))
	f.Add([]byte(`{"kind":1}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		r := parseRegistry(t)
		doc, k, err := r.Parse(raw)
		if err != nil {
			var iv *orchestration.InputValidationError
			if !errors.As(err, &iv) {
				t.Fatalf("a refusal that is no InputValidationError: %v", err)
			}
			return
		}
		if k.Name() != doc.Kind || doc.Metadata.Name == "" || doc.Metadata.Namespace == "" {
			t.Fatalf("accepted an incomplete document: %+v", doc)
		}
		// What was accepted is accepted again, unchanged, in its JSON form.
		out, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		again, _, err := r.Parse(out)
		if err != nil {
			t.Fatalf("the parsed document is refused: %v\n%s", err, out)
		}
		out2, err := json.Marshal(again)
		if err != nil || string(out) != string(out2) {
			t.Fatalf("the document changed: %v\n%s\n%s", err, out, out2)
		}
	})
}
