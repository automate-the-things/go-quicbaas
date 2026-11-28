// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package iam

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// linkStoreWithoutRemoval is a link store that cannot remove a provider's
// links or answer whether a provider has any.
type linkStoreWithoutRemoval struct {
	FederationStorage
}

// failingLinkStore is a link store whose provider-wide lookup and removal
// both fail with err.
type failingLinkStore struct {
	FederationStorage
	err error
}

func (f failingLinkStore) HasLinksForProvider(context.Context, string, string) (bool, error) {
	return false, f.err
}

func (f failingLinkStore) DeleteLinksForProvider(context.Context, string, string) ([]*FederatedIdentity, error) {
	return nil, f.err
}

// newLinksTestManager builds a federation manager over a fresh in-memory
// provider store and the given link store.
func newLinksTestManager(t *testing.T, links FederationStorage) (*DefaultFederationManager, *MemoryProviderStorage, *federationTestAuditLogger) {
	t.Helper()
	providers := NewMemoryProviderStorage()
	audit := newFederationTestAuditLogger()
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		})),
		WithFederationAuditLogger(audit),
	)
	require.NoError(t, err)
	return manager, providers, audit
}

// linksTestProvider is a provider with a caller-chosen ID.
func linksTestProvider(tenantID, id string) *ExternalProvider {
	p := createTestProvider(tenantID, "idp-"+id)
	p.ID = id
	return p
}

// requireErrorCode asserts that err carries code.
func requireErrorCode(t *testing.T, err error, code dberrors.ErrorCode) {
	t.Helper()
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, code, qbErr.Code)
}

// providerEvents returns the audit events recorded for action.
func providerEvents(audit *federationTestAuditLogger, action string) []*AuditEvent {
	var out []*AuditEvent
	for _, e := range audit.getEvents() {
		if e.Action == action && e.Resource != nil && e.Resource.Type == "federation_provider" {
			out = append(out, e)
		}
	}
	return out
}

// TestDeleteProvider_RemovesProviderLinks pins that deleting a provider over
// the in-memory link store removes its links and their external-id index
// entries, records the removal, and leaves other providers' and other
// tenants' links alone, so the ID can be registered again without them.
func TestDeleteProvider_RemovesProviderLinks(t *testing.T) {
	links := NewMemoryFederationStorage()
	manager, providers, audit := newLinksTestManager(t, links)
	ctx := context.Background()

	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))
	require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))
	require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 502, "link-2", "prov-1", "ext-2")))
	require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-3", "prov-2", "ext-1")))
	require.NoError(t, links.CreateLink(ctx, testLink("tenant2", 503, "link-4", "prov-1", "ext-3")))

	require.NoError(t, manager.DeleteProvider(ctx, "tenant1", "prov-1"))

	for _, ext := range []string{"ext-1", "ext-2"} {
		_, err := links.GetLinkByExternal(ctx, "prov-1", ext)
		assert.ErrorIs(t, err, ErrLinkNotFound, "external-id index entry %s must be gone", ext)
	}
	for _, id := range []string{"link-1", "link-2"} {
		_, err := links.GetLink(ctx, id)
		assert.ErrorIs(t, err, ErrLinkNotFound, "link %s must be gone", id)
	}
	userLinks, err := links.GetLinksByUser(ctx, 501)
	require.NoError(t, err)
	require.Len(t, userLinks, 1)
	assert.Equal(t, "link-3", userLinks[0].ID, "another provider's link survives")
	userLinks, err = links.GetLinksByUser(ctx, 502)
	require.NoError(t, err)
	assert.Empty(t, userLinks)

	_, err = links.GetLink(ctx, "link-4")
	assert.NoError(t, err, "another tenant's link survives")

	linked, err := manager.HasProviderLinks(ctx, "tenant1", "prov-1")
	require.NoError(t, err)
	assert.False(t, linked)

	removedEvents := providerEvents(audit, "delete_links")
	require.Len(t, removedEvents, 1)
	assert.Equal(t, AuditOutcomeSuccess, removedEvents[0].Outcome)
	assert.Equal(t, 2, removedEvents[0].Details["links_removed"])
	assert.Equal(t, []string{"link-1", "link-2"}, removedEvents[0].Details["link_ids"])
	require.Len(t, providerEvents(audit, "delete"), 1)

	require.NoError(t, manager.RegisterProvider(ctx, linksTestProvider("tenant1", "prov-1")),
		"the ID is free once its links are gone")
}

