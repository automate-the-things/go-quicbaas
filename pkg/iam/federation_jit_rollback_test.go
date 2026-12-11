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

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// A JIT login whose link write is refused because the provider changed while
// the user was provisioned leaves no user behind, so a retry through the
// current provider can provision the user again and link it.
func TestJITRefusedAtLinkWrite_RemovesUserAndRetrySucceeds(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		change func(ProviderStorage, *ExternalProvider) error
		retry  bool
	}{
		{"recreated", func(p ProviderStorage, loaded *ExternalProvider) error {
			return recreateProvider(ctx, p, loaded)
		}, true},
		{"deleted", func(p ProviderStorage, loaded *ExternalProvider) error {
			return p.DeleteProvider(ctx, loaded.TenantID, loaded.ID)
		}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := NewMemoryProviderStorage()
			wrapper := &changingProviderStorage{ProviderStorage: inner}
			links := NewMemoryFederationStorage()
			manager, identityStore, _ := newKeyTestManager(t, wrapper, links)

			provider := createTestProvider("tenant1", "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-jit"
			provider.AutoProvision = true
			provider.AllowLinking = false
			loaded := persistTestProvider(t, inner, provider)
			// The JIT flow reads the provider twice; the change runs in the
			// second read, the check just before the link write.
			wrapper.changeAt = 2
			wrapper.change = func(context.Context) error { return tc.change(inner, loaded) }

			claims := map[string]interface{}{
				"sub":            "jit-user",
				"email":          "jit@example.com",
				"email_verified": true,
			}
			state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}

			_, err := manager.processAuthentication(ctx, loaded, claims, state)
			requireProviderChanged(t, err)
			require.True(t, wrapper.changed)

			_, err = identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
			require.Error(t, err, "the refused login leaves no provisioned user")

			if !tc.retry {
				return
			}
			replacement, err := inner.GetProvider(ctx, "tenant1", loaded.ID)
			require.NoError(t, err)
			wrapper.changeAt = 0
			res, err := manager.processAuthentication(ctx, replacement, claims, state)
			require.NoError(t, err, "the retry through the replacement provider logs in")
			require.NotNil(t, res)

			user, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
			require.NoError(t, err)
			link, err := manager.linkByExternal(ctx, replacement, "jit-user")
			require.NoError(t, err)
			require.Equal(t, user.ID, link.UserID)
		})
	}
}

// TestJITRefusedLink_KeepsUserLinkedByConcurrentLogin pins that a JIT login
// whose link write is refused keeps the provisioned user when a concurrent
// login has linked that user in the meantime.
func TestJITRefusedLink_KeepsUserLinkedByConcurrentLogin(t *testing.T) {
	ctx := context.Background()
	providers := NewMemoryProviderStorage()
	links := &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
	manager, identityStore, _ := newKeyTestManager(t, providers, links)

	provider := createTestProvider("tenant1", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-jit"
	provider.AutoProvision = true
	provider.AllowLinking = false
	loaded := persistTestProvider(t, providers, provider)

	var hookErr error
	ran := false
	links.beforeCreate = func() {
		if ran {
			return
		}
		ran = true
		user, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
		if err != nil {
			hookErr = err
			return
		}
		now := time.Now()
		hookErr = links.MemoryFederationStorage.CreateLink(ctx, &FederatedIdentity{
			ID: "l-winner", UserID: user.ID, TenantID: "tenant1", ProviderID: loaded.ID,
			ExternalID: "jit-user", ProviderCreated: loaded.Created, Created: now, Updated: now,
		})
	}

	claims := map[string]interface{}{"sub": "jit-user", "email": "jit@example.com", "email_verified": true}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
	_, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.Error(t, err)
	require.True(t, ran)
	require.NoError(t, hookErr)

	user, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
	require.NoError(t, err, "the user another login linked must stay")
	winner, err := links.GetLink(ctx, "l-winner")
	require.NoError(t, err)
	assert.Equal(t, user.ID, winner.UserID)
}

// A JIT-provisioned user stays pending until its own link is written, and a
// pending user is no link target, so no other login can link a user the JIT
// login may still remove.
func TestJITProvisioning_PendingUntilLinked(t *testing.T) {
	ctx := context.Background()

	t.Run("pending user is refused as a link target", func(t *testing.T) {
		pending := User{ID: 42, TenantID: "acme", Email: "alice@acme.com", Lifecycle: LifecyclePending}
		err := testLinkGuard(plainLinkDirectory(&pending), NewMemoryMFAStorage(), stubLinkLister{}).CheckLinkTarget(ctx, "acme", &pending)
		var refusal *linkTargetRefusalError
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, linkRefusalUnresolvable, refusal.Reason)

		active := pending
		active.Lifecycle = LifecycleActive
		require.NoError(t, testLinkGuard(plainLinkDirectory(&active), NewMemoryMFAStorage(), stubLinkLister{}).CheckLinkTarget(ctx, "acme", &active))
	})

	t.Run("completed JIT login leaves the user active", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		links := &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
		manager, identityStore, _ := newKeyTestManager(t, providers, links)

		provider := createTestProvider("tenant1", "okta")
		provider.ApplyDefaults()
		provider.ID = "provider-jit"
		provider.AutoProvision = true
		provider.AllowLinking = false
		loaded := persistTestProvider(t, providers, provider)

		var atLinkWrite Lifecycle
		var hookErr error
		links.beforeCreate = func() {
			user, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
			if err != nil {
				hookErr = err
				return
			}
			atLinkWrite = user.Lifecycle
		}

		claims := map[string]interface{}{"sub": "jit-user", "email": "jit@example.com", "email_verified": true}
		state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
		res, err := manager.processAuthentication(ctx, loaded, claims, state)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NoError(t, hookErr)
		assert.Equal(t, LifecyclePending, atLinkWrite, "the user is pending while its link is written")

		user, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
		require.NoError(t, err)
		assert.Equal(t, LifecycleActive, user.Lifecycle, "the linked user is active")
	})
}

// TestJITUserIndexWriteFails_RollbackLeavesNoLinkAndRetrySucceeds pins that a
// JIT login whose link write fails at its last step (the user index, after
// the record and the external index are written) leaves neither the user nor
// the link behind, so the next login provisions and links again.
func TestJITUserIndexWriteFails_RollbackLeavesNoLinkAndRetrySucceeds(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	fail.failOn("Put", keyPrefixLinkUserIdx)
	providers := NewMemoryProviderStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, store)

	provider := createTestProvider("acme", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-jit"
	provider.AutoProvision = true
	provider.AllowLinking = false
	loaded := persistTestProvider(t, providers, provider)

	claims := map[string]interface{}{
		"sub":            "jit-user",
		"email":          "jit@example.com",
		"email_verified": true,
	}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "acme"}

	_, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.Error(t, err, "a failed user-index write refuses the login")

	_, err = store.GetLinkByExternal(ctx, loaded.ID, "jit-user")
	require.Error(t, err)
	require.True(t, dberrors.IsNotFound(err), "the failed write leaves no link: %v", err)
	_, err = identityStore.GetUserByEmail(ctx, "acme", "jit@example.com")
	require.Error(t, err, "the failed login leaves no provisioned user")

	fail.failOn("", "")
	res, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.NoError(t, err, "the retry logs in")
	require.NotNil(t, res)
	user, err := identityStore.GetUserByEmail(ctx, "acme", "jit@example.com")
	require.NoError(t, err)
	link, err := manager.linkByExternal(ctx, loaded, "jit-user")
	require.NoError(t, err)
	require.Equal(t, user.ID, link.UserID)
}
