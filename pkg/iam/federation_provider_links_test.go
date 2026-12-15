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
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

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

// failingLinkStore is a link store whose provider-wide lookup fails with
// lookupErr or, when that is nil, reports links, and whose removal fails with
// removeErr.
type failingLinkStore struct {
	FederationStorage
	lookupErr error
	removeErr error
}

func (f failingLinkStore) HasLinksForProvider(context.Context, string, string) (bool, error) {
	if f.lookupErr != nil {
		return false, f.lookupErr
	}
	return true, nil
}

func (f failingLinkStore) DeleteLinksForProvider(context.Context, string, string, time.Time) ([]*FederatedIdentity, error) {
	return nil, f.removeErr
}

// grantRecorder is a CallerGrantDecider that records the permissions asked
// and holds those in granted.
type grantRecorder struct {
	granted map[string]bool
	asked   []string
}

func (g *grantRecorder) decide(_ context.Context, resource, action string) error {
	permission := resource + ":" + action
	g.asked = append(g.asked, permission)
	if !g.granted[permission] {
		return errors.New(permission + " denied")
	}
	return nil
}

// withRolesAssign returns ctx with a caller grant decider holding
// roles:assign.
func withRolesAssign(ctx context.Context) context.Context {
	g := &grantRecorder{granted: map[string]bool{"roles:assign": true}}
	return WithCallerGrantDecider(ctx, g.decide)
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
	ctx := withRolesAssign(context.Background())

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

	require.NoError(t, manager.DeleteProvider(withRolesAssign(ctx), "tenant1", "prov-1"))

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
	ctx := withRolesAssign(tenantctx.WithTenant(context.Background(), "acme"))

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

// TestDeleteProvider_LinkCleanupResumesAfterPartialFailure: when a delete in
// the provider link cleanup fails, a retry with healthy storage finds every
// partly removed link and finishes it. The provider counts as unlinked only
// once nothing of the link is left.
func TestDeleteProvider_LinkCleanupResumesAfterPartialFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failKey func(link *FederatedIdentity) string
	}{
		{"user index delete fails", func(l *FederatedIdentity) string { return linkUserIdxKey(l.UserID, l.ID) }},
		{"link record delete fails", func(l *FederatedIdentity) string { return linkRecKey(l.ID) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			fail := &linkCoverFailKV{KVStore: kv}
			links := NewBackendFederationStorage(fail)
			manager, providers, _ := newLinksTestManager(t, links)
			ctx := withRolesAssign(tenantctx.WithTenant(context.Background(), "acme"))

			require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("acme", "p1")))
			link := testLink("acme", 30011, "l-resume", "p1", "ext-resume")
			require.NoError(t, links.CreateLink(ctx, link))

			fail.failOn("Delete", tc.failKey(link))
			require.Error(t, manager.DeleteProvider(ctx, "acme", "p1"), "the failed delete is reported")
			linked, err := manager.HasProviderLinks(ctx, "acme", "p1")
			require.NoError(t, err)
			assert.True(t, linked, "a partly removed link still counts until the cleanup finishes")

			fail.failOn("", "")
			require.NoError(t, manager.DeleteProvider(ctx, "acme", "p1"))

			_, err = links.GetLink(ctx, link.ID)
			assert.ErrorIs(t, err, ErrLinkNotFound, "the link record is gone after the retry")
			_, err = kv.Get(ctx, linkUserIdxKey(link.UserID, link.ID))
			assert.True(t, dberrors.IsNotFound(err), "the user index entry is gone after the retry")
			_, err = kv.Get(ctx, linkExternalIdxKey("p1", "ext-resume"))
			assert.True(t, dberrors.IsNotFound(err), "the external index entry is gone after the retry")
			linked, err = manager.HasProviderLinks(ctx, "acme", "p1")
			require.NoError(t, err)
			assert.False(t, linked)
		})
	}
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

