// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package tenantpolicy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/kinds"
)

// memResolver gives each tenant its own in-memory go-qrdb KV store; err, when
// set, is every Resolve's answer.
type memResolver struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
	calls  int
	err    error
}

func newMemResolver() *memResolver {
	return &memResolver{stores: make(map[string]qrdbsdk.KVStore)}
}

func (r *memResolver) Resolve(_ context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	s, ok := r.stores[tenantID]
	if !ok {
		s = qrdbsdk.NewMemoryKVStore()
		r.stores[tenantID] = s
	}
	return s, nil
}

// hmacKey stands in for go-xkms: one key for every tenant.
type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, _ := k.Sign(ctx, tenant, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

var testKey = hmacKey("tenantpolicy-test-key")

func newProvider(t *testing.T) (*Provider, *policy.Store, *memResolver) {
	t.Helper()
	engine, err := kinds.New(testKey)
	if err != nil {
		t.Fatalf("kinds.New: %v", err)
	}
	r := newMemResolver()
	store, err := policy.NewStore(r, engine)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p, err := New(store)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p, store, r
}

func putSigned(t *testing.T, store *policy.Store, kind policy.Kind, spec string) {
	t.Helper()
	ctx := context.Background()
	sd, err := policy.Sign(ctx, testKey, policy.Document{
		Kind: kind, Name: DocumentName, Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatalf("Sign %s: %v", kind, err)
	}
	if err := store.Put(ctx, "acme", sd); err != nil {
		t.Fatalf("Put %s: %v", kind, err)
	}
}

func TestNewRefusesNilStore(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrNoStore) {
		t.Fatalf("New(nil) error = %v, want ErrNoStore", err)
	}
}

// TestUnverifiedProviderRefusesStoredDocument pins the KMS-disabled node: a
// tenant without documents defers to the server policy, and one with a
// stored sandbox or trust document has its lookup refused, so the spawn
// cannot run under a weaker policy than the tenant required.
func TestUnverifiedProviderRefusesStoredDocument(t *testing.T) {
	if _, err := NewUnverified(nil); !errors.Is(err, ErrNoStore) {
		t.Fatalf("NewUnverified(nil) error = %v, want ErrNoStore", err)
	}
	_, store, r := newProvider(t)
	p, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	ctx := context.Background()
	if sp, err := p.LookupSandboxPolicy(ctx, "acme"); sp != nil || err != nil {
		t.Fatalf("LookupSandboxPolicy with none stored = %v, %v; want nil, nil", sp, err)
	}
	if tp, err := p.LookupTrustPolicy(ctx, "acme"); tp != nil || err != nil {
		t.Fatalf("LookupTrustPolicy with none stored = %v, %v; want nil, nil", tp, err)
	}
	putSigned(t, store, policy.KindSandbox, `{"policy":"required"}`)
	putSigned(t, store, policy.KindTrust, `{"policy":"pinned"}`)
	if _, err := p.LookupSandboxPolicy(ctx, "acme"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("LookupSandboxPolicy with one stored error = %v, want ErrUnverifiable", err)
	}
	if _, err := p.LookupTrustPolicy(ctx, "acme"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("LookupTrustPolicy with one stored error = %v, want ErrUnverifiable", err)
	}
	if got := p.TrustPolicy("acme"); got == nil || *got != orchestration.TrustPolicyMeasured {
		t.Fatalf("TrustPolicy = %v, want the strictest", got)
	}
	r.err = errors.New("store down")
	if _, err := p.LookupSandboxPolicy(ctx, "acme"); err == nil {
		t.Fatal("LookupSandboxPolicy on an unreadable store succeeded")
	}
}

func TestLookupAbsentDocumentDefers(t *testing.T) {
	p, _, r := newProvider(t)
	ctx := context.Background()

	if s, err := p.LookupSandboxPolicy(ctx, "acme"); s != nil || err != nil {
		t.Fatalf("LookupSandboxPolicy(acme) = %v, %v; want nil, nil", s, err)
	}
	if tp, err := p.LookupTrustPolicy(ctx, "acme"); tp != nil || err != nil {
		t.Fatalf("LookupTrustPolicy(acme) = %v, %v; want nil, nil", tp, err)
	}

	r.mu.Lock()
	r.calls = 0
	r.mu.Unlock()
	if s, err := p.LookupSandboxPolicy(ctx, ""); s != nil || err != nil {
		t.Fatalf("LookupSandboxPolicy(\"\") = %v, %v; want nil, nil", s, err)
	}
	if tp, err := p.LookupTrustPolicy(ctx, ""); tp != nil || err != nil {
		t.Fatalf("LookupTrustPolicy(\"\") = %v, %v; want nil, nil", tp, err)
	}
	if r.calls != 0 {
		t.Fatalf("resolver called %d times for no tenant, want 0", r.calls)
	}
}

func TestLookupReadsSignedDocuments(t *testing.T) {
	p, store, _ := newProvider(t)
	ctx := context.Background()
	putSigned(t, store, policy.KindTrust, `{"policy":"pinned"}`)
	putSigned(t, store, policy.KindSandbox, `{"policy":"required"}`)

	tp, err := p.LookupTrustPolicy(ctx, "acme")
	if err != nil || tp == nil || *tp != orchestration.TrustPolicyPinned {
		t.Fatalf("LookupTrustPolicy = %v, %v; want pinned", tp, err)
	}
	sp, err := p.LookupSandboxPolicy(ctx, "acme")
	if err != nil || sp == nil || *sp != orchestration.SandboxPolicyRequired {
		t.Fatalf("LookupSandboxPolicy = %v, %v; want required", sp, err)
	}
	if got := p.TrustPolicy("acme"); got == nil || *got != orchestration.TrustPolicyPinned {
		t.Fatalf("TrustPolicy(acme) = %v, want pinned", got)
	}
	if got := p.SandboxPolicy("acme"); got == nil || *got != orchestration.SandboxPolicyRequired {
		t.Fatalf("SandboxPolicy(acme) = %v, want required", got)
	}
}

func TestLookupRefusesUnverifiedDocument(t *testing.T) {
	p, _, r := newProvider(t)
	ctx := context.Background()
	kv, err := r.Resolve(ctx, "acme")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for kind, spec := range map[policy.Kind]string{
		policy.KindTrust:   `{"policy":"opt-in"}`,
		policy.KindSandbox: `{"policy":"opt-in"}`,
	} {
		raw, err := json.Marshal(policy.SignedDocument{
			Document: policy.Document{
				Kind: kind, Name: DocumentName, Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
			},
			KeyID:     "test",
			Signature: []byte("forged"),
		})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if err := kv.Put(ctx, "policy/"+string(kind)+"/"+DocumentName, raw); err != nil {
			t.Fatalf("kv.Put: %v", err)
		}
	}

	if tp, err := p.LookupTrustPolicy(ctx, "acme"); err == nil || tp != nil {
		t.Fatalf("LookupTrustPolicy = %v, %v; want nil and an error", tp, err)
	}
	if sp, err := p.LookupSandboxPolicy(ctx, "acme"); err == nil || sp != nil {
		t.Fatalf("LookupSandboxPolicy = %v, %v; want nil and an error", sp, err)
	}
	if got := p.TrustPolicy("acme"); got == nil || *got != orchestration.TrustPolicyMeasured {
		t.Fatalf("TrustPolicy(acme) = %v, want the strictest, measured", got)
	}
	if got := p.SandboxPolicy("acme"); got == nil || *got != orchestration.SandboxPolicyRequired {
		t.Fatalf("SandboxPolicy(acme) = %v, want the strictest, required", got)
	}
}

// TestDecideSandboxNetworkThroughTheEngine pins the sandbox-network kind's
// caller: the orchestrator's network decision is the engine's evaluation of
// the tenant's signed document, and no document defers to the operator.
func TestDecideSandboxNetworkThroughTheEngine(t *testing.T) {
	p, store, _ := newProvider(t)
	ctx := context.Background()

	if d, err := p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, ""); d != nil || err != nil {
		t.Fatalf("DecideSandboxNetwork with none stored = %v, %v; want nil, nil", d, err)
	}
	if d, err := p.DecideSandboxNetwork(ctx, "", orchestration.SandboxNetworkBridge, ""); d != nil || err != nil {
		t.Fatalf("DecideSandboxNetwork for no tenant = %v, %v; want nil, nil", d, err)
	}

	putSigned(t, store, policy.KindNetwork, `{"networks":["none"]}`)
	d, err := p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkNone, "")
	if err != nil || d == nil || !d.Allow {
		t.Fatalf("DecideSandboxNetwork(none) = %+v, %v; want allow", d, err)
	}
	d, err = p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, "")
	if err != nil || d == nil || d.Allow || d.Reason == "" {
		t.Fatalf("DecideSandboxNetwork(bridge) = %+v, %v; want a deny with a reason", d, err)
	}
	d, err = p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkNone, "host")
	if err != nil || d == nil || d.Allow {
		t.Fatalf("DecideSandboxNetwork(requested host) = %+v, %v; want a deny", d, err)
	}
}

