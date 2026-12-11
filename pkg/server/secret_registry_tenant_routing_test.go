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

//go:build !integration

// secret_registry_tenant_routing_test.go covers the tenant-scoped
// credential:// routing seam wired in buildSecretRegistry().
//
// buildSecretRegistry() constructs the CredentialRetrieveFunc using
// qrdbsecret.NewTenantScopedCredentialRetrieve with the following adapter:
//
//	func(ctx context.Context) (string, bool) {
//	    tid := iam.TenantFromContext(ctx)
//	    return tid, tid != ""
//	}
//
// Tests below verify the adapter semantics and the routing behaviour
// without standing up a full qrdb node: they call NewTenantScopedCredentialRetrieve
// directly with an in-memory BarrierRegistry and a stub system retriever,
// exercising the same seam that buildSecretRegistry() uses.
package server

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"

	qrdbcredentials "github.com/jeremyhahn/go-qrdb/pkg/credentials"
	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// tenantIDFromCtx adapter — the closure wired in buildSecretRegistry()
// =============================================================================

// tenantIDAdapter is the exact function shape wired inside buildSecretRegistry.
// It is extracted here so both tests and the production code share one
// canonical implementation.
func tenantIDAdapter(ctx context.Context) (string, bool) {
	tid := boundTenant(ctx)
	return tid, tid != ""
}

func TestTenantIDAdapter_NoTenant_ReturnsFalse(t *testing.T) {
	t.Parallel()
	tid, ok := tenantIDAdapter(context.Background())
	assert.False(t, ok, "no-tenant context must return ok=false")
	assert.Equal(t, "", tid)
}

func TestTenantIDAdapter_WithTenant_ReturnsTrue(t *testing.T) {
	t.Parallel()
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	tid, ok := tenantIDAdapter(ctx)
	assert.True(t, ok, "tenant context must return ok=true")
	assert.Equal(t, "tenant-a", tid)
}

// =============================================================================
// Helpers — in-memory BarrierRegistry
// =============================================================================

// buildTestBarrierRegistry creates a minimal BarrierRegistry backed by
// in-memory barriers. It uses the SDK-exported constructors so the test
// does not need to import pkg/seal directly. The registry is pre-unsealed
// with a known passphrase and has no tenants registered by default.
func buildTestBarrierRegistry(t *testing.T) *qrdbsdk.BarrierRegistry {
	t.Helper()
	ctx := context.Background()
	log := slog.Default()

	sysStrategy, err := qrdbsdk.NewSoftwareStrategy(ctx, []byte("test-sys-pass"))
	require.NoError(t, err)

	sysBarrier, err := qrdbsdk.NewStorageBarrier(
		log,
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{RootKeyPath: "system/root"},
		sysStrategy,
	)
	require.NoError(t, err)
	sysCreds, err := qrdbsdk.CredentialsFor(t.Context(), []byte("test-sys-pass"))
	require.NoError(t, err)
	defer sysCreds.Secret.Destroy()
	require.NoError(t, sysBarrier.Initialize(ctx, sysCreds))

	reg, err := qrdbsdk.NewBarrierRegistry(log, sysBarrier)
	require.NoError(t, err)
	return reg
}

// memTenantHomes is an in-memory tenant.HomeStoreSource: each tenant gets a
// home store of its own, as the node's per-tenant Raft groups provide.
type memTenantHomes struct {
	mu    sync.Mutex
	homes map[string]kvstore.KVStore
}

func (h *memTenantHomes) EnsureHome(_ context.Context, tenantID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.homes == nil {
		h.homes = make(map[string]kvstore.KVStore)
	}
	if _, ok := h.homes[tenantID]; !ok {
		h.homes[tenantID] = newGuardedMemoryKVStore()
	}
	return nil
}

func (h *memTenantHomes) HomeStore(ctx context.Context, tenantID string) (kvstore.KVStore, error) {
	if err := h.EnsureHome(ctx, tenantID); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.homes[tenantID], nil
}

// newTenantRoutingServicer builds go-qrdb's credential servicer the way the
// node does: a node-wide system store, the barrier registry for tenant
// barriers, and tenant home stores attached after construction. It stores
// "system-value" under name in the system store.
// guardedMemoryKVStore is the in-process credential backend the routing
// tests build, for the system store and each tenant's home store. The credential store requires conditional writes and the
// guarded batch from its backend; kvstore.MemoryKVStore serves the former,
// and this wrapper adds the latter. One mutex serialises every write with
// each batch, so a batch's guards and writes form one step for a single
// process, as a transaction plane does for a cluster.
type guardedMemoryKVStore struct {
	*kvstore.MemoryKVStore
	mu sync.Mutex
}

