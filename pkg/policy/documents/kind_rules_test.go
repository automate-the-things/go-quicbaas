package documents

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

const (
	kindPlain       policy.Kind = "test-plain"
	kindOwned       policy.Kind = "test-owned"
	kindSystem      policy.Kind = "test-system"
	kindOwnedSystem policy.Kind = "test-owned-system"

	testOwner = "grant-writer"
)

// plainKind accepts any object spec and states no rule.
type plainKind struct{ kind policy.Kind }

func (p plainKind) Kind() policy.Kind              { return p.kind }
func (plainKind) Validate(_ json.RawMessage) error { return nil }
func (plainKind) Evaluate(context.Context, json.RawMessage, any) (policy.Decision, error) {
	return policy.Decision{Allow: true}, nil
}

type ownedKind struct{ plainKind }

func (ownedKind) Owner() string { return testOwner }

type systemKind struct{ plainKind }

func (systemKind) SystemOnly() bool { return true }

type ownedSystemKind struct{ ownedKind }

func (ownedSystemKind) SystemOnly() bool { return true }

// countingSigner counts the signatures the service asks for.
type countingSigner struct {
	hmacKeys
	calls int
}

func (c *countingSigner) Sign(ctx context.Context, tenant string, payload []byte) (string, []byte, error) {
	c.calls++
	return c.hmacKeys.Sign(ctx, tenant, payload)
}

// rulesFixture is a service over an engine whose kinds state rules.
type rulesFixture struct {
	svc    *Service
	store  *policy.Store
	res    *memResolver
	keys   *fakeKeys
	signer *countingSigner
}

func newRulesFixture(t *testing.T) *rulesFixture {
	t.Helper()
	ring := hmacKeys{qrdbsdk.SystemTenantID: []byte("system-policy-key-0123456789abcd")}
	for tenant, key := range testKeys {
		ring[tenant] = key
	}
	e, err := policy.NewEngine(ring,
		plainKind{kindPlain},
		ownedKind{plainKind{kindOwned}},
		systemKind{plainKind{kindSystem}},
		ownedSystemKind{ownedKind{plainKind{kindOwnedSystem}}},
	)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	f := &rulesFixture{
		res:    &memResolver{stores: map[string]qrdbsdk.KVStore{}},
		keys:   &fakeKeys{},
		signer: &countingSigner{hmacKeys: ring},
	}
	if f.store, err = policy.NewStore(f.res, e); err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if f.svc, err = New(f.store, f.signer, f.keys); err != nil {
		t.Fatalf("New: %v", err)
	}
	return f
}

func ruleDoc(kind policy.Kind, name string) policy.Document {
	return policy.Document{Kind: kind, Name: name, Version: 1, Spec: json.RawMessage(`{"a":1}`)}
}

// refused runs put and asserts that it answers want, makes no key, signs
// nothing and leaves tenant's store as it was.
func (f *rulesFixture) refused(t *testing.T, tenant string, want error, put func() (policy.SignedDocument, error)) {
	t.Helper()
	before := f.stored(t, tenant)
	keyCalls, signCalls := len(f.keys.calls), f.signer.calls
	sd, err := put()
	if !errors.Is(err, want) {
		t.Fatalf("put = %v, want %v", err, want)
	}
	if errors.Is(err, policy.ErrInvalidDoc) {
		t.Errorf("refusal %v reads as an invalid document", err)
	}
	if sd.KeyID != "" || len(sd.Signature) != 0 {
		t.Errorf("a refused put returned %+v", sd)
	}
	if n := len(f.keys.calls); n != keyCalls {
		t.Errorf("EnsureKey calls = %d, want %d", n, keyCalls)
	}
	if f.signer.calls != signCalls {
		t.Errorf("Sign calls = %d, want %d", f.signer.calls, signCalls)
	}
	after := f.stored(t, tenant)
	if len(after) != len(before) {
		t.Errorf("stored keys = %d, want %d", len(after), len(before))
	}
	for key, value := range before {
		if after[key] != value {
			t.Errorf("a refused put changed %q", key)
		}
	}
}