// A link record of another tenant that a provider's index entry points at is
// not the caller's: the cascade leaves it and its entries in place.
func TestBackendDeleteLinksForProvider_SkipsIndexedLinkOfAnotherTenant(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	require.NoError(t, store.CreateLink(ctx, testLink("acme", 40004, "l4", "p1", "ext-4")))
	value, err := kv.Get(ctx, linkExternalIdxKey("p1", "ext-4"))
	require.NoError(t, err)
	_, fullID := decodeTenantID(string(value))
	data, err := json.Marshal(testLink("globex", 40004, "l4", "p1", "ext-4"))
	require.NoError(t, err)
	require.NoError(t, kv.Put(ctx, linkRecKey(fullID), data))

	removed, err := store.DeleteLinksForProvider(ctx, "acme", "p1", time.Time{})
	require.NoError(t, err)
	assert.Empty(t, removed)
	_, err = kv.Get(ctx, linkRecKey(fullID))
	require.NoError(t, err, "the other tenant's link record stays")
	_, err = kv.Get(ctx, linkExternalIdxKey("p1", "ext-4"))
	require.NoError(t, err, "its index entry stays")
}

// TestDeleteProvider_RefusedWhenLinksCannotBeRemoved pins that a delete is
// refused, and the provider kept, when the link store cannot remove the
// provider's links or the removal fails, even for a caller holding
// roles:assign.
func TestDeleteProvider_RefusedWhenLinksCannotBeRemoved(t *testing.T) {
	cases := []struct {
		name  string
		links FederationStorage
	}{
		{"link store without removal", linkStoreWithoutRemoval{NewMemoryFederationStorage()}},
		{"removal fails", failingLinkStore{FederationStorage: NewMemoryFederationStorage(), removeErr: errors.New("store unavailable")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, providers, audit := newLinksTestManager(t, tc.links)
			ctx := withRolesAssign(context.Background())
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
			failingLinkStore{FederationStorage: NewMemoryFederationStorage(), lookupErr: errors.New("store unavailable")})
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

// TestDeleteProvider_LinkedTakesRolesAssign pins that the manager itself
// takes roles:assign from the caller deleting a provider with linked
// accounts, or whose link store cannot say it has none, with the decider
// bound in the context, and that it refuses the delete without one.
func TestDeleteProvider_LinkedTakesRolesAssign(t *testing.T) {
	cases := []struct {
		name    string
		links   func() FederationStorage
		linked  bool
		decider *grantRecorder
		allowed bool
		asked   []string
		closed  bool // the provider allows neither linking nor auto-provisioning
	}{
		{
			name: "linked, roles:assign held", links: memoryLinks, linked: true,
			decider: &grantRecorder{granted: map[string]bool{"roles:assign": true}},
			allowed: true, asked: []string{"roles:assign"},
		},
		{
			name: "linked, roles:assign not held", links: memoryLinks, linked: true,
			decider: &grantRecorder{}, asked: []string{"roles:assign"},
		},
		{name: "linked, no decider bound", links: memoryLinks, linked: true},
		{
			name: "unlinked, cannot gain links, nothing more asked", links: memoryLinks, closed: true,
			decider: &grantRecorder{}, allowed: true,
		},
		{name: "unlinked, cannot gain links, no decider bound", links: memoryLinks, closed: true, allowed: true},
		{
			name: "unlinked, can gain links, roles:assign held", links: memoryLinks,
			decider: &grantRecorder{granted: map[string]bool{"roles:assign": true}},
			allowed: true, asked: []string{"roles:assign"},
		},
		{
			name: "unlinked, can gain links, roles:assign not held", links: memoryLinks,
			decider: &grantRecorder{}, asked: []string{"roles:assign"},
		},
		{
			name:    "link store cannot answer, roles:assign not held",
			links:   func() FederationStorage { return linkStoreWithoutRemoval{NewMemoryFederationStorage()} },
			decider: &grantRecorder{}, asked: []string{"roles:assign"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			links := tc.links()
			manager, providers, audit := newLinksTestManager(t, links)
			ctx := context.Background()
			provider := linksTestProvider("tenant1", "prov-1")
			if tc.closed {
				provider.AllowLinking, provider.AutoProvision = false, false
			}
			require.NoError(t, providers.CreateProvider(ctx, provider))
			if tc.linked {
				require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))
			}
			if tc.decider != nil {
				ctx = WithCallerGrantDecider(ctx, tc.decider.decide)
			}

			err := manager.DeleteProvider(ctx, "tenant1", "prov-1")

			if tc.decider != nil {
				assert.Equal(t, tc.asked, tc.decider.asked)
			}
			_, getErr := providers.GetProvider(ctx, "tenant1", "prov-1")
			if tc.allowed {
				require.NoError(t, err)
				assert.Error(t, getErr, "an allowed delete removes the provider")
				return
			}
			require.Error(t, err)
			var grantErr *ProviderDeleteGrantError
			require.ErrorAs(t, err, &grantErr)
			assert.Equal(t, "prov-1", grantErr.ProviderID)
			assert.Equal(t, "roles:assign", grantErr.Permission)
			requireErrorCode(t, err, dberrors.ErrForbidden)
			assert.NoError(t, getErr, "a refused delete keeps the provider")
			if tc.linked {
				_, linkErr := links.GetLink(ctx, "link-1")
				assert.NoError(t, linkErr, "a refused delete keeps the links")
			}
			deleteEvents := providerEvents(audit, "delete")
			require.Len(t, deleteEvents, 1)
			assert.Equal(t, AuditOutcomeFailure, deleteEvents[0].Outcome)
		})
	}
}

// TestDeleteProvider_RefusedWhenLinksCannotBeRuledOut pins that a delete is
// refused when the link lookup fails, whatever the caller holds, and that the
// failure is not echoed.
func TestDeleteProvider_RefusedWhenLinksCannotBeRuledOut(t *testing.T) {
	manager, providers, _ := newLinksTestManager(t,
		failingLinkStore{FederationStorage: NewMemoryFederationStorage(), lookupErr: errors.New("store unavailable")})
	ctx := withEveryGrant(context.Background())
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

	err := manager.DeleteProvider(ctx, "tenant1", "prov-1")
	require.Error(t, err)
	var grantErr *ProviderDeleteGrantError
	require.ErrorAs(t, err, &grantErr)
	assert.True(t, grantErr.Undecided)
	assert.NotContains(t, err.Error(), "store unavailable")
	requireErrorCode(t, err, dberrors.ErrForbidden)

	_, err = providers.GetProvider(ctx, "tenant1", "prov-1")
	assert.NoError(t, err)
}

// withEveryGrant binds a decider that grants every permission, standing for
// a host that decides its own calls.
func withEveryGrant(ctx context.Context) context.Context {
	return WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })
}