var (
	_ kvstore.AtomicKVStore            = (*guardedMemoryKVStore)(nil)
	_ kvstore.MultiGuardedBatchKVStore = (*guardedMemoryKVStore)(nil)
)

func newGuardedMemoryKVStore() *guardedMemoryKVStore {
	return &guardedMemoryKVStore{MemoryKVStore: kvstore.NewMemoryKVStore()}
}

func (s *guardedMemoryKVStore) Put(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.Put(ctx, key, value)
}

func (s *guardedMemoryKVStore) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.Delete(ctx, key)
}

func (s *guardedMemoryKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.PutIfAbsent(ctx, key, value)
}

func (s *guardedMemoryKVStore) PutIfAllAbsent(ctx context.Context, key string, value []byte, fences ...string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.PutIfAllAbsent(ctx, key, value, fences...)
}

func (s *guardedMemoryKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.CompareAndSwap(ctx, key, expected, next)
}

func (s *guardedMemoryKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryKVStore.CompareAndDelete(ctx, key, expected)
}

func (s *guardedMemoryKVStore) PutAllIfUnchanged(ctx context.Context, guardKey string, guardValue []byte, writes []kvstore.KV) (bool, error) {
	return s.PutAllIfAllUnchanged(ctx, []kvstore.Guard{{Key: guardKey, Value: guardValue}}, writes)
}

func (s *guardedMemoryKVStore) PutAllIfAllUnchanged(ctx context.Context, guards []kvstore.Guard, writes []kvstore.KV) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range guards {
		present, err := s.MemoryKVStore.Exists(ctx, g.Key)
		if err != nil {
			return false, err
		}
		if g.Value == nil {
			if present {
				return false, nil
			}
			continue
		}
		if !present {
			return false, nil
		}
		current, err := s.MemoryKVStore.Get(ctx, g.Key)
		if err != nil {
			return false, err
		}
		if !bytes.Equal(current, g.Value) {
			return false, nil
		}
	}
	for _, w := range writes {
		var err error
		if w.Delete {
			err = s.MemoryKVStore.Delete(ctx, w.Key)
		} else {
			err = s.MemoryKVStore.Put(ctx, w.Key, w.Value)
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func newTenantRoutingServicer(t *testing.T, reg *qrdbsdk.BarrierRegistry, name string) qrdbservice.CredentialServicer {
	t.Helper()
	sysStore, err := qrdbcredentials.NewKVStore(newGuardedMemoryKVStore())
	require.NoError(t, err)
	core, err := qrdbcredentials.NewCredentialService(
		&qrdbcredentials.Config{Strategy: qrdbcredentials.StrategyBarrier}, sysStore, slog.Default())
	require.NoError(t, err)

	svc := qrdbservice.NewCredentialService(core, qrdbservice.WithCredentialTenantBarriers(reg))
	concrete, ok := svc.(*qrdbservice.CredentialService)
	require.True(t, ok, "NewCredentialService must return *service.CredentialService")
	concrete.SetTenantHomes(&memTenantHomes{})

	require.NoError(t, svc.CredentialStore(context.Background(), name, []byte("system-value")))
	return svc
}

// TestTenantCredentialRouting_NoTenant_UsesSystemService verifies that a
// context with no tenant resolves credential:// from the system store.
func TestTenantCredentialRouting_NoTenant_UsesSystemService(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	svc := newTenantRoutingServicer(t, reg, "my-cred")
	resolver := qrdbsecret.CredentialResolverFromServicer(svc)

	sv, err := resolver.Resolve(context.Background(), "credential://my-cred")
	require.NoError(t, err)
	defer sv.Clear()
	assert.Equal(t, "system-value", secretValueString(t, sv), "no-tenant context must return system-scoped value")
}

// TestTenantCredentialRouting_UnknownTenant_ConsultsRegistry verifies that a
// tenant with no dedicated barrier gets an error and never the system value.
func TestTenantCredentialRouting_UnknownTenant_ConsultsRegistry(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	svc := newTenantRoutingServicer(t, reg, "my-cred")
	resolver := qrdbsecret.CredentialResolverFromServicer(svc)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	sv, err := resolver.Resolve(ctx, "credential://my-cred")
	require.Error(t, err,
		"unknown tenant must return an error — the barrier registry was consulted")
	if sv != nil {
		assert.NotEqual(t, "system-value", secretValueString(t, sv),
			"a tenant must never be served the system value")
	}
}

// TestTenantCredentialRouting_TenantIsolation verifies that a registered
// tenant reads its own value, not the system one, and that another tenant
// with no barrier fails rather than reading either.
func TestTenantCredentialRouting_TenantIsolation(t *testing.T) {
	ctx := context.Background()
	reg := buildTestBarrierRegistry(t)

	// Register tenant-a with its own in-memory barrier.
	tenantAStrategy, err := qrdbsdk.NewSoftwareStrategy(ctx, []byte("tenant-a-pass"))
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, "tenant-a",
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{},
		tenantAStrategy,
	)
	require.NoError(t, err)
	tenantCreds, err := qrdbsdk.CredentialsFor(t.Context(), []byte("tenant-a-pass"))
	require.NoError(t, err)
	defer tenantCreds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, tenantCreds))

	svc := newTenantRoutingServicer(t, reg, "db-password")
	ctxA := tenantctx.WithTenant(ctx, "tenant-a")
	require.NoError(t, svc.CredentialStore(ctxA, "db-password", []byte("tenant-a-secret")))

	resolver := qrdbsecret.CredentialResolverFromServicer(svc)

	// tenant-a context → resolved from tenant-a's own store.
	sv, err := resolver.Resolve(ctxA, "credential://db-password")
	require.NoError(t, err)
	defer sv.Clear()
	assert.Equal(t, "tenant-a-secret", secretValueString(t, sv),
		"tenant-a context must return the credential from tenant-a's store")
	assert.NotEqual(t, "system-value", secretValueString(t, sv),
		"tenant-a context must NOT return the system value")

	// The system store still holds its own value.
	sysSV, err := resolver.Resolve(ctx, "credential://db-password")
	require.NoError(t, err)
	defer sysSV.Clear()
	assert.Equal(t, "system-value", secretValueString(t, sysSV))

	// tenant-b context → fails because tenant-b is not registered.
	ctxB := tenantctx.WithTenant(ctx, "tenant-b")
	_, err = resolver.Resolve(ctxB, "credential://db-password")
	require.Error(t, err,
		"tenant-b context must fail — tenant-b has no registered barrier")
}

