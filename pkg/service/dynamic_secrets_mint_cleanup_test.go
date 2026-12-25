package service

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A tenant caller's cleanup record lands in that tenant's store, which the
// tenant-less boot pass never sees: the per-tenant retry settles it under
// the tenant's own context.
func TestRetryTenantMintCleanups_RetriesALeakedTenantCredential(t *testing.T) {
	routed := newTenantRoutedDSStore()
	f := newMaterialFixtureOver(t, routed)
	tenantCtx := tenantctx.WithTenant(context.Background(), "tenant-a")
	createTenantRole(t, f.svc, tenantCtx, "app-token", time.Hour)

	ctx, cancel := context.WithCancel(tenantCtx)
	t.Cleanup(cancel)
	f.svc.leaseManager = &failingCreateLeases{LeaseManager: f.leases, cancel: cancel}
	f.stores.mu.Lock()
	f.stores.failNextD = 1
	f.stores.mu.Unlock()
	_, err := f.svc.GenerateCredential(ctx, &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err)
	f.svc.leaseManager = f.leases

	ids := mintCleanupRecords(t, f, tenantCtx)
	require.Len(t, ids, 1, "the cleanup record is not in the tenant's store")
	name := credstore.ReferenceName(ids[0])
	require.True(t, f.stores.has("tenant-a", name), "the material is gone though its revoke failed")

	// The tenant-less pass sees only the system store.
	n, err := f.svc.RetryMintCleanups(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	require.Zero(t, n, "a tenant-less retry reached a tenant's record")
	require.Len(t, mintCleanupRecords(t, f, tenantCtx), 1)
	require.True(t, f.stores.has("tenant-a", name))

	n, err = RetryTenantMintCleanups(tenantctx.WithSystem(context.Background()), f.svc, []string{"", "system", "tenant-a"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, f.stores.has("tenant-a", name), "the per-tenant retry left the minted material")
	require.Empty(t, mintCleanupRecords(t, f, tenantCtx))
}

// stubMintRetrier records the tenant bound in each call's context.
type stubMintRetrier struct {
	tenants []string
	failFor string
}

func (s *stubMintRetrier) RetryMintCleanups(ctx context.Context) (int, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	s.tenants = append(s.tenants, tenantID)
	if tenantID == s.failFor {
		return 0, stderrors.New("revoke failed")
	}
	return 1, nil
}

func TestRetryTenantMintCleanups_VisitsEveryTenantAfterAFailure(t *testing.T) {
	r := &stubMintRetrier{failFor: "tenant-a"}
	n, err := RetryTenantMintCleanups(context.Background(), r, []string{"", "tenant-a", "tenant-b"})
	require.Error(t, err)
	require.Contains(t, err.Error(), `tenant "tenant-a"`)
	require.Equal(t, 2, n)
	require.Equal(t, []string{"", "tenant-a", "tenant-b"}, r.tenants)
}
