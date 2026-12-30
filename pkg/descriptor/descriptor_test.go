package descriptor

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

const (
	builtinAV = "platform.test/v1"
	pluginAV  = "widgets.plugin.test/v1"
)

type svcSpec struct {
	Image    string `json:"image"`
	Replicas int    `json:"replicas,omitempty"`
}

type widgetSpec struct {
	Size int `json:"size"`
}

func builtinKind() Kind {
	return &TypedKind[svcSpec]{Version: builtinAV, KindName: "Service", WriterClass: ClassDescriptor,
		Check: func(s *svcSpec) error {
			if s.Image == "" {
				return invalid("spec.image", "required")
			}
			return nil
		}}
}

func pluginKind() Kind {
	return &TypedKind[widgetSpec]{Version: pluginAV, KindName: "Widget", WriterClass: ClassDescriptor}
}

type fixture struct {
	t      *testing.T
	keys   map[string]crypto.Signer // tenant -> signer, key id = tenant
	ring   *Keyring
	store  *MemoryStore
	reg    *Registry
	app    *Applier
	ctx    context.Context
	scheme Scheme
}

func newFixture(t *testing.T, tenants ...string) *fixture {
	t.Helper()
	reg, err := NewRegistry(builtinKind())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, keys: map[string]crypto.Signer{}, ring: &Keyring{}, store: &MemoryStore{}, reg: reg,
		ctx: context.Background(), scheme: DefaultScheme}
	for _, tn := range tenants {
		// local-keygen-ok: stands in for the tenant's go-xkms release signing key.
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		f.keys[tn] = k
		f.ring.SetPolicy(tn, TenantPolicy{Keys: map[string]crypto.PublicKey{tn: k.Public()}})
	}
	f.app = &Applier{Registry: reg, Store: f.store, Verifier: f.ring}
	return f
}

func (f *fixture) sign(tenant, doc string) *provenance.Envelope {
	f.t.Helper()
	env, err := Sign([]byte(doc), f.scheme, tenant, f.keys[tenant])
	if err != nil {
		f.t.Fatal(err)
	}
	return env
}

func svc(name, image string) string {
	return fmt.Sprintf(`{"apiVersion":%q,"kind":"Service","metadata":{"name":%q},"spec":{"image":%q}}`, builtinAV, name, image)
}

func widget(name string, size int) string {
	return fmt.Sprintf(`{"apiVersion":%q,"kind":"Widget","metadata":{"name":%q,"namespace":"tools"},"spec":{"size":%d}}`, pluginAV, name, size)
}

func ops(p *Plan) string {
	var b []string
	for _, c := range p.Changes {
		b = append(b, string(c.Op)+":"+c.Ref.Kind+"/"+c.Ref.FullName())
	}
	return strings.Join(b, ",")
}

func (f *fixture) keysOf(tenant string) string {
	f.t.Helper()
	objs, err := f.store.List(f.ctx, tenant)
	if err != nil {
		f.t.Fatal(err)
	}
	var b []string
	for _, o := range objs {
		b = append(b, o.Ref.Kind+"/"+o.Ref.FullName()+"="+string(o.Writer.Class))
	}
	return strings.Join(b, ",")
}

func TestUnregisteredKindRefusedNamingTheKind(t *testing.T) {
	f := newFixture(t, "t1")
	_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", widget("w", 1))}, false)
	var uk *UnregisteredKindError
	if !errors.As(err, &uk) || uk.Kind != "Widget" || !errors.Is(err, ErrUnregisteredKind) {
		t.Fatalf("want UnregisteredKindError for Widget, got %v", err)
	}
	if !strings.Contains(err.Error(), `"Widget"`) {
		t.Fatalf("error does not name the kind: %v", err)
	}
	if got := f.keysOf("t1"); got != "" {
		t.Fatalf("refused set stored %q", got)
	}
}

func TestAPIVersionNotServedRefused(t *testing.T) {
	f := newFixture(t)
	_, _, err := f.reg.Parse([]byte(`{"apiVersion":"platform.test/v2","kind":"Service","metadata":{"name":"a"},"spec":{"image":"x"}}`))
	if !errors.Is(err, ErrAPIVersion) {
		t.Fatalf("want ErrAPIVersion, got %v", err)
	}
}