// TestDeleteProvider_ProviderThatCanGainLinksTakesRolesAssign pins that a
// provider able to gain links takes roles:assign even with none seen: another
// manager sharing the stores can write a link between the link check and the
// removal, and that link must not be removed without the grant.
func TestDeleteProvider_ProviderThatCanGainLinksTakesRolesAssign(t *testing.T) {
	now := time.Now()
	providers := NewMemoryProviderStorage()
	links := NewMemoryFederationStorage()
	managerA := newIncarnationTestManager(t, providers, links, now)
	managerB := newIncarnationTestManager(t, providers, links, now)
	ctx := context.Background()

	t.Run("linking allowed, no links", func(t *testing.T) {
		provider := linksTestProvider("tenant1", "prov-open")
		provider.AllowLinking, provider.AutoProvision = true, false
		require.NoError(t, providers.CreateProvider(ctx, provider))

		denied := &grantRecorder{}
		err := managerA.DeleteProvider(WithCallerGrantDecider(ctx, denied.decide), "tenant1", "prov-open")
		var grantErr *ProviderDeleteGrantError
		require.ErrorAs(t, err, &grantErr)
		assert.Equal(t, "prov-open", grantErr.ProviderID)
		assert.Equal(t, "roles:assign", grantErr.Permission)
		assert.False(t, grantErr.Undecided)
		assert.Equal(t, []string{"roles:assign"}, denied.asked)
		_, err = managerB.GetProvider(ctx, "tenant1", "prov-open")
		require.NoError(t, err, "a refused delete keeps the provider")

		require.NoError(t, managerA.DeleteProvider(withRolesAssign(ctx), "tenant1", "prov-open"))
		_, err = providers.GetProvider(ctx, "tenant1", "prov-open")
		assert.Error(t, err, "an allowed delete removes the provider")
	})

	t.Run("neither linking nor auto-provisioning, no links", func(t *testing.T) {
		provider := linksTestProvider("tenant1", "prov-closed")
		provider.AllowLinking, provider.AutoProvision = false, false
		require.NoError(t, providers.CreateProvider(ctx, provider))

		denied := &grantRecorder{}
		require.NoError(t, managerA.DeleteProvider(WithCallerGrantDecider(ctx, denied.decide), "tenant1", "prov-closed"))
		assert.Empty(t, denied.asked)
		_, err := providers.GetProvider(ctx, "tenant1", "prov-closed")
		assert.Error(t, err, "an allowed delete removes the provider")
	})
}