// stored returns every record of tenant's store.
func (f *rulesFixture) stored(t *testing.T, tenant string) map[string]string {
	t.Helper()
	kv, err := f.res.Resolve(context.Background(), tenant)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	out := map[string]string{}
	if err := kv.Scan(context.Background(), "", func(key string, value []byte) error {
		out[key] = string(value)
		return nil
	}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return out
}

// seed stores a signed document past the service.
func (f *rulesFixture) seed(t *testing.T, tenant string, doc policy.Document) {
	t.Helper()
	doc.Tenant = tenant
	sd, err := policy.Sign(context.Background(), f.signer.hmacKeys, doc)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := f.store.Put(context.Background(), tenant, sd); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// read asserts that tenant's document is served and evaluated as any other.
func (f *rulesFixture) read(t *testing.T, tenant string, kind policy.Kind, name string) {
	t.Helper()
	got, err := f.svc.Get(context.Background(), tenant, kind, name)
	if err != nil || got.Kind != kind || got.Name != name || got.Tenant != tenant || got.Version != 1 || string(got.Spec) != `{"a":1}` {
		t.Errorf("Get = %+v, %v; want the stored version 1", got, err)
	}
	if d, err := f.svc.Evaluate(context.Background(), tenant, kind, name, nil); err != nil || !d.Allow {
		t.Errorf("Evaluate = %+v, %v; want allow", d, err)
	}
}

func TestPut_OwnedKindRefused(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		tenant string
		kind   policy.Kind
	}{
		{"acme", kindOwned},
		{qrdbsdk.SystemTenantID, kindOwned},
		{qrdbsdk.SystemTenantID, kindOwnedSystem},
	} {
		t.Run(tc.tenant+"/"+string(tc.kind), func(t *testing.T) {
			f := newRulesFixture(t)
			f.seed(t, tc.tenant, ruleDoc(tc.kind, "held"))
			next := ruleDoc(tc.kind, "held")
			next.Version = 2
			for _, doc := range []policy.Document{ruleDoc(tc.kind, "new"), next} {
				f.refused(t, tc.tenant, policy.ErrOwnedKind, func() (policy.SignedDocument, error) {
					return f.svc.Put(ctx, tc.tenant, doc)
				})
			}
			f.read(t, tc.tenant, tc.kind, "held")
		})
	}
}

func TestPutOwned_OtherOwnerRefused(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		owner string
		kind  policy.Kind
	}{
		"other owner":              {"somebody-else", kindOwned},
		"owner in another case":    {"Grant-Writer", kindOwned},
		"empty owner":              {"", kindOwned},
		"kind nobody owns":         {testOwner, kindPlain},
		"empty owner, plain kind":  {"", kindPlain},
		"system kind nobody owns":  {testOwner, kindSystem},
		"other owner, system kind": {"somebody-else", kindOwnedSystem},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRulesFixture(t)
			f.seed(t, qrdbsdk.SystemTenantID, ruleDoc(tc.kind, "held"))
			f.refused(t, qrdbsdk.SystemTenantID, policy.ErrOwnedKind, func() (policy.SignedDocument, error) {
				return f.svc.PutOwned(ctx, tc.owner, qrdbsdk.SystemTenantID, ruleDoc(tc.kind, "new"))
			})
			f.read(t, qrdbsdk.SystemTenantID, tc.kind, "held")
		})
	}
}

func TestPut_SystemKindOutsideTheSystemTenantRefused(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		kind policy.Kind
		put  func(f *rulesFixture, doc policy.Document) (policy.SignedDocument, error)
	}{
		"Put": {kindSystem, func(f *rulesFixture, doc policy.Document) (policy.SignedDocument, error) {
			return f.svc.Put(ctx, "acme", doc)
		}},
		"PutOwned": {kindOwnedSystem, func(f *rulesFixture, doc policy.Document) (policy.SignedDocument, error) {
			return f.svc.PutOwned(ctx, testOwner, "acme", doc)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRulesFixture(t)
			f.seed(t, "acme", ruleDoc(tc.kind, "held"))
			f.refused(t, "acme", policy.ErrSystemKind, func() (policy.SignedDocument, error) {
				return tc.put(f, ruleDoc(tc.kind, "new"))
			})
			f.read(t, "acme", tc.kind, "held")
		})
	}
}

// The writer each rule names does write, and the document is then read.
func TestPut_TheWriterTheRuleNames(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		owner, tenant string
		kind          policy.Kind
	}{
		"plain kind":              {"", "acme", kindPlain},
		"owned kind":              {testOwner, "acme", kindOwned},
		"system kind":             {"", qrdbsdk.SystemTenantID, kindSystem},
		"owned system kind":       {testOwner, qrdbsdk.SystemTenantID, kindOwnedSystem},
		"plain kind, system":      {"", qrdbsdk.SystemTenantID, kindPlain},
		"owned kind, system held": {testOwner, qrdbsdk.SystemTenantID, kindOwned},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRulesFixture(t)
			var err error
			if tc.owner == "" {
				_, err = f.svc.Put(ctx, tc.tenant, ruleDoc(tc.kind, "doc"))
			} else {
				_, err = f.svc.PutOwned(ctx, tc.owner, tc.tenant, ruleDoc(tc.kind, "doc"))
			}
			if err != nil {
				t.Fatalf("put: %v", err)
			}
			f.read(t, tc.tenant, tc.kind, "doc")
		})
	}
}

// The tenant and the spec are checked before the kind's rules, and a kind
// that is not registered keeps its own error.
func TestPut_OrderOfTheChecks(t *testing.T) {
	ctx := context.Background()
	foreign := ruleDoc(kindOwned, "x")
	foreign.Tenant = "other"
	nullSpec := ruleDoc(kindOwned, "x")
	nullSpec.Spec = json.RawMessage(`null`)
	for name, tc := range map[string]struct {
		tenant string
		doc    policy.Document
		want   error
	}{
		"no tenant":             {"", ruleDoc(kindOwned, "x"), policy.ErrTenantRequired},
		"other tenant":          {"acme", foreign, policy.ErrWrongTenant},
		"null spec":             {"acme", nullSpec, policy.ErrInvalidDoc},
		"unknown kind":          {"acme", ruleDoc("absent", "x"), policy.ErrUnknownKind},
		"iam kind":              {"acme", ruleDoc("iam", "x"), policy.ErrIAMKind},
		"no kind":               {"acme", ruleDoc("", "x"), policy.ErrInvalidDoc},
		"unknown kind, no name": {"acme", ruleDoc("absent", ""), policy.ErrInvalidDoc},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRulesFixture(t)
			if _, err := f.svc.Put(ctx, tc.tenant, tc.doc); !errors.Is(err, tc.want) {
				t.Errorf("Put err = %v, want %v", err, tc.want)
			}
			if _, err := f.svc.PutOwned(ctx, testOwner, tc.tenant, tc.doc); !errors.Is(err, tc.want) {
				t.Errorf("PutOwned err = %v, want %v", err, tc.want)
			}
			if len(f.keys.calls) != 0 || f.signer.calls != 0 {
				t.Errorf("a refused put made %d keys and %d signatures", len(f.keys.calls), f.signer.calls)
			}
		})
	}
}
