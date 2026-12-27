package service

import (
	"context"
	stderrors "errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantRoutedDSStore routes every operation to the store of the tenant bound
// to the context, the way the server's tenant-routing store does: a scan with
// no tenant sees only the system store, never a tenant's.
type tenantRoutedDSStore struct {
	mu     sync.Mutex
	stores map[string]interfaces.KVStore
}

var _ interfaces.KVStore = (*tenantRoutedDSStore)(nil)

func newTenantRoutedDSStore() *tenantRoutedDSStore {
	return &tenantRoutedDSStore{stores: make(map[string]interfaces.KVStore)}
}

func (r *tenantRoutedDSStore) storeOf(tenantID string) interfaces.KVStore {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.stores[tenantID]
	if !ok {
		s = newDSStore()
		r.stores[tenantID] = s
	}
	return s
}

func (r *tenantRoutedDSStore) resolve(ctx context.Context) interfaces.KVStore {
	tenantID, _ := tenantctx.Lookup(ctx)
	return r.storeOf(tenantID)
}

// PutIfAbsent routes the guarded create to the tenant's store: a role is
// created only through it.
func (r *tenantRoutedDSStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	creator, ok := r.resolve(ctx).(interface {
		PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("tenantRoutedDSStore: tenant store offers no guarded create")
	}
	return creator.PutIfAbsent(ctx, key, value)
}

// CompareAndSwap routes the swap to the tenant's store, as Put routes a
// write: the lease manager writes renewals and revocations only through a
// swap.
func (r *tenantRoutedDSStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	cas, ok := r.resolve(ctx).(interface {
		CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("tenantRoutedDSStore: tenant store offers no compare-and-swap")
	}
	return cas.CompareAndSwap(ctx, key, expected, next)
}

// CompareAndDelete routes the guarded delete to the tenant's store.
func (r *tenantRoutedDSStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	cad, ok := r.resolve(ctx).(interface {
		CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
	})
	if !ok {
		return false, stderrors.New("tenantRoutedDSStore: tenant store offers no compare-and-delete")
	}
	return cad.CompareAndDelete(ctx, key, expected)
}

func (r *tenantRoutedDSStore) Put(ctx context.Context, key string, value []byte) error {
	return r.resolve(ctx).Put(ctx, key, value)
}

func (r *tenantRoutedDSStore) Get(ctx context.Context, key string) ([]byte, error) {
	return r.resolve(ctx).Get(ctx, key)
}

func (r *tenantRoutedDSStore) Delete(ctx context.Context, key string) error {
	return r.resolve(ctx).Delete(ctx, key)
}

func (r *tenantRoutedDSStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	return r.resolve(ctx).Scan(ctx, prefix, fn)
}

func (r *tenantRoutedDSStore) List(ctx context.Context, prefix string) ([]string, error) {
	return r.resolve(ctx).List(ctx, prefix)
}

func (r *tenantRoutedDSStore) Exists(ctx context.Context, key string) (bool, error) {
	return r.resolve(ctx).Exists(ctx, key)
}

// materialCount is the number of credential values held across all tenants.
func (f *materialStores) materialCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, names := range f.data {
		n += len(names)
	}
	return n
}

// A lease written inside a tenant's store is invisible to a reap with no
// tenant; ReapTenantLeases finds it, and the teardown deletes the material
// and the credential record from that tenant's store.
func TestDynamicSecrets_TenantLeasesReapedPerTenant(t *testing.T) {
	routed := newTenantRoutedDSStore()
	f := newMaterialFixtureOver(t, routed)
	tenantCtx := tenantctx.WithTenant(context.Background(), "tenant-a")
	// Roles are tenant-scoped: the fixture's tenant-less role is not visible
	// to tenant-a, so the role is created inside the tenant.
	_, err := f.svc.CreateRole(tenantCtx, &CreateCredentialRoleRequest{
		Name:          "app-token",
		GeneratorType: credstore.GeneratorType,
		DefaultTTL:    time.Hour,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)
	resp := f.generate(t, tenantCtx, time.Second)
	name := credstore.ReferenceName(resp.Credential.CredentialID)
	require.True(t, f.stores.has("tenant-a", name))

	waitExpired(t, resp.Lease)
	n, _, err := f.leases.ReapExpired(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	require.Zero(t, n, "a reap with no tenant reached a tenant's lease")
	require.True(t, f.stores.has("tenant-a", name))

	n, err = ReapTenantLeases(tenantctx.WithSystem(context.Background()), f.leases, []string{"", "tenant-a", "tenant-b"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, f.stores.has("tenant-a", name), "the expired tenant credential still resolves")

	exists, err := routed.storeOf("tenant-a").Exists(tenantctx.WithSystem(context.Background()), CredentialPrefix+resp.Credential.CredentialID)
	require.NoError(t, err)
	require.False(t, exists, "the credential record outlived its lease")

	_, err = f.leases.Validate(tenantCtx, resp.LeaseID)
	require.True(t, lease.IsLeaseRevoked(err), "lease not revoked: %v", err)
}

// A TTL the lease manager refuses is refused before anything is minted.
func TestDynamicSecrets_TTLOutsideLeaseBoundsMintsNothing(t *testing.T) {
	f := newMaterialFixture(t)
	for _, ttl := range []time.Duration{-time.Minute, 500 * time.Millisecond} {
		_, err := f.svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "app-token", TTL: ttl})
		require.Error(t, err, "ttl %v", ttl)
		require.True(t, quicbaasErrors.Is(err, quicbaasErrors.ErrInvalidInput), "ttl %v: %v", ttl, err)
	}
	require.Zero(t, f.stores.materialCount(), "a refused TTL left material behind")
}

// A lease that cannot be created takes the minted material with it.
func TestDynamicSecrets_LeaseFailureDiscardsMaterial(t *testing.T) {
	kv := newFaultDSStore()
	f := newMaterialFixtureOver(t, kv)
	kv.failWritesUnder(lease.LeasePrefix, stderrors.New("lease store down"))

	_, err := f.svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "app-token", TTL: time.Minute})
	require.Error(t, err)
	require.Zero(t, f.stores.materialCount(), "material outlived the failed lease")
}

// A credential record that cannot be stored takes the material and the lease
// with it.
func TestDynamicSecrets_RecordFailureDiscardsMaterialAndLease(t *testing.T) {
	kv := newFaultDSStore()
	f := newMaterialFixtureOver(t, kv)
	kv.failWritesUnder(CredentialPrefix, stderrors.New("record store down"))

	_, err := f.svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "app-token", TTL: time.Minute})
	require.Error(t, err)
	require.Zero(t, f.stores.materialCount(), "material outlived the failed record")

	leases, err := f.leases.ListLeases(tenantctx.WithSystem(context.Background()), "")
	require.NoError(t, err)
	require.Len(t, leases, 1)
	require.NotNil(t, leases[0].RevokedAt, "the lease of a discarded credential is still active")
}

