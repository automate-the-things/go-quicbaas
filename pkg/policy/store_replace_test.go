package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// passEval accepts any object spec; readOnly makes it a ReadOnlyEvaluator.
type passEval struct {
	kind     Kind
	readOnly bool
}

func (p passEval) Kind() Kind                   { return p.kind }
func (passEval) Validate(json.RawMessage) error { return nil }
func (passEval) Evaluate(context.Context, json.RawMessage, any) (Decision, error) {
	return Decision{Allow: true}, nil
}
func (p passEval) ReadOnly() bool { return p.readOnly }

// tenantPeerEval is passEval bound to the document's tenant: like the real
// workload-network evaluator, which this package cannot import, it refuses a
// peer identity under another tenant's /tenant/<other>/ path.
type tenantPeerEval struct{ passEval }

func (tenantPeerEval) ValidateFor(tenant string, spec json.RawMessage) error {
	if strings.Contains(string(spec), "/tenant/") && !strings.Contains(string(spec), "/tenant/"+tenant+"/") {
		return fmt.Errorf("peer identity is not tenant %q's", tenant)
	}
	return nil
}

func (tenantPeerEval) EvaluateFor(context.Context, string, json.RawMessage, any) (Decision, error) {
	return Decision{Allow: true}, nil
}

func storeWith(t *testing.T, evs ...Evaluator) (*Store, *memResolver) {
	t.Helper()
	e, err := NewEngine(keys, evs...)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	r := newMemResolver()
	s, err := NewStore(r, e)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s, r
}

// A stored workload-network document a former validator accepted, with a
// peer identity of another tenant, is refused for serving, but its correctly
// signed next revision replaces it; a wrong revision or a bad signature is
// still refused (#3776).
func TestStorePutReplacesStoredDocumentTheValidatorNowRefuses(t *testing.T) {
	ctx := context.Background()
	s, r := storeWith(t, tenantPeerEval{passEval{kind: KindWorkloadNetwork}})
	foreign := `{"ingress":[{"peers":[{"identity":"spiffe://td.example/tenant/other/svc/w.default"}]}]}`
	old := Document{Kind: KindWorkloadNetwork, Name: "net", Tenant: "acme", Version: 1, Spec: json.RawMessage(foreign)}
	raw, err := json.Marshal(mustSign(t, old))
	if err != nil {
		t.Fatal(err)
	}
	kv, _ := r.Resolve(ctx, "acme")
	if err := kv.Put(ctx, "policy/workload-network/net", raw); err != nil {
		t.Fatalf("raw Put: %v", err)
	}
	if _, err := s.Get(ctx, "acme", KindWorkloadNetwork, "net"); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("Get of the foreign-peer document: err = %v, want ErrInvalidSpec", err)
	}

	fixed := old
	fixed.Spec = json.RawMessage(`{"ingress":[{"peers":[{"identity":"spiffe://td.example/tenant/acme/svc/w.default"}]}]}`)
	skip := fixed
	skip.Version = 3
	if err := s.Put(ctx, "acme", mustSign(t, skip)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("a revision that skips one: err = %v, want ErrStaleVersion", err)
	}
	fixed.Version = 2
	if err := s.Put(ctx, "acme", mustSign(t, fixed)); err != nil {
		t.Fatalf("Put of the corrected next revision: %v", err)
	}
	l, err := s.Get(ctx, "acme", KindWorkloadNetwork, "net")
	if err != nil {
		t.Fatalf("Get after the correction: %v", err)
	}
	if l.Document().Version != 2 {
		t.Fatalf("stored version = %d, want 2", l.Document().Version)
	}

	// A stored envelope whose signature does not verify still holds.
	bad := mustSign(t, old)
	bad.Signature = append([]byte(nil), bad.Signature...)
	bad.Signature[0] ^= 0xff
	raw, _ = json.Marshal(bad)
	if err := kv.Put(ctx, "policy/workload-network/net", raw); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "acme", mustSign(t, fixed)); err == nil {
		t.Fatal("a stored envelope with a bad signature was replaced")
	}
}

// A read-only kind verifies and serves what is stored but refuses every new
// write, so a client cannot create one (#3776).
func TestStorePutRefusesReadOnlyKind(t *testing.T) {
	ctx := context.Background()
	s, r := storeWith(t, passEval{kind: KindAdmission, readOnly: true}, passEval{kind: KindIntake})
	d := Document{Kind: KindAdmission, Name: "p", Tenant: "acme", Version: 1, Spec: json.RawMessage(`{"intake":"open"}`)}
	if err := s.Put(ctx, "acme", mustSign(t, d)); !errors.Is(err, ErrReadOnlyKind) || !errors.Is(err, ErrInvalidDoc) {
		t.Fatalf("Put under a read-only kind: err = %v, want ErrReadOnlyKind", err)
	}
	kv, _ := r.Resolve(ctx, "acme")
	if raw, _ := kv.Get(ctx, "policy/admission/p"); raw != nil {
		t.Fatal("a refused read-only write was stored")
	}
	raw, err := json.Marshal(mustSign(t, d))
	if err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, "policy/admission/p", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "acme", KindAdmission, "p"); err != nil {
		t.Fatalf("Get of a stored document under a read-only kind: %v", err)
	}
	d.Kind = KindIntake
	if err := s.Put(ctx, "acme", mustSign(t, d)); err != nil {
		t.Fatalf("Put under the kind's replacement: %v", err)
	}
}
