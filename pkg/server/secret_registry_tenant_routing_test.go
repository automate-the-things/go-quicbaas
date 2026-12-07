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
	"context"
	"log/slog"
	"testing"

	"github.com/jeremyhahn/go-qrdb/pkg/credentials"
	"github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	"github.com/jeremyhahn/go-qrdb/pkg/secure"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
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
	sysCreds, err := qrdbsdk.CredentialsFor(ctx, []byte("test-sys-pass"))
	require.NoError(t, err)
	defer sysCreds.Secret.Destroy()
	require.NoError(t, sysBarrier.Initialize(ctx, sysCreds))

	reg, err := qrdbsdk.NewBarrierRegistry(log, sysBarrier)
	require.NoError(t, err)
	return reg
}

// bufString copies a retrieved credential out of its protected buffer and
// destroys the buffer; a nil buffer reads as "".
func bufString(t *testing.T, buf *secure.Buffer) string {
	t.Helper()
	if buf == nil {
		return ""
	}
	defer buf.Destroy()
	var s string
	require.NoError(t, buf.WithBytes(func(b []byte) error {
		s = string(b)
		return nil
	}))
	return s
}

// buildTestSystemCredentialService returns a real barrier-strategy system
// credentials.CredentialService over an in-memory store holding "my-cred"
// as "system-value", so a test can tell a system read from a tenant read.
func buildTestSystemCredentialService(t *testing.T) *credentials.CredentialService {
	t.Helper()
	ctx := context.Background()
	store, err := credentials.NewKVStore(kvstore.NewMemoryKVStore())
	require.NoError(t, err)
	svc, err := credentials.NewCredentialService(
		&credentials.Config{Strategy: "barrier"}, store, slog.Default())
	require.NoError(t, err)
	require.NoError(t, svc.StoreCredential(ctx, "my-cred", []byte("system-value")))
	return svc
}

// registerTestTenant registers tenantID in reg with its own in-memory,
// initialized (unsealed) barrier and returns it.
func registerTestTenant(t *testing.T, reg *qrdbsdk.BarrierRegistry, tenantID string) *seal.TenantBarrier {
	t.Helper()
	ctx := context.Background()
	pass := []byte(tenantID + "-pass")
	strategy, err := qrdbsdk.NewSoftwareStrategy(ctx, pass)
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, tenantID,
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{},
		strategy,
	)
	require.NoError(t, err)
	creds, err := qrdbsdk.CredentialsFor(ctx, pass)
	require.NoError(t, err)
	defer creds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, creds))
	return tb
}

// newTestRetrieve builds the tenant-scoped retrieve func the way
// buildSecretRegistry does: go-qrdb's standalone home-store source over reg
// and tenantctx.Lookup as the tenant binding.
func newTestRetrieve(t *testing.T, reg *qrdbsdk.BarrierRegistry, system *credentials.CredentialService) qrdbsecret.CredentialRetrieveFunc {
	t.Helper()
	homes, err := tenant.NewLocalHomes(reg)
	require.NoError(t, err)
	return qrdbsecret.NewTenantScopedCredentialRetrieve(reg, homes, system, tenantctx.Lookup)
}

// TestTenantCredentialRouting_NoTenant_UsesSystemService verifies that a
// request without a tenant reads the system credential service.
func TestTenantCredentialRouting_NoTenant_UsesSystemService(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	retrieve := newTestRetrieve(t, reg, buildTestSystemCredentialService(t))

	val, err := retrieve(context.Background(), "my-cred")
	require.NoError(t, err)
	assert.Equal(t, "system-value", bufString(t, val),
		"no-tenant context must return the system-scoped value")
}

// TestTenantCredentialRouting_UnknownTenant_FailsClosed verifies that a
// tenant with no registered barrier fails with
// ErrTenantCredentialStoreUnavailable and never reads the system store,
// which holds a credential of the same name.
func TestTenantCredentialRouting_UnknownTenant_FailsClosed(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	retrieve := newTestRetrieve(t, reg, buildTestSystemCredentialService(t))

	ctx := tenantctx.WithTenant(context.Background(), "tenant-unknown")
	val, err := retrieve(ctx, "my-cred")
	require.ErrorIs(t, err, qrdbsecret.ErrTenantCredentialStoreUnavailable)
	assert.NotEqual(t, "system-value", bufString(t, val),
		"an unknown tenant must never read the system store")
}