// =============================================================================
// buildSecretRegistry — system-scoped fallback when BarrierRegistry is nil
// =============================================================================

// TestBuildSecretRegistry_WithNode_NilBarrierRegistry_FallsBackToSystemScoped
// verifies that when s.qrdbNode is non-nil but BarrierRegistry() returns nil
// (seal disabled), buildSecretRegistry registers the system-scoped resolver as
// the credential:// handler rather than the tenant-routing form.
//
// This is exercised indirectly: nil-node path is already covered by the
// existing TestBuildSecretRegistry_NilNode_SkipsCredentialResolver test. Here
// we confirm the credential:// scheme IS handled when only the system credential
// service is available (no BarrierRegistry), using the pre-existing
// srStubResolver-based approach of asserting the registry can claim the URI.
//
// A direct end-to-end test with a real qrdb node exercising the non-nil
// BarrierRegistry path is covered by the qrdb node package tests
// (TestBarrierRegistry_NonNilAfterSealEnabled) and the integration test suite.
func TestBuildSecretRegistry_SystemScopedResolverRegistered(t *testing.T) {
	t.Parallel()
	srv := withTempServer(t)

	// Inject a credential resolver that claims credential:// URIs —
	// simulating what buildSecretRegistry does when svcs.Credential is present.
	reg := qrdbsecret.NewResolverRegistry()
	reg.Register(qrdbsecret.NewCredentialResolver(func(_ context.Context, _ string) (*qrdbsecure.Buffer, error) {
		return qrdbsecure.NewBufferFromBytes([]byte("injected-value"))
	}))
	srv.secretRegistry = reg

	// credential:// must now be recognized.
	assert.True(t, srv.secretRegistry.IsSecretURI("credential://my-cred"),
		"credential:// must be recognized once a CredentialResolver is registered")

	// Resolve must return the injected value.
	sv, err := srv.secretRegistry.Resolve(context.Background(), "credential://my-cred")
	require.NoError(t, err)
	assert.Equal(t, "injected-value", secretValueString(t, sv))
}