// TestDeleteProvider_WithoutLinksRecordsNoLinkRemoval pins that deleting a
// provider with no links records no link removal.
func TestDeleteProvider_WithoutLinksRecordsNoLinkRemoval(t *testing.T) {
	manager, providers, audit := newLinksTestManager(t, NewMemoryFederationStorage())
	ctx := context.Background()
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

	require.NoError(t, manager.DeleteProvider(ctx, "tenant1", "prov-1"))

	assert.Empty(t, providerEvents(audit, "delete_links"))
	assert.Len(t, providerEvents(audit, "delete"), 1)
}

// TestDeleteProvider_RemovesProviderLinks_BackendStorage pins the same over
// the per-tenant backend link store: the provider's records and both index
// entries go, an index entry without a record goes, and the link of a
// provider whose ID extends the deleted one stays.
func TestDeleteProvider_RemovesProviderLinks_BackendStorage(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	links := NewBackendFederationStorage(kv)
	manager, providers, audit := newLinksTestManager(t, links)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("acme", "p1")))
	l1 := testLink("acme", 30001, "l1", "p1", "ext-1")
	l2 := testLink("acme", 30002, "l2", "p1", "ext-2")
	other := testLink("acme", 30003, "l3", "p1/x", "ext-3")
	require.NoError(t, links.CreateLink(ctx, l1))
	require.NoError(t, links.CreateLink(ctx, l2))
	require.NoError(t, links.CreateLink(ctx, other))
	orphanKey := linkExternalIdxKey("p1", "ext-orphan")
	require.NoError(t, kv.Put(ctx, orphanKey, []byte("missing")))

	require.NoError(t, manager.DeleteProvider(ctx, "acme", "p1"))

	for _, link := range []*FederatedIdentity{l1, l2} {
		_, err := links.GetLinkByExternal(ctx, "p1", link.ExternalID)
		assert.ErrorIs(t, err, ErrLinkNotFound)
		_, err = links.GetLink(ctx, link.ID)
		assert.ErrorIs(t, err, ErrLinkNotFound)
		_, err = kv.Get(ctx, linkUserIdxKey(link.UserID, link.ID))
		assert.True(t, dberrors.IsNotFound(err), "user index entry of %s must be gone", link.ID)
	}
	_, err := kv.Get(ctx, orphanKey)
	assert.True(t, dberrors.IsNotFound(err), "an index entry without a record is dropped")

	kept, err := links.GetLinkByExternal(ctx, "p1/x", "ext-3")
	require.NoError(t, err)
	assert.Equal(t, other.ID, kept.ID)

	linked, err := links.HasLinksForProvider(ctx, "acme", "p1")
	require.NoError(t, err)
	assert.False(t, linked)

	removedEvents := providerEvents(audit, "delete_links")
	require.Len(t, removedEvents, 1)
	assert.Equal(t, 2, removedEvents[0].Details["links_removed"])

	require.NoError(t, manager.RegisterProvider(ctx, linksTestProvider("acme", "p1")))
}

// TestBackendFederationStorage_HasLinksForProvider_CountsOnlyResolvingLinks
// pins that an index entry without a record, and the link of a provider whose
// ID extends the one asked about, do not count as links of it.
func TestBackendFederationStorage_HasLinksForProvider_CountsOnlyResolvingLinks(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	require.NoError(t, kv.Put(ctx, linkExternalIdxKey("p1", "ext-orphan"), []byte("missing")))
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 30003, "l3", "p1/x", "ext-3")))

	linked, err := store.HasLinksForProvider(ctx, "acme", "p1")
	require.NoError(t, err)
	assert.False(t, linked)

	linked, err = store.HasLinksForProvider(ctx, "acme", "p1/x")
	require.NoError(t, err)
	assert.True(t, linked)
}

// TestDeleteProvider_RefusedWhenLinksCannotBeRemoved pins that a delete is
// refused, and the provider kept, when the link store cannot remove the
// provider's links or the removal fails.
func TestDeleteProvider_RefusedWhenLinksCannotBeRemoved(t *testing.T) {
	cases := []struct {
		name  string
		links FederationStorage
	}{
		{"link store without removal", linkStoreWithoutRemoval{NewMemoryFederationStorage()}},
		{"removal fails", failingLinkStore{FederationStorage: NewMemoryFederationStorage(), err: errors.New("store unavailable")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, providers, audit := newLinksTestManager(t, tc.links)
			ctx := context.Background()
			require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

			err := manager.DeleteProvider(ctx, "tenant1", "prov-1")
			require.Error(t, err)
			var removal *ProviderLinkRemovalError
			require.ErrorAs(t, err, &removal)
			assert.Equal(t, "prov-1", removal.ProviderID)
			requireErrorCode(t, err, dberrors.ErrInternal)

			_, err = providers.GetProvider(ctx, "tenant1", "prov-1")
			assert.NoError(t, err, "a refused delete keeps the provider")

			deleteEvents := providerEvents(audit, "delete")
			require.Len(t, deleteEvents, 1)
			assert.Equal(t, AuditOutcomeFailure, deleteEvents[0].Outcome)
		})
	}
}

