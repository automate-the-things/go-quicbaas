package iam

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// replacingLinkStore replaces the provider under its ID, as another node
// would, at the moment the delete starts removing the provider's links.
type replacingLinkStore struct {
	*MemoryFederationStorage
	replace func(ctx context.Context)
}

func (s *replacingLinkStore) DeleteLinksForProvider(ctx context.Context, tenantID, providerID string, created time.Time) ([]*FederatedIdentity, error) {
	if s.replace != nil {
		s.replace(ctx)
		s.replace = nil
	}
	return s.MemoryFederationStorage.DeleteLinksForProvider(ctx, tenantID, providerID, created)
}

// TestDeleteProvider_KeepsReplacementAndItsLinks pins that a delete whose
// grant was decided for one provider generation neither removes a
// replacement registered under the same ID in between nor the replacement's
// links: it is refused with a conflict.
func TestDeleteProvider_KeepsReplacementAndItsLinks(t *testing.T) {
	links := &replacingLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
	manager, providers, _ := newLinksTestManager(t, links)
	ctx := withRolesAssign(context.Background())

	original := linksTestProvider("tenant1", "prov-1")
	require.NoError(t, providers.CreateProvider(ctx, original))
	stored, err := providers.GetProvider(ctx, "tenant1", "prov-1")
	require.NoError(t, err)
	oldCreated := stored.Created

	var replacementCreated time.Time
	links.replace = func(ctx context.Context) {
		require.NoError(t, providers.DeleteProvider(ctx, "tenant1", "prov-1"))
		replacement := linksTestProvider("tenant1", "prov-1")
		replacement.Created = oldCreated.Add(time.Hour)
		require.NoError(t, providers.CreateProvider(ctx, replacement))
		got, err := providers.GetProvider(ctx, "tenant1", "prov-1")
		require.NoError(t, err)
		require.False(t, got.Created.Equal(oldCreated), "the replacement is a new generation")
		replacementCreated = got.Created
		link := testLink("tenant1", 501, "link-new", "prov-1", "ext-1")
		link.ProviderCreated = got.Created
		require.NoError(t, links.MemoryFederationStorage.CreateLink(ctx, link))
	}

	err = manager.DeleteProvider(ctx, "tenant1", "prov-1")
	require.Error(t, err)
	requireErrorCode(t, err, dberrors.ErrConflict)
	var changed *ProviderChangedError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, "prov-1", changed.ProviderID)

	kept, err := providers.GetProvider(ctx, "tenant1", "prov-1")
	require.NoError(t, err, "the replacement record stays")
	assert.True(t, kept.Created.Equal(replacementCreated))
	link, err := links.GetLinkByExternal(ctx, "prov-1", "ext-1")
	require.NoError(t, err, "the replacement's link stays")
	assert.Equal(t, "link-new", link.ID)
}

// TestDeleteProviderOf_RefusesAnotherGeneration pins the store-level guard:
// both provider stores delete a record only while it is still the
// generation the caller names.
func TestDeleteProviderOf_RefusesAnotherGeneration(t *testing.T) {
	for name, newStore := range providerVersionStores() {
		t.Run(name, func(t *testing.T) {
			store := newStore()
			ctx := context.Background()
			require.NoError(t, store.CreateProvider(ctx, linksTestProvider("acme", "p1")))
			stored, err := store.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			deleter, ok := store.(providerGenerationDeleter)
			require.True(t, ok)

			err = deleter.deleteProviderOf(ctx, "acme", "p1", stored.Created.Add(-time.Hour))
			requireErrorCode(t, err, dberrors.ErrConflict)
			_, err = store.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err, "another generation's delete keeps the record")

			require.NoError(t, deleter.deleteProviderOf(ctx, "acme", "p1", stored.Created))
			_, err = store.GetProvider(ctx, "acme", "p1")
			assert.Error(t, err, "the named generation is deleted")
		})
	}
}
