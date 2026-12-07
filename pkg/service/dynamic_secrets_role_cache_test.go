package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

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
	exists, err := routed.storeOf("tenant-a").Exists(context.Background(), RolePrefix+name)
	require.NoError(t, err)
	require.True(t, exists, "the role was not persisted in tenant-a's store")

	// Neither another tenant nor the tenant-less caller sees tenant-a's role.
	for _, ctx := range []context.Context{ctxB, context.Background()} {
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
	restarted, err := NewDynamicSecretsHandler(context.Background(), &DynamicSecretsConfig{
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
