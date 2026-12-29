package documents

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/workloadnetwork"
)

type memResolver struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
}

func (r *memResolver) Resolve(_ context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.stores[tenantID]
	if !ok {
		s = qrdbsdk.NewMemoryKVStore()
		r.stores[tenantID] = s
	}
	return s, nil
}

var errNoKey = errors.New("test: no key")

// hmacKeys is a fake Signer and Verifier keyed per tenant.
type hmacKeys map[string][]byte

func (k hmacKeys) Sign(_ context.Context, tenant string, payload []byte) (string, []byte, error) {
	key, ok := k[tenant]
	if !ok {
		return "", nil, errNoKey
	}
	m := hmac.New(sha256.New, key)
	m.Write(payload)
	return tenant + "/policy", m.Sum(nil), nil
}

func (k hmacKeys) Verify(ctx context.Context, tenant, keyID string, payload, sig []byte) error {
	if keyID != tenant+"/policy" {
		return errNoKey
	}
	_, want, err := k.Sign(ctx, tenant, payload)
	if err != nil {
		return err
	}
	if !hmac.Equal(want, sig) {
		return errors.New("test: mismatch")
	}
	return nil
}

type fakeKeys struct {
	err   error
	calls []string
}

func (f *fakeKeys) EnsureKey(_ context.Context, tenant string) error {
	f.calls = append(f.calls, tenant)
	return f.err
}

// testKeys are 32 bytes each: an HMAC key under 14 bytes (112 bits) panics
// under GODEBUG=fips140=only, and the scoped FIPS gate runs this package.
var testKeys = hmacKeys{"acme": []byte("acme-policy-key-0123456789abcdef"), "other": []byte("other-policy-key-0123456789abcde")}

func newService(t *testing.T, keys KeyProvisioner) *Service {
	t.Helper()
	e, err := kinds.NewRegistry().NewEngine(testKeys)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st, err := policy.NewStore(&memResolver{stores: map[string]qrdbsdk.KVStore{}}, e)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	svc, err := New(st, testKeys, keys)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func sandboxDoc(version uint64) policy.Document {
	return policy.Document{Kind: policy.KindSandbox, Name: "default", Version: version, Spec: json.RawMessage(`{"policy":"required"}`)}
}

func TestNewRefusesNil(t *testing.T) {
	e, err := kinds.NewRegistry().NewEngine(testKeys)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	st, err := policy.NewStore(&memResolver{stores: map[string]qrdbsdk.KVStore{}}, e)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cases := []struct {
		name   string
		store  *policy.Store
		signer policy.Signer
		keys   KeyProvisioner
		want   error
	}{
		{"no store", nil, testKeys, &fakeKeys{}, ErrNoStore},
		{"no signer", st, nil, &fakeKeys{}, ErrNoSigner},
		{"no keys", st, testKeys, nil, ErrNoKeys},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, err := New(tc.store, tc.signer, tc.keys)
			if !errors.Is(err, tc.want) || svc != nil {
				t.Fatalf("New = %v, %v; want nil, %v", svc, err, tc.want)
			}
		})
	}
}

func TestPutThenGetRoundTrip(t *testing.T) {
	keys := &fakeKeys{}
	svc := newService(t, keys)
	ctx := context.Background()
	sd, err := svc.Put(ctx, "acme", sandboxDoc(1))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if sd.KeyID != "acme/policy" || sd.Document.Tenant != "acme" || len(sd.Signature) == 0 {
		t.Fatalf("Put returned %+v", sd)
	}
	if len(keys.calls) != 1 || keys.calls[0] != "acme" {
		t.Fatalf("EnsureKey calls = %v, want [acme]", keys.calls)
	}
	got, err := svc.Get(ctx, "acme", policy.KindSandbox, "default")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Tenant != "acme" || got.Version != 1 || got.Kind != policy.KindSandbox || got.Name != "default" {
		t.Fatalf("Get = %+v", got)
	}
	var spec bytes.Buffer
	if err := json.Compact(&spec, got.Spec); err != nil || spec.String() != `{"policy":"required"}` {
		t.Fatalf("Get spec = %s (%v)", got.Spec, err)
	}
	if _, err := svc.Get(ctx, "other", policy.KindSandbox, "default"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("other tenant Get = %v, want ErrNotFound", err)
	}
}

// A spec whose top level is not a JSON object is refused before a key is
// provisioned or anything is signed: a kind that decodes null to
// its zero value would otherwise have it signed as that policy.
func TestPutRefusesNonObjectSpecBeforeKeys(t *testing.T) {
	for _, spec := range []string{``, `null`, ` null `, `[]`, `5`, `"open"`, `{`} {
		t.Run(spec, func(t *testing.T) {
			keys := &fakeKeys{}
			svc := newService(t, keys)
			d := policy.Document{Kind: policy.KindSandbox, Name: "cap", Version: 1, Spec: json.RawMessage(spec)}
			if _, err := svc.Put(context.Background(), "acme", d); !errors.Is(err, policy.ErrInvalidDoc) {
				t.Fatalf("Put spec %q = %v, want ErrInvalidDoc", spec, err)
			}
			if len(keys.calls) != 0 {
				t.Fatalf("EnsureKey called %v for a refused spec", keys.calls)
			}
			if _, err := svc.Get(context.Background(), "acme", policy.KindSandbox, "cap"); !errors.Is(err, policy.ErrNotFound) {
				t.Fatalf("Get after a refused Put = %v, want ErrNotFound", err)
			}
		})
	}
}