func TestDecideSandboxNetworkRefusesUnverifiedDocument(t *testing.T) {
	_, store, r := newProvider(t)
	unverified, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	ctx := context.Background()
	if d, err := unverified.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, ""); d != nil || err != nil {
		t.Fatalf("unverified DecideSandboxNetwork with none stored = %v, %v; want nil, nil", d, err)
	}
	putSigned(t, store, policy.KindNetwork, `{"networks":["bridge"]}`)
	if d, err := unverified.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, ""); d != nil || !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("unverified DecideSandboxNetwork with one stored = %v, %v; want ErrUnverifiable", d, err)
	}

	p, _, r2 := newProvider(t)
	kv, err := r2.Resolve(ctx, "acme")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	raw, err := json.Marshal(policy.SignedDocument{
		Document: policy.Document{
			Kind: policy.KindNetwork, Name: DocumentName, Tenant: "acme", Version: 1,
			Spec: json.RawMessage(`{"networks":["bridge"]}`),
		},
		KeyID:     "test",
		Signature: []byte("forged"),
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := kv.Put(ctx, "policy/"+string(policy.KindNetwork)+"/"+DocumentName, raw); err != nil {
		t.Fatalf("kv.Put: %v", err)
	}
	if d, err := p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, ""); d != nil || err == nil {
		t.Fatalf("DecideSandboxNetwork on a forged document = %v, %v; want nil and an error", d, err)
	}

	r2.err = errors.New("store unavailable")
	if _, err := p.DecideSandboxNetwork(ctx, "acme", orchestration.SandboxNetworkBridge, ""); !errors.Is(err, r2.err) {
		t.Fatalf("DecideSandboxNetwork error = %v, want the resolver's", err)
	}
}

