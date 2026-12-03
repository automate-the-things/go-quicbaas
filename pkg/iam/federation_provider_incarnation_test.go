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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// hookedLinkStore is an in-memory link store that runs beforeCreate once,
// on the first CreateLink, before the link is written.
type hookedLinkStore struct {
	*MemoryFederationStorage
	beforeCreate func()
}

func (h *hookedLinkStore) CreateLink(ctx context.Context, link *FederatedIdentity) error {
	if hook := h.beforeCreate; hook != nil {
		h.beforeCreate = nil
		hook()
	}
	return h.MemoryFederationStorage.CreateLink(ctx, link)
}

// newIncarnationTestManager builds a federation manager over shared provider
// and link stores with its own clock.
func newIncarnationTestManager(t *testing.T, providers ProviderStorage, links FederationStorage, now time.Time) *DefaultFederationManager {
	t.Helper()
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		})),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
		WithFederationClock(func() time.Time { return now }),
	)
	require.NoError(t, err)
	return manager
}

// TestFederationManager_LinkForDeletedProviderIncarnationNeverResolves pins
// that a link written on one manager for a provider that another manager
// deleted and registered again under the same ID, between the first
// manager's provider check and its link write, never resolves under the new
// provider. A link made for the current provider, and a link made before
// links recorded their provider, still resolve.
func TestFederationManager_LinkForDeletedProviderIncarnationNeverResolves(t *testing.T) {
	ctx := WithInProcessCaller(context.Background())
	providers := NewMemoryProviderStorage()
	links := &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
	nowA := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowB := nowA.Add(time.Minute)
	mgrA := newIncarnationTestManager(t, providers, links, nowA)
	mgrB := newIncarnationTestManager(t, providers, links, nowB)

	p1 := linksTestProvider("acme", "p")
	require.NoError(t, mgrA.RegisterProvider(ctx, p1))

	links.beforeCreate = func() {
		require.NoError(t, mgrB.DeleteProvider(ctx, "acme", "p"))
		require.NoError(t, mgrB.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	}
	require.NoError(t, mgrA.createLinkForCurrentProvider(ctx, "acme", p1, "test", &FederatedIdentity{
		ID: "l-1", UserID: 7, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1", Created: nowA, Updated: nowA,
	}))

	p2, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.False(t, p2.Created.Equal(p1.Created), "the replacement is another incarnation")

	stale, err := mgrB.linkByExternal(ctx, p2, "ext-1")
	assert.ErrorIs(t, err, ErrLinkNotFound, "a link made for the deleted provider does not resolve under its replacement")
	assert.Nil(t, stale)

	t.Run("current incarnation", func(t *testing.T) {
		require.NoError(t, mgrB.createLinkForCurrentProvider(ctx, "acme", p2, "test", &FederatedIdentity{
			ID: "l-2", UserID: 8, TenantID: "acme", ProviderID: "p", ExternalID: "ext-2", Created: nowB, Updated: nowB,
		}))
		link, err := mgrB.linkByExternal(ctx, p2, "ext-2")
		require.NoError(t, err)
		assert.Equal(t, "l-2", link.ID)
	})

	t.Run("legacy link without provider stamp", func(t *testing.T) {
		require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
			ID: "l-3", UserID: 9, TenantID: "acme", ProviderID: "p", ExternalID: "ext-3", Created: nowB, Updated: nowB,
		}))
		link, err := mgrB.linkByExternal(ctx, p2, "ext-3")
		require.NoError(t, err)
		assert.Equal(t, "l-3", link.ID)
	})

	t.Run("legacy link keeps its subject", func(t *testing.T) {
		err := mgrB.createLinkForCurrentProvider(ctx, "acme", p2, "test", &FederatedIdentity{
			ID: "l-5", UserID: 11, TenantID: "acme", ProviderID: "p", ExternalID: "ext-3", Created: nowB, Updated: nowB,
		})
		require.Error(t, err, "an unstamped link may be current and is not replaced")
		link, err := mgrB.linkByExternal(ctx, p2, "ext-3")
		require.NoError(t, err)
		assert.Equal(t, "l-3", link.ID)
	})

	t.Run("same subject under the replacement", func(t *testing.T) {
		require.NoError(t, mgrB.createLinkForCurrentProvider(ctx, "acme", p2, "test", &FederatedIdentity{
			ID: "l-4", UserID: 10, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1", Created: nowB, Updated: nowB,
		}), "the stale link of the deleted provider does not hold the subject")
		link, err := mgrB.linkByExternal(ctx, p2, "ext-1")
		require.NoError(t, err)
		assert.Equal(t, "l-4", link.ID)
		assert.Equal(t, uint64(10), link.UserID)

		_, err = links.GetLink(ctx, "l-1")
		assert.ErrorIs(t, err, ErrLinkNotFound, "the stale link is removed")
		userLinks, err := links.GetLinksByUser(ctx, 7)
		require.NoError(t, err)
		assert.Empty(t, userLinks)
	})
}

