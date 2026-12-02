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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
}