// TestRegisterProvider_RefusesIDWithSurvivingLinks pins that a provider
// cannot be registered under an ID that links still name, and that another ID
// is unaffected.
func TestRegisterProvider_RefusesIDWithSurvivingLinks(t *testing.T) {
	links := NewMemoryFederationStorage()
	manager, providers, audit := newLinksTestManager(t, links)
	ctx := context.Background()
	require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))

	err := manager.RegisterProvider(ctx, linksTestProvider("tenant1", "prov-1"))
	require.Error(t, err)
	var remain *ProviderLinksRemainError
	require.ErrorAs(t, err, &remain)
	assert.Equal(t, "prov-1", remain.ProviderID)
	assert.False(t, remain.Undecided)
	requireErrorCode(t, err, dberrors.ErrConflict)

	_, err = providers.GetProvider(ctx, "tenant1", "prov-1")
	assert.True(t, dberrors.IsNotFound(err), "a refused registration stores nothing")
	registerEvents := providerEvents(audit, "register")
	require.Len(t, registerEvents, 1)
	assert.Equal(t, AuditOutcomeFailure, registerEvents[0].Outcome)

	require.NoError(t, manager.RegisterProvider(ctx, linksTestProvider("tenant1", "prov-2")))
	require.NoError(t, manager.RegisterProvider(ctx, linksTestProvider("tenant2", "prov-1")),
		"another tenant's ID is not affected")
}

// TestRegisterProvider_RefusesIDWhenLinksCannotBeRuledOut pins that the
// registration is refused when the link lookup fails or the link store cannot
// answer it.
func TestRegisterProvider_RefusesIDWhenLinksCannotBeRuledOut(t *testing.T) {
	t.Run("lookup fails", func(t *testing.T) {
		manager, providers, _ := newLinksTestManager(t,
			failingLinkStore{FederationStorage: NewMemoryFederationStorage(), err: errors.New("store unavailable")})
		ctx := context.Background()

		err := manager.RegisterProvider(ctx, linksTestProvider("tenant1", "prov-1"))
		require.Error(t, err)
		var remain *ProviderLinksRemainError
		require.ErrorAs(t, err, &remain)
		assert.True(t, remain.Undecided)
		assert.NotContains(t, err.Error(), "store unavailable", "the lookup failure is not echoed")
		requireErrorCode(t, err, dberrors.ErrConflict)

		_, err = providers.GetProvider(ctx, "tenant1", "prov-1")
		assert.True(t, dberrors.IsNotFound(err))
	})

	t.Run("link store cannot answer", func(t *testing.T) {
		manager, _, _ := newLinksTestManager(t, linkStoreWithoutRemoval{NewMemoryFederationStorage()})

		err := manager.RegisterProvider(context.Background(), linksTestProvider("tenant1", "prov-1"))
		var remain *ProviderLinksRemainError
		require.ErrorAs(t, err, &remain)
	})
}

// TestProviderDeleteNeedsRoleAssign pins when a provider delete takes
// roles:assign on top of the delete grant.
func TestProviderDeleteNeedsRoleAssign(t *testing.T) {
	ctx := context.Background()

	needs, err := ProviderDeleteNeedsRoleAssign(ctx, linkAnswer{linked: true}, "tenant-1", "prov-1")
	require.NoError(t, err)
	assert.True(t, needs, "a provider with links")

	needs, err = ProviderDeleteNeedsRoleAssign(ctx, linkAnswer{}, "tenant-1", "prov-1")
	require.NoError(t, err)
	assert.False(t, needs, "a provider without links")

	needs, err = ProviderDeleteNeedsRoleAssign(ctx, nil, "tenant-1", "prov-1")
	require.NoError(t, err)
	assert.True(t, needs, "a manager that cannot answer the link question")

	_, err = ProviderDeleteNeedsRoleAssign(ctx, linkAnswer{err: errors.New("store down")}, "tenant-1", "prov-1")
	var undecided *ProviderDeleteUndecidedError
	require.ErrorAs(t, err, &undecided)
	assert.Equal(t, "prov-1", undecided.ProviderID)
}