func TestParseRefusals(t *testing.T) {
	f := newFixture(t)
	cases := map[string]struct{ doc, field string }{
		"unknown envelope field": {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a"},"spec":{"image":"x"},"status":{}}`, "status"},
		"unknown metadata field": {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a","uid":"1"},"spec":{"image":"x"}}`, "metadata.uid"},
		"unknown spec field":     {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a"},"spec":{"image":"x","hostNetwork":true}}`, "spec.hostNetwork"},
		"spec check":             {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a"},"spec":{}}`, "spec.image"},
		"no spec":                {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a"}}`, "spec"},
		"bad name":               {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"A_b"},"spec":{"image":"x"}}`, "metadata.name"},
		"sys namespace":          {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a","namespace":"sys-core"},"spec":{"image":"x"}}`, "metadata.namespace"},
		"ext namespace":          {`{"apiVersion":"platform.test/v1","kind":"Service","metadata":{"name":"a","namespace":"ext-p"},"spec":{"image":"x"}}`, "metadata.namespace"},
		"bad apiVersion":         {`{"apiVersion":"v1","kind":"Service","metadata":{"name":"a"},"spec":{"image":"x"}}`, "apiVersion"},
		"no kind":                {`{"apiVersion":"platform.test/v1","metadata":{"name":"a"},"spec":{"image":"x"}}`, "kind"},
		"empty":                  {"  ", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := f.reg.Parse([]byte(c.doc))
			var iv *orchestration.InputValidationError
			if !errors.As(err, &iv) {
				t.Fatalf("want InputValidationError, got %v", err)
			}
			if iv.Field != c.field {
				t.Fatalf("field %q, want %q (%v)", iv.Field, c.field, err)
			}
		})
	}
}

func TestParseYAMLAndDefaults(t *testing.T) {
	f := newFixture(t)
	doc, k, err := f.reg.Parse([]byte("apiVersion: platform.test/v1\nkind: Service\nmetadata:\n  name: web\nspec:\n  image: reg/web@sha256:00\n"))
	if err != nil {
		t.Fatal(err)
	}
	if k.Name() != "Service" || doc.Metadata.Namespace != DefaultNamespace || doc.Ref().FullName() != "web.default" {
		t.Fatalf("parsed %+v", doc)
	}
	if _, _, err := f.reg.Parse([]byte("apiVersion: platform.test/v1\nkind: Service\nmetadata:\n  name: web\nspec:\n  image: x\n  bogus: 1\n")); err == nil {
		t.Fatal("YAML unknown field accepted")
	}
}

func TestSignatureRefusals(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	good := f.sign("t1", svc("a", "x"))
	cases := map[string]func() *provenance.Envelope{
		"nil":           func() *provenance.Envelope { return nil },
		"no signatures": func() *provenance.Envelope { e := *good; e.Signatures = nil; return &e },
		"tampered payload": func() *provenance.Envelope {
			e := *good
			e.Payload = []byte(svc("a", "evil"))
			return &e
		},
		"scheme swapped": func() *provenance.Envelope {
			e := *good
			e.PayloadType = PayloadType(SchemeECDSAP384SHA384)
			return &e
		},
		"no scheme": func() *provenance.Envelope { e := *good; e.PayloadType = PayloadTypeBase; return &e },
		"other tenant's key": func() *provenance.Envelope {
			return f.sign("t2", svc("a", "x"))
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{mk()}, false)
			if !errors.Is(err, ErrSignature) {
				t.Fatalf("want ErrSignature, got %v", err)
			}
		})
	}
	if got := f.keysOf("t1"); got != "" {
		t.Fatalf("refused documents stored %q", got)
	}
	if _, err := f.ring.Verify(f.ctx, "nobody", good); !errors.Is(err, ErrSignature) {
		t.Fatalf("tenant with no policy: %v", err)
	}
}

func TestSchemeIsNegotiatedByPolicy(t *testing.T) {
	f := newFixture(t)
	_, edKey, err := ed25519.GenerateKey(rand.Reader) // local-keygen-ok: test signer
	if err != nil {
		t.Fatal(err)
	}
	env, err := Sign([]byte(svc("a", "x")), SchemeEd25519, "ed", edKey)
	if err != nil {
		t.Fatal(err)
	}
	if env.PayloadType != PayloadTypeBase+"; scheme=ed25519" {
		t.Fatalf("payload type %q does not carry the scheme", env.PayloadType)
	}
	// The default policy accepts only the default scheme.
	f.ring.SetPolicy("t", TenantPolicy{Keys: map[string]crypto.PublicKey{"ed": edKey.Public()}})
	if _, err := f.ring.Verify(f.ctx, "t", env); !errors.Is(err, ErrSignature) || !strings.Contains(err.Error(), "outside the tenant's policy") {
		t.Fatalf("scheme outside policy: %v", err)
	}
	f.ring.SetPolicy("t", TenantPolicy{Keys: map[string]crypto.PublicKey{"ed": edKey.Public()}, Schemes: []Scheme{SchemeEd25519}})
	if _, err := f.ring.Verify(f.ctx, "t", env); err != nil {
		t.Fatalf("negotiated scheme refused: %v", err)
	}
	// A key that does not match the scheme cannot sign under it.
	if _, err := Sign([]byte(svc("a", "x")), SchemeECDSAP256SHA256, "ed", edKey); !errors.Is(err, ErrSignature) {
		t.Fatalf("mismatched key signed: %v", err)
	}
}