// TestDecideMountsThroughTheEngine pins the mount kind's caller: the tenant's
// signed document keeps a subset of the daemon's roots, and a mount under a
// root it does not keep is refused.
func TestDecideMountsThroughTheEngine(t *testing.T) {
	p, store, _ := newProvider(t)
	ctx := context.Background()
	kept, dropped := t.TempDir(), t.TempDir()
	for _, dir := range []string{kept, dropped} {
		if err := os.Mkdir(filepath.Join(dir, "data"), 0o700); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
	}
	daemon := &orchestration.MountPolicy{AllowedRoots: []string{kept, dropped}}
	at := func(root string) []orchestration.ContainerMount {
		return []orchestration.ContainerMount{{Source: filepath.Join(root, "data"), Target: "/data"}}
	}

	if d, err := p.DecideMounts(ctx, "acme", daemon, "acme", orchestration.MountFieldExtraMounts, at(dropped)); d != nil || err != nil {
		t.Fatalf("DecideMounts with none stored = %v, %v; want nil, nil", d, err)
	}

	spec, err := json.Marshal(map[string][]string{"allowed_roots": {kept}})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	putSigned(t, store, policy.KindMount, string(spec))
	d, err := p.DecideMounts(ctx, "acme", daemon, "acme", orchestration.MountFieldExtraMounts, at(kept))
	if err != nil || d == nil || !d.Allow {
		t.Fatalf("DecideMounts under the kept root = %+v, %v; want allow", d, err)
	}
	d, err = p.DecideMounts(ctx, "acme", daemon, "acme", orchestration.MountFieldExtraMounts, at(dropped))
	if err != nil || d == nil || d.Allow || d.Reason == "" {
		t.Fatalf("DecideMounts under the dropped root = %+v, %v; want a deny with a reason", d, err)
	}

	r := newMemResolver()
	unverified, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	if d, err := unverified.DecideMounts(ctx, "acme", daemon, "acme", orchestration.MountFieldExtraMounts, at(kept)); d != nil || err != nil {
		t.Fatalf("unverified DecideMounts with none stored = %v, %v; want nil, nil", d, err)
	}
	r.err = errors.New("store unavailable")
	if _, err := unverified.DecideMounts(ctx, "acme", daemon, "acme", orchestration.MountFieldExtraMounts, at(kept)); !errors.Is(err, r.err) {
		t.Fatalf("unverified DecideMounts error = %v, want the resolver's", err)
	}
}

