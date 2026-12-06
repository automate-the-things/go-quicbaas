package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// providerVersionStores are the provider stores a versioned write must hold
// for: the in-memory store and the persistent backend store.
func providerVersionStores() map[string]func() ProviderStorage {
	return map[string]func() ProviderStorage{
		"memory": func() ProviderStorage { return NewMemoryProviderStorage() },
		"backend": func() ProviderStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendProviderStorage(kv)
		},
	}
}

// withReadVersion gives p the version of the stored provider, as a caller
// that read it before updating does.
func withReadVersion(t *testing.T, m *DefaultFederationManager, p *ExternalProvider) *ExternalProvider {
	t.Helper()
	stored, err := m.GetProvider(context.Background(), p.TenantID, p.ID)
	require.NoError(t, err)
	p.Created, p.Updated = stored.Created, stored.Updated
	return p
}

// TestUpdateProvider_StaleSnapshotRefused checks that an update authorized
// against one version of a provider never overwrites a later version: the
// stale snapshot is refused with ErrConflict and the later issuer stays.
func TestUpdateProvider_StaleSnapshotRefused(t *testing.T) {
	for name, newStore := range providerVersionStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := newStore()
			m, err := NewFederationManager(
				WithProviderStorage(store),
				WithLinkStorage(NewMemoryFederationStorage()),
				WithStateStorage(NewMemoryStateStorage()),
				WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{UserStorage: newMockUserStorage()})),
			)
			require.NoError(t, err)

			p := linksTestProvider("acme", "p1")
			require.NoError(t, m.RegisterProvider(ctx, p))

			stale, err := m.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			staleCopy := *stale

			fresh, err := m.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			second := *fresh
			second.IssuerURL = "https://second.example.com"
			require.NoError(t, m.UpdateProvider(ctx, &second))

			staleCopy.IssuerURL = "https://stale.example.com"
			err = m.UpdateProvider(ctx, &staleCopy)
			requireErrorCode(t, err, dberrors.ErrConflict)
			var changed *ProviderChangedError
			require.ErrorAs(t, err, &changed)

			stored, err := store.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			assert.Equal(t, "https://second.example.com", stored.IssuerURL)
		})
	}
}

// TestUpdateProvider_StoreRefusesChangedVersion checks the store's own guard:
// a write whose read version no longer matches the record is refused even
// when the manager's read raced it.
func TestUpdateProvider_StoreRefusesChangedVersion(t *testing.T) {
	for name, newStore := range providerVersionStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := newStore()
			p := linksTestProvider("acme", "p1")
			require.NoError(t, store.CreateProvider(ctx, p))
			read, err := store.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			version := providerVersion{Created: read.Created, Updated: read.Updated}

			second := *read
			second.IssuerURL = "https://second.example.com"
			require.NoError(t, store.UpdateProvider(ctx, &second))

			vu, ok := store.(providerVersionedUpdater)
			require.True(t, ok)
			stale := *read
			stale.IssuerURL = "https://stale.example.com"
			requireErrorCode(t, vu.updateProviderAt(ctx, &stale, version), dberrors.ErrConflict)

			stored, err := store.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			assert.Equal(t, "https://second.example.com", stored.IssuerURL)
		})
	}
}