// TestDeleteProvider_GrantDecidedBeforeMarker pins that a provider able to
// gain links has roles:assign decided before the deletion marker is set: a
// caller without the grant never marks the provider, so it cannot block the
// provider's link writes and logins, and the provider's stored record is not
// written at all.
func TestDeleteProvider_GrantDecidedBeforeMarker(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		allowLinking, autoProvision bool
	}{
		{name: "linking allowed", allowLinking: true},
		{name: "auto-provisioning", autoProvision: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			providers := NewMemoryProviderStorage()
			manager := newIncarnationTestManager(t, providers, NewMemoryFederationStorage(), time.Now())
			ctx := context.Background()
			provider := linksTestProvider("tenant1", "prov-1")
			provider.AllowLinking, provider.AutoProvision = tc.allowLinking, tc.autoProvision
			require.NoError(t, providers.CreateProvider(ctx, provider))
			before, err := providers.GetProvider(ctx, "tenant1", "prov-1")
			require.NoError(t, err)

			var markedAtDecision []bool
			decide := func(ctx context.Context, _, _ string) error {
				stored, err := providers.GetProvider(ctx, "tenant1", "prov-1")
				require.NoError(t, err)
				markedAtDecision = append(markedAtDecision, stored.DeletePending)
				return errors.New("denied")
			}
			err = manager.DeleteProvider(WithCallerGrantDecider(ctx, decide), "tenant1", "prov-1")
			var grantErr *ProviderDeleteGrantError
			require.ErrorAs(t, err, &grantErr)
			assert.Equal(t, []bool{false}, markedAtDecision, "the grant is decided before the marker")

			after, err := providers.GetProvider(ctx, "tenant1", "prov-1")
			require.NoError(t, err)
			assert.False(t, after.DeletePending)
			assert.Equal(t, before, after, "a refused delete does not write the provider")
		})
	}
}

// TestDeleteProvider_GrantingDeciderHoldsRolesAssign pins that a context
// whose bound decider grants roles:assign deletes a linked provider.
func TestDeleteProvider_GrantingDeciderHoldsRolesAssign(t *testing.T) {
	links := NewMemoryFederationStorage()
	manager, providers, _ := newLinksTestManager(t, links)
	ctx := withEveryGrant(context.Background())
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))
	require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))

	require.NoError(t, manager.DeleteProvider(ctx, "tenant1", "prov-1"))

	_, err := links.GetLink(ctx, "link-1")
	assert.ErrorIs(t, err, ErrLinkNotFound)
}

// TestRequireCallerGrant pins the context-bound caller grant decision: it
// fails closed with no decider bound, a nil decider binds nothing, and the
// in-process marker holds every grant.
func TestRequireCallerGrant(t *testing.T) {
	ctx := context.Background()

	err := RequireCallerGrant(ctx, "roles", "assign")
	var undecidable *CallerGrantUndecidableError
	require.ErrorAs(t, err, &undecidable)
	assert.Equal(t, "roles:assign", undecidable.Permission)

	require.ErrorAs(t, RequireCallerGrant(WithCallerGrantDecider(ctx, nil), "roles", "assign"), &undecidable)

	denied := errors.New("denied")
	err = RequireCallerGrant(WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return denied }), "roles", "assign")
	assert.ErrorIs(t, err, denied)
}

// memoryLinks returns a fresh in-memory link store.
func memoryLinks() FederationStorage { return NewMemoryFederationStorage() }

