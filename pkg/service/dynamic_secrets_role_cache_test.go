package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// failingCreateLeases refuses every lease and cancels the caller's context
// as it does, the way a caller that gave up on a slow request would.
type failingCreateLeases struct {
	lease.LeaseManager
	cancel context.CancelFunc
}

func (m *failingCreateLeases) CreateLease(context.Context, string, time.Duration, *lease.LeaseOptions) (*lease.Lease, error) {
	m.cancel()
	return nil, stderrors.New("lease store unavailable")
}

// mintCleanupRecords returns the credential IDs of the cleanup records in
// ctx's store.
func mintCleanupRecords(t *testing.T, f *materialFixture, ctx context.Context) []string {
	t.Helper()
	var ids []string
	require.NoError(t, f.kv.Scan(ctx, MintCleanupPrefix, func(_ string, value []byte) error {
		task := &mintCleanup{}
		require.NoError(t, json.Unmarshal(value, task))
		for k := range task.Credential.Data {
			require.Equal(t, credentials.MaterialIDKey, k, "the cleanup record carries the minted material")
		}
		ids = append(ids, task.Credential.CredentialID)
		return nil
	}))
	return ids
}

func TestMintedCleanupSurvivesLeaseAndRevokeFailure(t *testing.T) {
	f := newMaterialFixture(t)
	failLeases := func() context.Context {
		ctx, cancel := context.WithCancel(tenantctx.WithSystem(context.Background()))
		t.Cleanup(cancel)
		f.svc.leaseManager = &failingCreateLeases{LeaseManager: f.leases, cancel: cancel}
		return ctx
	}

	// The revoke succeeds even though the caller's context is cancelled: the
	// material and its cleanup record are both gone.
	_, err := f.svc.GenerateCredential(failLeases(), &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err)
	require.Empty(t, mintCleanupRecords(t, f, tenantctx.WithSystem(context.Background())))
	f.stores.mu.Lock()
	require.Equal(t, 1, f.stores.deletes[""], "the minted material was not deleted")
	f.stores.mu.Unlock()

	// The revoke fails: the record survives and names the material.
	f.stores.mu.Lock()
	f.stores.failNextD = 1
	f.stores.mu.Unlock()
	_, err = f.svc.GenerateCredential(failLeases(), &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err)
	ids := mintCleanupRecords(t, f, tenantctx.WithSystem(context.Background()))
	require.Len(t, ids, 1)
	name := credstore.ReferenceName(ids[0])
	require.True(t, f.stores.has("", name), "the material is gone though its revoke failed")

	// A restart retries the record: the material is deleted, then the record.
	_, err = NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             f.kv,
		LeaseManager:      f.leases,
		GeneratorRegistry: f.svc.generatorReg,
		Logger:            f.svc.logger,
	})
	require.NoError(t, err)
	require.False(t, f.stores.has("", name), "the boot retry left the minted material")
	require.Empty(t, mintCleanupRecords(t, f, tenantctx.WithSystem(context.Background())))
}

// createTenantRole creates the credstore-backed role name in ctx's tenant.
func createTenantRole(t *testing.T, svc *dynamicSecretsHandler, ctx context.Context, name string, ttl time.Duration) {
	t.Helper()
	_, err := svc.CreateRole(ctx, &CreateCredentialRoleRequest{
		Name:          name,
		GeneratorType: credstore.GeneratorType,
		DefaultTTL:    ttl,
		MaxTTL:        2 * time.Hour,
	})
	require.NoError(t, err)
}

func TestDynamicRolesTenantIsolatedAndPersisted(t *testing.T) {
	routed := newTenantRoutedDSStore()
	f := newMaterialFixtureOver(t, routed)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")
	ctxB := tenantctx.WithTenant(context.Background(), "tenant-b")
	const name = "db-role"

	createTenantRole(t, f.svc, ctxA, name, time.Hour)
	exists, err := routed.storeOf("tenant-a").Exists(tenantctx.WithSystem(context.Background()), RolePrefix+name)
	require.NoError(t, err)
	require.True(t, exists, "the role was not persisted in tenant-a's store")

	// Neither another tenant nor the tenant-less caller sees tenant-a's role.
	for _, ctx := range []context.Context{ctxB, tenantctx.WithSystem(context.Background())} {
		_, err = f.svc.GetRole(ctx, &GetCredentialRoleRequest{Name: name})
		require.True(t, quicbaasErrors.IsNotFound(err), "tenant-a's role leaked: %v", err)
		_, err = f.svc.GenerateCredential(ctx, &GenerateCredentialRequest{RoleName: name})
		require.True(t, quicbaasErrors.IsNotFound(err), "generated from tenant-a's role: %v", err)
	}
	// The tenant-less fixture role is not visible to tenant-a either.
	_, err = f.svc.GetRole(ctxA, &GetCredentialRoleRequest{Name: "app-token"})
	require.True(t, quicbaasErrors.IsNotFound(err), "a tenant-less role leaked into tenant-a: %v", err)

	// One name in two tenants is two roles.
	createTenantRole(t, f.svc, ctxB, name, 90*time.Minute)
	got, err := f.svc.GetRole(ctxA, &GetCredentialRoleRequest{Name: name})
	require.NoError(t, err)
	require.Equal(t, time.Hour, got.Role.DefaultTTL)
	got, err = f.svc.GetRole(ctxB, &GetCredentialRoleRequest{Name: name})
	require.NoError(t, err)
	require.Equal(t, 90*time.Minute, got.Role.DefaultTTL)

	listed, err := f.svc.ListRoles(ctxA, nil)
	require.NoError(t, err)
	require.Equal(t, 1, listed.Count)
	require.Equal(t, name, listed.Roles[0].Name)

	// A restarted handler finds each tenant's role in that tenant's store.
	restarted, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             routed,
		LeaseManager:      f.leases,
		GeneratorRegistry: f.svc.generatorReg,
		Logger:            f.svc.logger,
	})
	require.NoError(t, err)
	got, err = restarted.GetRole(ctxA, &GetCredentialRoleRequest{Name: name})
	require.NoError(t, err)
	require.Equal(t, time.Hour, got.Role.DefaultTTL)
	resp, err := restarted.GenerateCredential(ctxB, &GenerateCredentialRequest{RoleName: name})
	require.NoError(t, err)
	require.Equal(t, "tenant-b", resp.Lease.Metadata[leaseMetaTenantID])

	// Deleting tenant-a's role leaves tenant-b's.
	_, err = restarted.DeleteRole(ctxA, &DeleteCredentialRoleRequest{Name: name})
	require.NoError(t, err)
	_, err = restarted.GetRole(ctxA, &GetCredentialRoleRequest{Name: name})
	require.True(t, quicbaasErrors.IsNotFound(err), "deleted role still resolves: %v", err)
	_, err = restarted.GetRole(ctxB, &GetCredentialRoleRequest{Name: name})
	require.NoError(t, err)
}
