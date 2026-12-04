package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// conditionalUpdateStorages are the provider storages UpdateProviderFrom
// writes through: the KV-backed one over a barrier tenant and the memory one.
func conditionalUpdateStorages() map[string]func() ProviderStorage {
	return map[string]func() ProviderStorage{
		"backend": func() ProviderStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendProviderStorage(kv)
		},
		"memory": func() ProviderStorage { return NewMemoryProviderStorage() },
	}
}

func newConditionalUpdateManager(t *testing.T, providers ProviderStorage) *DefaultFederationManager {
	t.Helper()
	mgr, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(NewMemoryFederationStorage()),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		})),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
	)
	require.NoError(t, err)
	return mgr
}

func conditionalUpdateContext() (ctx, granted context.Context) {
	ctx = tenantctx.WithTenant(WithInProcessCaller(context.Background()), "acme")
	granted = WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })
	return ctx, granted
}

func TestUpdateProviderFrom_UnchangedBaseKeepsCreatedAndDeletePending(t *testing.T) {
	for name, newStorage := range conditionalUpdateStorages() {
		t.Run(name, func(t *testing.T) {
			ctx, _ := conditionalUpdateContext()
			providers := newStorage()
			mgr := newConditionalUpdateManager(t, providers)
			require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
			marker, ok := providers.(interface {
				SetProviderDeletePending(ctx context.Context, tenantID, providerID string, pending bool) error
			})
			require.True(t, ok, "the storage carries the deletion marker")
			require.NoError(t, marker.SetProviderDeletePending(ctx, "acme", "p", true))

			base, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)
			next := *base
			next.Name = "renamed"
			require.NoError(t, mgr.UpdateProviderFrom(ctx, base, &next))

			got, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)
			require.Equal(t, "renamed", got.Name)
			require.True(t, got.Created.Equal(base.Created), "an update keeps the provider's Created")
			require.True(t, got.DeletePending, "an update keeps the deletion marker")
		})
	}
}

func TestUpdateProviderFrom_ConditionalRefusesAfterAnotherUpdate(t *testing.T) {
	for name, newStorage := range conditionalUpdateStorages() {
		t.Run(name, func(t *testing.T) {
			ctx, _ := conditionalUpdateContext()
			mgr := newConditionalUpdateManager(t, newStorage())
			require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))

			base, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)

			rotated := *base
			rotated.IssuerURL = "https://rotated.example.com"
			require.NoError(t, mgr.UpdateProvider(ctx, &rotated))

			stale := *base
			stale.Name = "renamed"
			err = mgr.UpdateProviderFrom(ctx, base, &stale)
			requireErrorCode(t, err, dberrors.ErrConflict)

			got, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)
			require.Equal(t, "https://rotated.example.com", got.IssuerURL, "the stale update must not restore the old issuer")
			require.Equal(t, base.Name, got.Name)
		})
	}
}

func TestUpdateProviderFrom_ConditionalRefusesAfterReRegister(t *testing.T) {
	for name, newStorage := range conditionalUpdateStorages() {
		t.Run(name, func(t *testing.T) {
			ctx, granted := conditionalUpdateContext()
			mgr := newConditionalUpdateManager(t, newStorage())
			require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))

			base, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)

			require.NoError(t, mgr.DeleteProvider(granted, "acme", "p"))
			again := linksTestProvider("acme", "p")
			again.IssuerURL = "https://second.example.com"
			require.NoError(t, mgr.RegisterProvider(ctx, again))
			fresh, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)

			stale := *base
			stale.Name = "renamed"
			err = mgr.UpdateProviderFrom(ctx, base, &stale)
			requireErrorCode(t, err, dberrors.ErrConflict)

			got, err := mgr.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)
			require.Equal(t, fresh.Name, got.Name)
			require.Equal(t, "https://second.example.com", got.IssuerURL)
			require.True(t, got.Created.Equal(fresh.Created))
			require.True(t, got.Updated.Equal(fresh.Updated), "the provider registered again must be unchanged")
		})
	}
}
