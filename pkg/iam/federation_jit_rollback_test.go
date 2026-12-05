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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