func TestApplyDiffAndPrune(t *testing.T) {
	f := newFixture(t, "t1")
	set := []*provenance.Envelope{f.sign("t1", svc("a", "x")), f.sign("t1", svc("b", "x"))}

	p, err := f.app.Diff(f.ctx, "t1", set, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(p); got != "create:Service/a.default,create:Service/b.default" {
		t.Fatalf("diff %q", got)
	}
	if got := f.keysOf("t1"); got != "" {
		t.Fatalf("diff wrote %q", got)
	}
	if _, err := f.app.Apply(f.ctx, "t1", set, true); err != nil {
		t.Fatal(err)
	}
	// The same set, reformatted, is unchanged.
	same := f.sign("t1", "{ \"spec\": {\"image\":\"x\"}, \"kind\":\"Service\", \"apiVersion\":\"platform.test/v1\", \"metadata\":{\"name\":\"a\",\"namespace\":\"default\"} }")
	p, err = f.app.Apply(f.ctx, "t1", []*provenance.Envelope{same, f.sign("t1", svc("b", "y"))}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(p); got != "unchanged:Service/a.default,update:Service/b.default" {
		t.Fatalf("apply %q", got)
	}
	o, err := f.store.Get(f.ctx, "t1", Ref{APIVersion: builtinAV, Kind: "Service", Namespace: "default", Name: "b"})
	if err != nil || !strings.Contains(string(o.Document), `"image":"y"`) || o.Envelope == nil || o.Writer.Class != ClassDescriptor {
		t.Fatalf("stored %+v %v", o, err)
	}

	// Objects of other writer classes are never pruned.
	for name, class := range map[string]WriterClass{"api1": ClassAPI, "ctl1": ClassController, "seed1": ClassSeed} {
		w := Writer{Class: class}
		if class == ClassController {
			w.Owner = &OwnerRef{Kind: "Service", FullName: "a.default"}
		}
		if err := f.store.Put(f.ctx, "t1", &Object{Ref: Ref{APIVersion: builtinAV, Kind: "Service", Namespace: "default", Name: name}, Writer: w, Document: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	p, err = f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x"))}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(p); got != "unchanged:Service/a.default,prune:Service/b.default" {
		t.Fatalf("prune plan %q", got)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor,Service/api1.default=api,Service/ctl1.default=controller,Service/seed1.default=seed" {
		t.Fatalf("after prune %q", got)
	}

	// Without prune nothing is removed.
	if _, err := f.app.Apply(f.ctx, "t1", nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.keysOf("t1"), "Service/a.default") {
		t.Fatal("apply without prune removed an object")
	}
}

func TestWriterClassConflictRefused(t *testing.T) {
	f := newFixture(t, "t1")
	ref := Ref{APIVersion: builtinAV, Kind: "Service", Namespace: "default", Name: "a"}
	if err := f.store.Put(f.ctx, "t1", &Object{Ref: ref, Writer: Writer{Class: ClassAPI}, Document: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("b", "x")), f.sign("t1", svc("a", "x"))}, false)
	var wc *WriterClassError
	if !errors.As(err, &wc) || wc.Class != ClassAPI || wc.By != ClassDescriptor || wc.Ref != ref {
		t.Fatalf("want WriterClassError, got %v", err)
	}
	// Nothing of the refused set is written, not even the document before it.
	if got := f.keysOf("t1"); got != "Service/a.default=api" {
		t.Fatalf("partly applied: %q", got)
	}
}

func TestAPIClassKindIsNotAppliedAsDescriptor(t *testing.T) {
	f := newFixture(t, "t1")
	if err := f.reg.Register(&TypedKind[widgetSpec]{Version: pluginAV, KindName: "Widget", WriterClass: ClassAPI}); err != nil {
		t.Fatal(err)
	}
	_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", widget("w", 1))}, false)
	if !errors.Is(err, ErrWriterClass) {
		t.Fatalf("want ErrWriterClass, got %v", err)
	}
}

func TestRegisteredKindTakesTheBuiltinPath(t *testing.T) {
	f := newFixture(t, "t1")
	if err := f.reg.Register(pluginKind()); err != nil {
		t.Fatal(err)
	}
	set := []*provenance.Envelope{f.sign("t1", svc("a", "x")), f.sign("t1", widget("w", 1)), f.sign("t1", widget("v", 1))}
	if _, err := f.app.Apply(f.ctx, "t1", set, true); err != nil {
		t.Fatal(err)
	}
	p, err := f.app.Diff(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x")), f.sign("t1", widget("w", 2))}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(p); got != "unchanged:Service/a.default,update:Widget/w.tools,prune:Widget/v.tools" {
		t.Fatalf("diff %q", got)
	}
	// Its schema is closed as a built-in's is.
	bad := fmt.Sprintf(`{"apiVersion":%q,"kind":"Widget","metadata":{"name":"x"},"spec":{"size":1,"color":"red"}}`, pluginAV)
	if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", bad)}, false); !errors.Is(err, orchestration.ErrInvalidInput) {
		t.Fatalf("unknown field of a registered kind: %v", err)
	}
	// Once unregistered, its documents are refused and its objects are not pruned.
	if !f.reg.Unregister(pluginAV, "Widget") {
		t.Fatal("unregister")
	}
	if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", widget("w", 1))}, false); !errors.Is(err, ErrUnregisteredKind) {
		t.Fatalf("unregistered kind: %v", err)
	}
	if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x"))}, true); err != nil {
		t.Fatal(err)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor,Widget/v.tools=descriptor,Widget/w.tools=descriptor" {
		t.Fatalf("after prune %q", got)
	}
}