// storeLegacyProvider writes p into the in-memory provider store as stored
// data, without validating it, as a provider stored before a later rule.
func storeLegacyProvider(providers *MemoryProviderStorage, p *ExternalProvider) {
	providers.mu.Lock()
	defer providers.mu.Unlock()
	stored := *p
	providers.providers[makeKey(p.TenantID, p.ID)] = &stored
	providers.providersByName[makeKey(p.TenantID, p.Name)] = &stored
}

// TestDeleteProvider_LegacyProviderIsDeleted pins that a stored provider
// which no longer passes validation (linking allowed with no email domain
// allowlist) can still be deleted, and that a refused delete clears its
// deletion marker.
func TestDeleteProvider_LegacyProviderIsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		granted bool
	}{
		{name: "granted", granted: true},
		{name: "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links := NewMemoryFederationStorage()
			manager, providers, _ := newLinksTestManager(t, links)
			ctx := context.Background()
			legacy := linksTestProvider("tenant1", "prov-legacy")
			legacy.AllowLinking = true
			legacy.AllowedEmailDomains = nil
			require.Error(t, legacy.Validate(), "the stored provider no longer validates")
			storeLegacyProvider(providers, legacy)
			require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 701, "link-legacy", "prov-legacy", "ext-legacy")))
			if tc.granted {
				ctx = withRolesAssign(ctx)
			}

			err := manager.DeleteProvider(ctx, "tenant1", "prov-legacy")

			stored, getErr := providers.GetProvider(ctx, "tenant1", "prov-legacy")
			if tc.granted {
				require.NoError(t, err)
				assert.Error(t, getErr, "a granted delete removes the legacy provider")
				return
			}
			require.Error(t, err)
			var grantErr *ProviderDeleteGrantError
			require.ErrorAs(t, err, &grantErr, "the delete is refused for the grant, not for the stored data")
			require.NoError(t, getErr, "a refused delete keeps the provider")
			assert.False(t, stored.DeletePending, "a refused delete clears its marker")
		})
	}
}

// blockingCreateLinkStore holds each CreateLink until release is closed,
// after signalling entered.
type blockingCreateLinkStore struct {
	FederationStorage
	entered chan struct{}
	release chan struct{}
}

func (b *blockingCreateLinkStore) CreateLink(ctx context.Context, link *FederatedIdentity) error {
	close(b.entered)
	<-b.release
	return b.FederationStorage.CreateLink(ctx, link)
}

// countingRemovalLinkStore counts provider-wide link removals.
type countingRemovalLinkStore struct {
	*MemoryFederationStorage
	removals atomic.Int32
}

func (c *countingRemovalLinkStore) DeleteLinksForProvider(ctx context.Context, tenantID, providerID string, created time.Time) ([]*FederatedIdentity, error) {
	c.removals.Add(1)
	return c.MemoryFederationStorage.DeleteLinksForProvider(ctx, tenantID, providerID, created)
}