// The backend store releases the subject of a stale-incarnation link the
// same way: the current link replaces it.
func TestBackendLinkStore_StaleIncarnationLinkReplaced(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	links := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(WithInProcessCaller(context.Background()), "acme")
	nowA := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowB := nowA.Add(time.Minute)
	providers := NewMemoryProviderStorage()
	mgr := newIncarnationTestManager(t, providers, links, nowB)

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	cur, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)

	require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
		ID: "l-old", UserID: 7, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1",
		ProviderCreated: cur.Created.Add(-time.Hour), Created: nowA, Updated: nowA,
	}))
	require.NoError(t, mgr.createLinkForCurrentProvider(ctx, "acme", cur, "test", &FederatedIdentity{
		ID: "l-new", UserID: 10, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1", Created: nowB, Updated: nowB,
	}))
	link, err := mgr.linkByExternal(ctx, cur, "ext-1")
	require.NoError(t, err)
	assert.Equal(t, uint64(10), link.UserID)
}

// TestStaleIncarnationCleanup_LinkOfAnotherTenantSurvives checks that the
// stale-link cleanup a login runs stays in the login's tenant: a link of
// another tenant under the same provider and subject is left in place even
// when its provider incarnation differs, and the login does not bind.
func TestStaleIncarnationCleanup_LinkOfAnotherTenantSurvives(t *testing.T) {
	ctx := WithInProcessCaller(context.Background())
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	providers := NewMemoryProviderStorage()
	links := NewMemoryFederationStorage()
	mgr := newIncarnationTestManager(t, providers, links, now)

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	cur, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)

	require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
		ID: "l-other", UserID: 7, TenantID: "other", ProviderID: "p", ExternalID: "ext-1",
		ProviderCreated: cur.Created.Add(-time.Hour), Created: now, Updated: now,
	}))

	err = mgr.createLinkForCurrentProvider(ctx, "acme", cur, "test", &FederatedIdentity{
		ID: "l-new", UserID: 10, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1", Created: now, Updated: now,
	})
	require.Error(t, err, "the login must not bind over another tenant's link")

	got, err := links.GetLink(ctx, "l-other")
	require.NoError(t, err, "another tenant's link must survive the stale-link cleanup")
	assert.Equal(t, "other", got.TenantID)
	assert.Equal(t, uint64(7), got.UserID)
	_, err = links.GetLink(ctx, "l-new")
	require.ErrorIs(t, err, ErrLinkNotFound)
}

// A user's link of a deleted incarnation of the provider does not count as a
// link to the current provider, so LinkAccount links the user again.
func TestLinkAccount_StaleIncarnationLinkOfUserDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	providers := NewMemoryProviderStorage()
	links := NewMemoryFederationStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, links)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"ext-abc","email":"u@example.com","email_verified":true,"name":"U"}`))
	}))
	t.Cleanup(srv.Close)

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-link"
	provider.UserInfoURL = srv.URL
	provider.ApplyDefaults()
	loaded := persistTestProvider(t, providers, provider)
	user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{ID: "user-link", Email: "u@example.com", Username: "ulink"})
	require.NoError(t, err)

	now := time.Now()
	require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
		ID: "l-old", UserID: user.ID, TenantID: "tenant1", ProviderID: loaded.ID, ExternalID: "ext-old",
		ProviderCreated: loaded.Created.Add(-time.Hour), Created: now, Updated: now,
	}))

	require.NoError(t, manager.LinkAccount(ctx, user.ID, "tenant1", loaded.ID, "ext-token"))
	link, err := manager.linkByExternal(ctx, loaded, "ext-abc")
	require.NoError(t, err)
	assert.Equal(t, user.ID, link.UserID)

	// Unlinking removes every link of the user to the provider, the stale
	// incarnation's and the new one, so the subject no longer resolves.
	require.NoError(t, manager.UnlinkAccount(ctx, user.ID, "tenant1", loaded.ID))
	userLinks, err := links.GetLinksByUser(ctx, user.ID)
	require.NoError(t, err)
	for _, l := range userLinks {
		assert.NotEqual(t, loaded.ID, l.ProviderID, "link %s to the provider survived the unlink", l.ID)
	}
	_, err = manager.linkByExternal(ctx, loaded, "ext-abc")
	require.ErrorIs(t, err, ErrLinkNotFound)
}