func TestLookupStoreErrorRefuses(t *testing.T) {
	p, _, r := newProvider(t)
	ctx := context.Background()
	sentinel := errors.New("store unavailable")
	r.err = sentinel

	if _, err := p.LookupTrustPolicy(ctx, "acme"); !errors.Is(err, sentinel) {
		t.Fatalf("LookupTrustPolicy error = %v, want the resolver's", err)
	}
	if _, err := p.LookupSandboxPolicy(ctx, "acme"); !errors.Is(err, sentinel) {
		t.Fatalf("LookupSandboxPolicy error = %v, want the resolver's", err)
	}
}

// TestLookupSpendLimits pins the spend kind's caller: a stored document's
// limits are returned only once verified, none stored is no limit, and every
// document that cannot be read or verified is an error.
func TestLookupSpendLimits(t *testing.T) {
	const spec = `{"windows":[{"name":"daily","size":86400000000000,"max_tokens":1000}]}`
	ctx := context.Background()
	p, store, r := newProvider(t)
	unverified, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	for name, lookup := range map[string]*Provider{"verified": p, "unverified": unverified} {
		if limits, err := lookup.LookupSpendLimits(ctx, "acme"); limits != nil || err != nil {
			t.Fatalf("%s LookupSpendLimits with none stored = %v, %v; want nil, nil", name, limits, err)
		}
	}

	putSigned(t, store, policy.KindSpend, spec)
	limits, err := p.LookupSpendLimits(ctx, "acme")
	if err != nil || limits == nil {
		t.Fatalf("LookupSpendLimits = %v, %v; want the signed limits", limits, err)
	}
	if len(limits.Windows) != 1 || limits.Windows[0].Name != "daily" || limits.Windows[0].MaxTokens != 1000 {
		t.Fatalf("LookupSpendLimits = %+v, want the daily window", limits)
	}
	if limits, err := unverified.LookupSpendLimits(ctx, "acme"); limits != nil || !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("unverified LookupSpendLimits = %v, %v; want ErrUnverifiable", limits, err)
	}

	kv, err := r.Resolve(ctx, "acme")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	raw, err := json.Marshal(policy.SignedDocument{
		Document: policy.Document{
			Kind: policy.KindSpend, Name: DocumentName, Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
		},
		KeyID:     "test",
		Signature: []byte("forged"),
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := kv.Put(ctx, "policy/"+string(policy.KindSpend)+"/"+DocumentName, raw); err != nil {
		t.Fatalf("kv.Put: %v", err)
	}
	if limits, err := p.LookupSpendLimits(ctx, "acme"); limits != nil || err == nil {
		t.Fatalf("LookupSpendLimits of a forged document = %v, %v; want nil and an error", limits, err)
	}

	sentinel := errors.New("store unavailable")
	r.err = sentinel
	if _, err := p.LookupSpendLimits(ctx, "acme"); !errors.Is(err, sentinel) {
		t.Fatalf("LookupSpendLimits error = %v, want the resolver's", err)
	}
}

// TestDecideCommandThroughTheEngine pins the lifecycle kind's caller: the
// tenant's signed document keeps a subset of the daemon's allowlist, and a
// command the daemon allows but the document does not is refused.
func TestDecideCommandThroughTheEngine(t *testing.T) {
	p, store, r := newProvider(t)
	ctx := context.Background()
	guard, err := orchestration.NewExecutionGuard([]string{"make test", "make lint"})
	if err != nil {
		t.Fatalf("NewExecutionGuard: %v", err)
	}
	daemon := orchestration.JobLifecyclePolicy{Guard: guard}

	if d, err := p.DecideCommand(ctx, "acme", daemon, "c", "make lint"); d != nil || err != nil {
		t.Fatalf("DecideCommand with none stored = %v, %v; want nil, nil", d, err)
	}
	if d, err := p.DecideCommand(ctx, "", daemon, "c", "make lint"); d != nil || err != nil {
		t.Fatalf("DecideCommand for no tenant = %v, %v; want nil, nil", d, err)
	}

	putSigned(t, store, policy.KindLifecycle, `{"commands":["make test"]}`)
	d, err := p.DecideCommand(ctx, "acme", daemon, "c", "make test")
	if err != nil || d == nil || !d.Allow {
		t.Fatalf("DecideCommand(make test) = %+v, %v; want allow", d, err)
	}
	d, err = p.DecideCommand(ctx, "acme", daemon, "c", "make lint")
	if err != nil || d == nil || d.Allow || d.Reason == "" {
		t.Fatalf("DecideCommand(make lint) = %+v, %v; want a deny with a reason", d, err)
	}

	unverified, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	if d, err := unverified.DecideCommand(ctx, "acme", daemon, "c", "make test"); d != nil || !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("unverified DecideCommand with one stored = %v, %v; want ErrUnverifiable", d, err)
	}

	r.err = errors.New("store unavailable")
	if _, err := p.DecideCommand(ctx, "acme", daemon, "c", "make test"); !errors.Is(err, r.err) {
		t.Fatalf("DecideCommand error = %v, want the resolver's", err)
	}
}