// TestDeleteProvider_LinkWrittenAfterCheckIsNotRemovedWithoutGrant pins
// that a delete without roles:assign removes no account links: a link
// writer on another server that passed its provider check before the
// deletion marker and commits after the delete's link check keeps its link
// (stamped with the deleted incarnation, it never resolves), and the
// ungranted caller never removes it.
func TestDeleteProvider_LinkWrittenAfterCheckIsNotRemovedWithoutGrant(t *testing.T) {
	shared := NewMemoryFederationStorage()
	providers := NewMemoryProviderStorage()
	newManager := func(links FederationStorage) *DefaultFederationManager {
		manager, err := NewFederationManager(
			WithProviderStorage(providers),
			WithLinkStorage(links),
			WithStateStorage(NewMemoryStateStorage()),
			WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{
				UserStorage: newMockUserStorage(),
				RoleStorage: newMockRoleStorage(),
			})),
			WithFederationAuditLogger(newFederationTestAuditLogger()),
		)
		require.NoError(t, err)
		return manager
	}
	blocking := &blockingCreateLinkStore{FederationStorage: shared, entered: make(chan struct{}), release: make(chan struct{})}
	counting := &countingRemovalLinkStore{MemoryFederationStorage: shared}
	writer := newManager(blocking)
	deleter := newManager(counting)

	ctx := context.Background()
	// A provider that can gain links takes roles:assign on every delete;
	// this one cannot, so the delete runs ungranted while a writer that
	// passed its provider check commits a link.
	race := linksTestProvider("tenant1", "prov-race")
	race.AllowLinking, race.AutoProvision = false, false
	require.NoError(t, providers.CreateProvider(ctx, race))
	provider, err := providers.GetProvider(ctx, "tenant1", "prov-race")
	require.NoError(t, err)

	link := testLink("tenant1", 801, "link-race", "prov-race", "ext-race")
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- writer.createLinkForCurrentProvider(ctx, "tenant1", provider, "iam.federation.link", link)
	}()
	<-blocking.entered

	require.NoError(t, deleter.DeleteProvider(ctx, "tenant1", "prov-race"),
		"no link is stored when the ungranted delete checks")

	close(blocking.release)
	// The writer's own recheck after its write (#2882) finds the provider
	// gone, refuses the login and withdraws its link itself.
	requireLinkRefusedProviderChanged(t, <-writeDone)

	assert.Zero(t, counting.removals.Load(), "an ungranted delete removes no links")
	_, err = shared.GetLink(ctx, "link-race")
	assert.ErrorIs(t, err, ErrLinkNotFound, "the refused writer leaves no link behind")
}

// crossTenantProviderStorage answers a fixed provider record for every
// GetProvider, whichever tenant the caller asked for.
type crossTenantProviderStorage struct {
	*MemoryProviderStorage
	answer *ExternalProvider
}

func (s *crossTenantProviderStorage) GetProvider(_ context.Context, _, _ string) (*ExternalProvider, error) {
	return s.answer, nil
}

func TestDeleteProvider_RefusesProviderOfAnotherTenant(t *testing.T) {
	ctx := withRolesAssign(context.Background())
	mem := NewMemoryProviderStorage()
	acmeP := linksTestProvider("acme", "p1")
	globexP := linksTestProvider("globex", "p1")
	require.NoError(t, mem.CreateProvider(ctx, acmeP))
	require.NoError(t, mem.CreateProvider(ctx, globexP))
	links := NewMemoryFederationStorage()
	for _, l := range []*FederatedIdentity{
		testLink("acme", 1, "la", "p1", "ext-a"),
		testLink("globex", 2, "lg", "p1", "ext-g"),
	} {
		require.NoError(t, links.CreateLink(ctx, l))
	}
	manager, err := NewFederationManager(
		WithProviderStorage(&crossTenantProviderStorage{MemoryProviderStorage: mem, answer: globexP}),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		})),
	)
	require.NoError(t, err)

	err = manager.DeleteProvider(ctx, "acme", "p1")
	require.ErrorIs(t, err, ErrProviderNotFound)

	for _, tenant := range []string{"acme", "globex"} {
		linked, err := links.HasLinksForProvider(ctx, tenant, "p1")
		require.NoError(t, err)
		assert.True(t, linked, "the links of %s must stay", tenant)
		_, err = mem.GetProvider(ctx, tenant, "p1")
		require.NoError(t, err, "the provider record of %s must stay", tenant)
	}
}

func TestBackendDeleteLinksForProvider_SkipsLinkOfAnotherTenant(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	links := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	l1 := testLink("acme", 40001, "l1", "p1", "ext-1")
	require.NoError(t, links.CreateLink(ctx, l1))
	data, err := kv.Get(ctx, linkRecKey(l1.ID))
	require.NoError(t, err)
	var rec FederatedIdentity
	require.NoError(t, json.Unmarshal(data, &rec))
	rec.TenantID = "globex"
	data, err = json.Marshal(&rec)
	require.NoError(t, err)
	require.NoError(t, kv.Put(ctx, linkRecKey(l1.ID), data))

	removed, err := links.DeleteLinksForProvider(ctx, "acme", "p1", time.Time{})
	require.NoError(t, err)
	assert.Empty(t, removed)
	_, err = kv.Get(ctx, linkRecKey(l1.ID))
	require.NoError(t, err, "a record of another tenant must not be removed")
}