// When the material cannot be deleted at once, the lease is kept and its
// expiry deletes the material although no credential record exists.
func TestDynamicSecrets_RecordFailureLeaseKeepsCleanupObligation(t *testing.T) {
	kv := newFaultDSStore()
	f := newMaterialFixtureOver(t, kv)
	kv.failWritesUnder(CredentialPrefix, stderrors.New("record store down"))
	f.stores.mu.Lock()
	f.stores.failNextD = 1
	f.stores.mu.Unlock()

	_, err := f.svc.GenerateCredential(tenantctx.WithSystem(context.Background()), &GenerateCredentialRequest{RoleName: "app-token", TTL: time.Second})
	require.Error(t, err)
	require.Equal(t, 1, f.stores.materialCount())

	leases, err := f.leases.ListLeases(tenantctx.WithSystem(context.Background()), "")
	require.NoError(t, err)
	require.Len(t, leases, 1)
	require.Nil(t, leases[0].RevokedAt, "the lease holding the cleanup obligation was revoked")

	waitExpired(t, leases[0])
	n, _, err := f.leases.ReapExpired(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Zero(t, f.stores.materialCount(), "expiry did not discharge the cleanup obligation")
}

// A requested TTL other than the role default is the deadline the response
// and the stored record report: the lease's.
func TestDynamicSecrets_ExpiryFollowsRequestedTTL(t *testing.T) {
	f := newMaterialFixture(t)
	resp := f.generate(t, tenantctx.WithSystem(context.Background()), time.Minute)

	require.Equal(t, resp.Lease.ExpiresAt, resp.Credential.ExpiresAt)
	require.WithinDuration(t, time.Now().Add(time.Minute), resp.Credential.ExpiresAt, 5*time.Second)

	stored, err := f.svc.loadCredential(tenantctx.WithSystem(context.Background()), resp.Credential.CredentialID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.True(t, stored.ExpiresAt.Equal(resp.Lease.ExpiresAt), "stored %v, lease %v", stored.ExpiresAt, resp.Lease.ExpiresAt)
}

// A reaper may take over another node's expiry claim once it is stale, so the
// expire hook can run twice for one lease: the first holder ran it and stopped
// before the lease was marked revoked, and the taker runs it again. Both runs
// succeed, the material goes on the first and stays gone, and the second run
// neither trips over the missing credential record nor brings anything back.
func TestDynamicSecrets_ExpireHookIdempotentUnderStaleClaimTakeover(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Second)
	id := resp.Credential.CredentialID
	require.Equal(t, 1, f.stores.materialCount())

	held, err := f.leases.GetLease(ctx, resp.Lease.LeaseID)
	require.NoError(t, err)
	waitExpired(t, held)

	// First holder of the claim.
	require.NoError(t, f.svc.destroyExpiredCredential(ctx, held))
	require.Zero(t, f.stores.materialCount(), "first hook run left the material")
	stored, err := f.svc.loadCredential(ctx, id)
	require.NoError(t, err)
	require.Nil(t, stored, "first hook run left the credential record")

	// The taker of the stale claim runs the hook again on the same lease.
	again, err := f.leases.GetLease(ctx, resp.Lease.LeaseID)
	require.NoError(t, err)
	require.Nil(t, again.RevokedAt, "the takeover case is a lease not yet marked revoked")
	require.NoError(t, f.svc.destroyExpiredCredential(ctx, again), "second hook run failed on the missing credential")
	require.Zero(t, f.stores.materialCount(), "second hook run brought material back")
	require.False(t, f.stores.has("", credstore.ReferenceName(id)), "second hook run brought the reference back")
	stored, err = f.svc.loadCredential(ctx, id)
	require.NoError(t, err)
	require.Nil(t, stored, "second hook run brought the credential record back")

	// The reaper then finishes the lease: the hook runs a third time and the
	// lease ends revoked with nothing left behind.
	n, _, err := f.leases.ReapExpired(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	reaped, err := f.leases.GetLease(ctx, resp.Lease.LeaseID)
	require.NoError(t, err)
	require.NotNil(t, reaped.RevokedAt, "the reaped lease is not revoked")
	require.Zero(t, f.stores.materialCount())
}