// TestDecideCommunicationThroughTheEngine pins the communication kind's
// caller: the tenant's signed topology decides worker-to-worker messages.
func TestDecideCommunicationThroughTheEngine(t *testing.T) {
	p, store, r := newProvider(t)
	ctx := context.Background()

	if d, err := p.DecideCommunication(ctx, "acme", "worker", "worker", "delegate"); d != nil || err != nil {
		t.Fatalf("DecideCommunication with none stored = %v, %v; want nil, nil", d, err)
	}
	if d, err := p.DecideCommunication(ctx, "", "worker", "worker", "delegate"); d != nil || err != nil {
		t.Fatalf("DecideCommunication for no tenant = %v, %v; want nil, nil", d, err)
	}

	putSigned(t, store, policy.KindCommunication, `{"topology":"hub_and_spoke"}`)
	d, err := p.DecideCommunication(ctx, "acme", "lead", "worker", "assign")
	if err != nil || d == nil || !d.Allow {
		t.Fatalf("DecideCommunication(lead assign) = %+v, %v; want allow", d, err)
	}
	d, err = p.DecideCommunication(ctx, "acme", "worker", "worker", "delegate")
	if err != nil || d == nil || d.Allow || d.Reason == "" {
		t.Fatalf("DecideCommunication(worker delegate) = %+v, %v; want a deny with a reason", d, err)
	}

	unverified, err := NewUnverified(r)
	if err != nil {
		t.Fatalf("NewUnverified: %v", err)
	}
	if d, err := unverified.DecideCommunication(ctx, "acme", "lead", "worker", "assign"); d != nil || !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("unverified DecideCommunication with one stored = %v, %v; want ErrUnverifiable", d, err)
	}

	r.err = errors.New("store unavailable")
	if _, err := p.DecideCommunication(ctx, "acme", "lead", "worker", "assign"); !errors.Is(err, r.err) {
		t.Fatalf("DecideCommunication error = %v, want the resolver's", err)
	}
}