// TestWorkloadNetworkPresenceAndTenantThroughTheService pins, through the
// document service, that a workload-network spec whose optional fields are
// present but null, empty or zero is refused and nothing is stored, and that
// a stored document decides only for units of its own tenant.
func TestWorkloadNetworkPresenceAndTenantThroughTheService(t *testing.T) {
	ctx := context.Background()
	svc := newService(t, &fakeKeys{})
	for name, spec := range map[string]string{
		"null ports":       `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":null}]}`,
		"null matchLabels": `{"selector":{"matchLabels":null}}`,
		"endPort zero":     `{"selector":{},"egress":[{"peers":[{"cidr":"10.0.0.0/8"}],"ports":[{"port":80,"endPort":0}]}]}`,
	} {
		d := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "net", Version: 1, Spec: json.RawMessage(spec)}
		if _, err := svc.Put(ctx, "acme", d); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Fatalf("%s: Put = %v, want ErrInvalidSpec", name, err)
		}
		if _, err := svc.Get(ctx, "acme", policy.KindWorkloadNetwork, "net"); !errors.Is(err, policy.ErrNotFound) {
			t.Fatalf("%s: Get after a refused Put = %v, want ErrNotFound", name, err)
		}
	}
	spec := `{"selector":{"matchLabels":{"app":"api"}},"ingress":[{"peers":[{"selector":{"matchLabels":{"app":"web"}}}],"ports":[{"port":8443}]}]}`
	d := policy.Document{Kind: policy.KindWorkloadNetwork, Name: "net", Version: 1, Spec: json.RawMessage(spec)}
	if _, err := svc.Put(ctx, "acme", d); err != nil {
		t.Fatalf("Put: %v", err)
	}
	api := workloadnetwork.Unit{Tenant: "acme", Labels: map[string]string{"app": "api"}}
	web := workloadnetwork.Unit{Tenant: "acme", Labels: map[string]string{"app": "web"}}
	foreignWeb := web
	foreignWeb.Tenant = "globex"
	got, err := svc.Evaluate(ctx, "acme", policy.KindWorkloadNetwork, "net", workloadnetwork.Flow{Direction: workloadnetwork.Ingress, Unit: api, Peer: web, Port: 8443})
	if err != nil || !got.Allow {
		t.Fatalf("same-tenant flow = %+v, %v; want allow", got, err)
	}
	got, err = svc.Evaluate(ctx, "acme", policy.KindWorkloadNetwork, "net", workloadnetwork.Flow{Direction: workloadnetwork.Ingress, Unit: api, Peer: foreignWeb, Port: 8443})
	if err != nil || got.Allow {
		t.Fatalf("cross-tenant flow = %+v, %v; want deny", got, err)
	}
}

func TestPutAndGetRefusals(t *testing.T) {
	errEnsure := errors.New("test: ensure key failed")
	cases := []struct {
		name    string
		tenant  string
		doc     policy.Document
		keysErr error
		seed    *policy.Document
		want    error
	}{
		{name: "wrong tenant", tenant: "acme", doc: func() policy.Document { d := sandboxDoc(1); d.Tenant = "other"; return d }(), want: policy.ErrWrongTenant},
		{name: "tenant required", tenant: "", doc: sandboxDoc(1), want: policy.ErrTenantRequired},
		{name: "iam kind", tenant: "acme", doc: policy.Document{Kind: "iam", Name: "x", Version: 1, Spec: json.RawMessage(`{}`)}, want: policy.ErrIAMKind},
		{name: "unknown kind", tenant: "acme", doc: policy.Document{Kind: "no-such-kind", Name: "x", Version: 1, Spec: json.RawMessage(`{}`)}, want: policy.ErrUnknownKind},
		{name: "invalid spec", tenant: "acme", doc: policy.Document{Kind: policy.KindSandbox, Name: "x", Version: 1, Spec: json.RawMessage(`{"bogus":1}`)}, want: policy.ErrInvalidSpec},
		{name: "stale version", tenant: "acme", doc: sandboxDoc(1), seed: func() *policy.Document { d := sandboxDoc(2); return &d }(), want: policy.ErrStaleVersion},
		{name: "ensure key error unchanged", tenant: "acme", doc: sandboxDoc(1), keysErr: errEnsure, want: errEnsure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys := &fakeKeys{}
			svc := newService(t, keys)
			ctx := context.Background()
			if tc.seed != nil {
				if _, err := svc.Put(ctx, tc.tenant, *tc.seed); err != nil {
					t.Fatalf("seed Put: %v", err)
				}
			}
			keys.err = tc.keysErr
			_, err := svc.Put(ctx, tc.tenant, tc.doc)
			if tc.keysErr != nil {
				if err != tc.keysErr {
					t.Fatalf("Put = %v, want the EnsureKey error unchanged", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Put = %v, want %v", err, tc.want)
			}
			if tc.seed == nil && tc.tenant != "" {
				if _, gerr := svc.Get(ctx, tc.tenant, tc.doc.Kind, tc.doc.Name); gerr == nil {
					t.Fatalf("refused Put stored a document")
				}
			}
		})
	}
}

func TestGetRefusals(t *testing.T) {
	svc := newService(t, &fakeKeys{})
	cases := []struct {
		name   string
		tenant string
		kind   policy.Kind
		want   error
	}{
		{"not found", "acme", policy.KindSandbox, policy.ErrNotFound},
		{"tenant required", "", policy.KindSandbox, policy.ErrTenantRequired},
		{"iam kind", "acme", "iam", policy.ErrIAMKind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Get(context.Background(), tc.tenant, tc.kind, "default"); !errors.Is(err, tc.want) {
				t.Fatalf("Get = %v, want %v", err, tc.want)
			}
		})
	}
}