func TestTenantIsolation(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x"))}, false); err != nil {
		t.Fatal(err)
	}
	// t2's empty set with prune removes nothing of t1's.
	p, err := f.app.Apply(f.ctx, "t2", nil, true)
	if err != nil || len(p.Changes) != 0 {
		t.Fatalf("t2 prune: %v %v", p, err)
	}
	// t2 cannot apply a document t1 signed.
	if _, err := f.app.Apply(f.ctx, "t2", []*provenance.Envelope{f.sign("t1", svc("a", "y"))}, false); !errors.Is(err, ErrSignature) {
		t.Fatalf("cross-tenant signature: %v", err)
	}
	if got := f.keysOf("t1"); got != "Service/a.default=descriptor" {
		t.Fatalf("t1 state %q", got)
	}
	if got := f.keysOf("t2"); got != "" {
		t.Fatalf("t2 state %q", got)
	}
	if _, err := f.app.Apply(f.ctx, "", nil, true); !errors.Is(err, ErrTenant) {
		t.Fatalf("empty tenant: %v", err)
	}
	if _, err := f.store.List(f.ctx, ""); !errors.Is(err, ErrTenant) {
		t.Fatalf("store empty tenant: %v", err)
	}
}

func TestDuplicateInSetRefused(t *testing.T) {
	f := newFixture(t, "t1")
	_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x")), f.sign("t1", svc("a", "y"))}, false)
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("want ErrDuplicate, got %v", err)
	}
}

type failingStore struct{ MemoryStore }

func (s *failingStore) Get(context.Context, string, Ref) (*Object, error) {
	return nil, errors.New("disk on fire")
}

func TestStoreFailureWrapped(t *testing.T) {
	f := newFixture(t, "t1")
	f.app.Store = &failingStore{}
	_, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{f.sign("t1", svc("a", "x"))}, false)
	if !errors.Is(err, ErrStore) || !strings.Contains(err.Error(), "disk on fire") || !strings.Contains(err.Error(), "a.default") {
		t.Fatalf("store failure: %v", err)
	}
	if _, err := (&Applier{}).Apply(f.ctx, "t1", nil, false); err == nil {
		t.Fatal("unconfigured applier applied")
	}
}

func TestRegistryRefusals(t *testing.T) {
	r := &Registry{}
	for name, k := range map[string]Kind{
		"nil":        nil,
		"bad av":     &TypedKind[svcSpec]{Version: "v1", KindName: "X", WriterClass: ClassDescriptor},
		"bad name":   &TypedKind[svcSpec]{Version: builtinAV, KindName: "", WriterClass: ClassDescriptor},
		"controller": &TypedKind[svcSpec]{Version: builtinAV, KindName: "X", WriterClass: ClassController},
	} {
		if err := r.Register(k); !errors.Is(err, ErrRegistry) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := r.Register(builtinKind()); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(builtinKind()); !errors.Is(err, ErrRegistry) {
		t.Fatalf("duplicate: %v", err)
	}
	if got := strings.Join(r.Served(), ","); got != builtinAV+"/Service" {
		t.Fatalf("served %q", got)
	}
}

func TestConcurrentAppliesAreSerialised(t *testing.T) {
	f := newFixture(t, "t1")
	if err := f.reg.Register(pluginKind()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		env := f.sign("t1", svc(fmt.Sprintf("s%d", i), "x"))
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.app.Apply(f.ctx, "t1", []*provenance.Envelope{env}, true); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// Each apply pruned every other: exactly one object is left.
	objs, err := f.store.List(f.ctx, "t1")
	if err != nil || len(objs) != 1 {
		t.Fatalf("left %d objects: %v", len(objs), err)
	}
}
