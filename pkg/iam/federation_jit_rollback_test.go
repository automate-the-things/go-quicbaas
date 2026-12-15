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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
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

var errOnceFailKV = errors.New("test kv: put failed")

// onceFailKV fails the first Put of a key under prefix, then behaves.
type onceFailKV struct {
	interfaces.KVStore
	prefix string
	failed bool
}

func (k *onceFailKV) Put(ctx context.Context, key string, value []byte) error {
	if !k.failed && strings.HasPrefix(key, k.prefix) {
		k.failed = true
		return errOnceFailKV
	}
	return k.KVStore.Put(ctx, key, value)
}

// PutIfAbsent is the store's guarded create; it fails once like Put.
func (k *onceFailKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if !k.failed && strings.HasPrefix(key, k.prefix) {
		k.failed = true
		return false, errOnceFailKV
	}
	return k.KVStore.(linkIndexReserver).PutIfAbsent(ctx, key, value)
}

func (k *onceFailKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).CompareAndSwap(ctx, key, expected, next)
}

func TestJITLinkWriteFailsPartway_RollbackLeavesNoLinkAndRetrySucceeds(t *testing.T) {
	ctx := context.Background()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	fail := &onceFailKV{KVStore: kv, prefix: keyPrefixLinkUserIdx}
	links := NewBackendFederationStorage(fail)
	providers := NewMemoryProviderStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, links)

	provider := createTestProvider("acme", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-jit-partial"
	provider.AutoProvision = true
	provider.AllowLinking = false
	loaded := persistTestProvider(t, providers, provider)

	claims := map[string]interface{}{
		"sub":            "jit-partial",
		"email":          "jitp@example.com",
		"email_verified": true,
	}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "acme"}

	_, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.Error(t, err, "the login whose link write failed partway fails")
	require.True(t, fail.failed)
	_, err = identityStore.GetUserByEmail(ctx, "acme", "jitp@example.com")
	require.Error(t, err, "the failed login leaves no provisioned user")

	res, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.NoError(t, err, "a second login with the same subject provisions the user")
	require.NotNil(t, res)
	user, err := identityStore.GetUserByEmail(ctx, "acme", "jitp@example.com")
	require.NoError(t, err)

	// Every link record and index entry left belongs to the provisioned
	// user; none points at the rolled-back one.
	tctx := withTenant(ctx, "acme")
	records := map[string]uint64{}
	require.NoError(t, kv.Scan(tctx, keyPrefixLinkRec, func(_ string, v []byte) error {
		var l FederatedIdentity
		if err := json.Unmarshal(v, &l); err != nil {
			return err
		}
		records[l.ID] = l.UserID
		return nil
	}))
	require.Len(t, records, 1, "one link record is left")
	for id, uid := range records {
		assert.Equal(t, user.ID, uid, "link %s belongs to the provisioned user", id)
	}
	require.NoError(t, kv.Scan(tctx, linkExternalIdxProviderPrefix(loaded.ID), func(k string, v []byte) error {
		uid, ok := records[string(v)]
		assert.True(t, ok, "external index %s points at a link record", k)
		assert.Equal(t, user.ID, uid, "external index %s points at the provisioned user", k)
		return nil
	}))
	require.NoError(t, kv.Scan(tctx, keyPrefixLinkUserIdx, func(k string, v []byte) error {
		uid, ok := records[string(v)]
		assert.True(t, ok, "user index %s points at a link record", k)
		assert.Equal(t, user.ID, uid, "user index %s points at the provisioned user", k)
		return nil
	}))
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
