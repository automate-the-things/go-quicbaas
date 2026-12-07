package iam

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// replaceProvider deletes the provider and registers a new generation under
// the same ID, as another node would, and returns the new record.
func replaceProvider(t *testing.T, ctx context.Context, providers ProviderStorage, old *ExternalProvider) *ExternalProvider {
	t.Helper()
	require.NoError(t, providers.DeleteProvider(ctx, old.TenantID, old.ID))
	next := linksTestProvider(old.TenantID, old.ID)
	next.Created = old.Created.Add(time.Hour)
	require.NoError(t, providers.CreateProvider(ctx, next))
	got, err := providers.GetProvider(ctx, old.TenantID, old.ID)
	require.NoError(t, err)
	require.True(t, got.Created.After(old.Created), "the replacement is a newer generation")
	return got
}

// TestCreateLink_StaleLoginKeepsReplacementLink pins that a login holding a
// provider generation that has since been replaced never removes the link a
// replacement generation wrote for the same subject, and never completes:
// it is refused with a conflict, before or after its own link write.
func TestCreateLink_StaleLoginKeepsReplacementLink(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx := withEveryGrant(context.Background())

	t.Run("replacement link of the same subject stays", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		links := NewMemoryFederationStorage()
		mgr := newIncarnationTestManager(t, providers, links, now)
		require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "p")))
		stale, err := providers.GetProvider(ctx, "tenant1", "p")
		require.NoError(t, err)

		current := replaceProvider(t, ctx, providers, stale)
		require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
			ID: "l-new", UserID: 20, TenantID: "tenant1", ProviderID: "p", ExternalID: "ext-1",
			ProviderCreated: current.Created, Created: now, Updated: now,
		}))

		err = mgr.removeStaleIncarnationLink(ctx, "tenant1", stale, "ext-1", "test")
		requireErrorCode(t, err, dberrors.ErrConflict)
		var changed *ProviderChangedError
		require.ErrorAs(t, err, &changed)

		err = mgr.createLinkForCurrentProvider(ctx, "tenant1", stale, "test", &FederatedIdentity{
			ID: "l-stale", UserID: 10, TenantID: "tenant1", ProviderID: "p", ExternalID: "ext-1", Created: now, Updated: now,
		})
		requireErrorCode(t, err, dberrors.ErrConflict)

		link, err := mgr.linkByExternal(ctx, current, "ext-1")
		require.NoError(t, err, "the replacement's link still resolves")
		assert.Equal(t, uint64(20), link.UserID)
	})

	t.Run("replacement after the confirm", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		links := &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
		mgr := newIncarnationTestManager(t, providers, links, now)
		require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "p")))
		stale, err := providers.GetProvider(ctx, "tenant1", "p")
		require.NoError(t, err)

		var current *ExternalProvider
		links.beforeCreate = func() {
			links.beforeCreate = nil
			current = replaceProvider(t, ctx, providers, stale)
		}
		err = mgr.createLinkForCurrentProvider(ctx, "tenant1", stale, "test", &FederatedIdentity{
			ID: "l-stale", UserID: 10, TenantID: "tenant1", ProviderID: "p", ExternalID: "ext-1", Created: now, Updated: now,
		})
		requireErrorCode(t, err, dberrors.ErrConflict)
		require.NotNil(t, current)

		_, err = links.GetLinkByExternal(ctx, "p", "ext-1")
		assert.ErrorIs(t, err, ErrLinkNotFound, "the stale login's link is removed again")
		userLinks, err := links.GetLinksByUser(ctx, 10)
		require.NoError(t, err)
		assert.Empty(t, userLinks)
	})
}