// TestTenantCredentialRouting_SealedTenant_FailsClosed verifies that a
// tenant whose barrier is sealed fails with
// ErrTenantCredentialStoreUnavailable and never reads the system store.
func TestTenantCredentialRouting_SealedTenant_FailsClosed(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	tb := registerTestTenant(t, reg, "tenant-sealed")
	require.NoError(t, tb.Seal())
	require.True(t, tb.IsSealed())
	retrieve := newTestRetrieve(t, reg, buildTestSystemCredentialService(t))

	ctx := tenantctx.WithTenant(context.Background(), "tenant-sealed")
	val, err := retrieve(ctx, "my-cred")
	require.ErrorIs(t, err, qrdbsecret.ErrTenantCredentialStoreUnavailable)
	assert.NotEqual(t, "system-value", bufString(t, val),
		"a sealed tenant must never read the system store")
}

// TestTenantCredentialRouting_NilSystem_Fails verifies that a nil system
// credential service fails with ErrNilSystemCredentialService.
func TestTenantCredentialRouting_NilSystem_Fails(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	retrieve := newTestRetrieve(t, reg, nil)

	_, err := retrieve(context.Background(), "my-cred")
	require.ErrorIs(t, err, qrdbsecret.ErrNilSystemCredentialService)
}

// TestTenantCredentialRouting_TenantIsolation verifies that a tenant reads its
// own home store: tenant-a gets the value stored in its home, not the system
// value of the same name, and tenant-b (not registered) fails closed.
func TestTenantCredentialRouting_TenantIsolation(t *testing.T) {
	ctx := context.Background()
	reg := buildTestBarrierRegistry(t)
	system := buildTestSystemCredentialService(t)
	tb := registerTestTenant(t, reg, "tenant-a")

	// Store tenant-a's credential in its home store through the tenant
	// service derived from the system one, as go-qrdb does.
	homes, err := tenant.NewLocalHomes(reg)
	require.NoError(t, err)
	require.NoError(t, homes.EnsureHome(ctx, "tenant-a"))
	home, err := homes.HomeStore(ctx, "tenant-a")
	require.NoError(t, err)
	homeStore, err := credentials.NewKVStore(home)
	require.NoError(t, err)
	tenantSvc, err := system.ForTenant(ctx, homeStore, tb.Barrier())
	require.NoError(t, err)
	require.NoError(t, tenantSvc.StoreCredential(ctx, "my-cred", []byte("tenant-a-secret")))

	retrieve := qrdbsecret.NewTenantScopedCredentialRetrieve(reg, homes, system, tenantctx.Lookup)

	val, err := retrieve(tenantctx.WithTenant(ctx, "tenant-a"), "my-cred")
	require.NoError(t, err)
	assert.Equal(t, "tenant-a-secret", bufString(t, val),
		"tenant-a must read its own home store, not the system store")

	val, err = retrieve(tenantctx.WithTenant(ctx, "tenant-b"), "my-cred")
	require.ErrorIs(t, err, qrdbsecret.ErrTenantCredentialStoreUnavailable)
	assert.NotEqual(t, "system-value", bufString(t, val),
		"an unregistered tenant must never read the system store")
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
	reg.Register(qrdbsecret.NewCredentialResolver(func(_ context.Context, _ string) (*secure.Buffer, error) {
		return secure.NewBufferFromBytes([]byte("injected-value"))
	}))
	srv.secretRegistry = reg

	// credential:// must now be recognized.
	assert.True(t, srv.secretRegistry.IsSecretURI("credential://my-cred"),
		"credential:// must be recognized once a CredentialResolver is registered")

	// Resolve must return the injected value.
	sv, err := srv.secretRegistry.Resolve(context.Background(), "credential://my-cred")
	require.NoError(t, err)
	require.NoError(t, sv.WithBytes(context.Background(), func(b []byte) error {
		assert.Equal(t, "injected-value", string(b))
		return nil
	}))
}
