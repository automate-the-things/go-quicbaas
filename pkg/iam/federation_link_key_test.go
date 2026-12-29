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
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// persistTestProvider stores provider and returns the stored copy, which
// carries the Created time the store assigned.
func persistTestProvider(t *testing.T, storage ProviderStorage, provider *ExternalProvider) *ExternalProvider {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, storage.CreateProvider(ctx, provider))
	stored, err := storage.GetProvider(ctx, provider.TenantID, provider.ID)
	require.NoError(t, err)
	return stored
}

// newKeyTestManager builds a federation manager over the given provider and
// link stores and returns its identity store.
func newKeyTestManager(t *testing.T, providers ProviderStorage, links FederationStorage) (*DefaultFederationManager, *IdentityStore, *federationTestAuditLogger) {
	t.Helper()
	identityStore := NewIdentityStore(IdentityStoreOptions{
		UserStorage: newMockUserStorage(),
		RoleStorage: newMockRoleStorage(),
	})
	audit := newFederationTestAuditLogger()
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(identityStore),
		WithFederationAuditLogger(audit),
		WithFederationLinkTargetGuard(accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}),
		WithFederationHTTPClient(loopbackIdPTestClient()),
	)
	require.NoError(t, err)
	return manager, identityStore, audit
}

// pairLinkStore is the link-store surface the pair-isolation tests drive.
type pairLinkStore interface {
	FederationStorage
	ProviderLinkRemover
	ProviderLinkStorage
}

// foreignLinkStore is a link store whose external lookup always returns
// foreign, whatever pair is asked for. Every other verb is the wrapped
// in-memory store's.
type foreignLinkStore struct {
	*MemoryFederationStorage
	foreign *FederatedIdentity
}

func (s *foreignLinkStore) GetLinkByExternal(context.Context, string, string) (*FederatedIdentity, error) {
	l := *s.foreign
	return &l, nil
}

// TestLinkExternalKeys_DistinctPairsDistinctKeys pins that the external-id
// index keys of both stores are distinct for distinct (provider, external)
// pairs, including IDs that contain the separators, and that the legacy
// backend key is the one that does not keep them apart.
func TestLinkExternalKeys_DistinctPairsDistinctKeys(t *testing.T) {
	pairs := []struct {
		a, b [2]string
	}{
		{[2]string{"a", "b/c"}, [2]string{"a/b", "c"}},
		{[2]string{"a:b", "c"}, [2]string{"a", "b:c"}},
		{[2]string{"1:a", "b"}, [2]string{"1", "a:b"}},
		{[2]string{"a", "/b"}, [2]string{"a/", "b"}},
		{[2]string{"", "a/b"}, [2]string{"a", "b"}},
	}
	for _, p := range pairs {
		assert.NotEqual(t, linkExternalIdxKey(p.a[0], p.a[1]), linkExternalIdxKey(p.b[0], p.b[1]),
			"backend keys of %v and %v", p.a, p.b)
		assert.NotEqual(t, linkExternalKey("t", p.a[0], p.a[1]), linkExternalKey("t", p.b[0], p.b[1]),
			"memory keys of %v and %v", p.a, p.b)
	}

	// The legacy encoding joins the pair with "/", so these two pairs share
	// one legacy key; reads through it check the record's pair.
	assert.Equal(t, legacyLinkExternalIdxKey("a", "b/c"), legacyLinkExternalIdxKey("a/b", "c"))

	// The provider prefix of "a" does not cover the keys of "a/b".
	assert.Contains(t, linkExternalIdxKey("a", "b/c"), linkExternalIdxProviderPrefix("a"))
	assert.NotContains(t, linkExternalIdxKey("a/b", "c"), linkExternalIdxProviderPrefix("a"))
}

// TestLinkStores_ProviderPairIsolation pins, over both link stores, that the
// links of providers "a" and "a/b" with external IDs containing "/" resolve
// only through their own pair, and that the provider-wide verbs of one
// provider never reach the other's link.
func TestLinkStores_ProviderPairIsolation(t *testing.T) {
	cases := []struct {
		name  string
		store func() pairLinkStore
	}{
		{"memory", func() pairLinkStore { return NewMemoryFederationStorage() }},
		{"backend", func() pairLinkStore {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendFederationStorage(kv)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := tc.store()
			ctx := tenantctx.WithTenant(context.Background(), "acme")

			require.NoError(t, store.CreateLink(ctx, testLink("acme", 101, "l-short", "a", "b/c")))
			require.NoError(t, store.CreateLink(ctx, testLink("acme", 202, "l-long", "a/b", "c")))

			got, err := store.GetLinkByExternal(ctx, "a", "b/c")
			require.NoError(t, err)
			assert.Equal(t, uint64(101), got.UserID)
			assert.Equal(t, "a", got.ProviderID)

			got, err = store.GetLinkByExternal(ctx, "a/b", "c")
			require.NoError(t, err)
			assert.Equal(t, uint64(202), got.UserID)
			assert.Equal(t, "a/b", got.ProviderID)

			for _, pair := range [][2]string{{"a", "b"}, {"a", "c"}, {"a/b", "b/c"}, {"a/b/c", ""}, {"b", "c"}} {
				_, err := store.GetLinkByExternal(ctx, pair[0], pair[1])
				assert.ErrorIs(t, err, ErrLinkNotFound, "pair %v", pair)
			}

			for _, id := range []string{"a", "a/b"} {
				linked, err := store.HasLinksForProvider(ctx, "acme", id)
				require.NoError(t, err)
				assert.True(t, linked, "provider %s", id)
			}
			linked, err := store.HasLinksForProvider(ctx, "acme", "a/b/c")
			require.NoError(t, err)
			assert.False(t, linked)

			removed, err := store.DeleteLinksForProvider(ctx, "acme", "a", time.Time{})
			require.NoError(t, err)
			require.Len(t, removed, 1)
			assert.Equal(t, "a", removed[0].ProviderID)

			_, err = store.GetLinkByExternal(ctx, "a", "b/c")
			assert.ErrorIs(t, err, ErrLinkNotFound)
			got, err = store.GetLinkByExternal(ctx, "a/b", "c")
			require.NoError(t, err, "the other provider's link survives")
			assert.Equal(t, uint64(202), got.UserID)

			linked, err = store.HasLinksForProvider(ctx, "acme", "a")
			require.NoError(t, err)
			assert.False(t, linked)
		})
	}
}

// TestBackendLinkStore_LegacyExternalIndex pins that a link indexed under the
// legacy external-id key stays readable through its own pair only, keeps its
// pair taken, is left alone by verbs of the pair that shares its legacy key,
// and goes with its provider's links.
func TestBackendLinkStore_LegacyExternalIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	legacy := testLink("acme", 202, "l-legacy", "a/b", "c")
	require.NoError(t, store.CreateLink(ctx, legacy))

	// Move the index entry to the legacy key, as an older release wrote it.
	value, err := kv.Get(ctx, linkExternalIdxKey("a/b", "c"))
	require.NoError(t, err)
	require.NoError(t, kv.Delete(ctx, linkExternalIdxKey("a/b", "c")))
	legacyKey := legacyLinkExternalIdxKey("a/b", "c")
	require.NoError(t, kv.Put(ctx, legacyKey, value))

	got, err := store.GetLinkByExternal(ctx, "a/b", "c")
	require.NoError(t, err, "a legacy entry resolves through its own pair")
	assert.Equal(t, uint64(202), got.UserID)

	_, err = store.GetLinkByExternal(ctx, "a", "b/c")
	assert.ErrorIs(t, err, ErrLinkNotFound, "the pair sharing the legacy key resolves nothing")

	linked, err := store.HasLinksForProvider(ctx, "acme", "a")
	require.NoError(t, err)
	assert.False(t, linked, "another provider's legacy entry does not count")
	linked, err = store.HasLinksForProvider(ctx, "acme", "a/b")
	require.NoError(t, err)
	assert.True(t, linked)

	// The pair sharing the legacy key is free.
	short := testLink("acme", 101, "l-short", "a", "b/c")
	require.NoError(t, store.CreateLink(ctx, short))
	got, err = store.GetLinkByExternal(ctx, "a", "b/c")
	require.NoError(t, err)
	assert.Equal(t, uint64(101), got.UserID)

	// The legacy link's own pair is still taken.
	err = store.CreateLink(ctx, testLink("acme", 303, "l-dup", "a/b", "c"))
	requireErrorCode(t, err, dberrors.ErrAlreadyExists)
	var exists *LinkExternalExistsError
	require.ErrorAs(t, err, &exists)

	// Removing provider "a"'s links leaves the legacy link of "a/b".
	removed, err := store.DeleteLinksForProvider(ctx, "acme", "a", time.Time{})
	require.NoError(t, err)
	require.Len(t, removed, 1)
	assert.Equal(t, uint64(101), removed[0].UserID)
	_, err = kv.Get(ctx, legacyKey)
	require.NoError(t, err, "the legacy entry of another link is kept")

	// Deleting a link of the sharing pair leaves the legacy entry too.
	again := testLink("acme", 101, "l-short-2", "a", "b/c")
	require.NoError(t, store.CreateLink(ctx, again))
	require.NoError(t, store.DeleteLink(ctx, again.ID))
	_, err = kv.Get(ctx, legacyKey)
	require.NoError(t, err)
	got, err = store.GetLinkByExternal(ctx, "a/b", "c")
	require.NoError(t, err)
	assert.Equal(t, uint64(202), got.UserID)

	// Removing provider "a/b"'s links removes the legacy link and its entry.
	removed, err = store.DeleteLinksForProvider(ctx, "acme", "a/b", time.Time{})
	require.NoError(t, err)
	require.Len(t, removed, 1)
	assert.Equal(t, uint64(202), removed[0].UserID)
	_, err = kv.Get(ctx, legacyKey)
	assert.True(t, dberrors.IsNotFound(err), "the legacy entry is gone: %v", err)
	_, err = store.GetLinkByExternal(ctx, "a/b", "c")
	assert.ErrorIs(t, err, ErrLinkNotFound)
}

// TestBackendLinkStore_DeleteLinkRemovesOwnLegacyEntry pins that deleting a
// link indexed under the legacy key removes that entry.
func TestBackendLinkStore_DeleteLinkRemovesOwnLegacyEntry(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 202, "l-legacy", "a/b", "c")
	require.NoError(t, store.CreateLink(ctx, link))
	value, err := kv.Get(ctx, linkExternalIdxKey("a/b", "c"))
	require.NoError(t, err)
	require.NoError(t, kv.Delete(ctx, linkExternalIdxKey("a/b", "c")))
	require.NoError(t, kv.Put(ctx, legacyLinkExternalIdxKey("a/b", "c"), value))

	require.NoError(t, store.DeleteLink(ctx, link.ID))
	_, err = kv.Get(ctx, legacyLinkExternalIdxKey("a/b", "c"))
	assert.True(t, dberrors.IsNotFound(err), "the link's legacy entry is gone: %v", err)
}

// A node still on the old code reads only the legacy external index, so a
// link a new node writes must also appear under it, or the old node would
// bind the subject a second time.
func TestBackendFederationStorage_CreateLinkWritesLegacyIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 203, "l-new", "p", "subject")
	require.NoError(t, store.CreateLink(ctx, link))
	value, err := kv.Get(ctx, legacyLinkExternalIdxKey("p", "subject"))
	require.NoError(t, err, "the legacy entry is written")
	assert.Equal(t, link.ID, string(value), "the legacy entry names the link")

	require.NoError(t, store.DeleteLink(ctx, link.ID))
	_, err = kv.Get(ctx, legacyLinkExternalIdxKey("p", "subject"))
	assert.True(t, dberrors.IsNotFound(err), "DeleteLink removes the legacy entry: %v", err)
}

// A moved link is written under the destination's legacy entry, and the
// source's legacy entry is removed.
func TestBackendFederationStorage_UpdateLinkMovesLegacyIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 204, "l-move", "p", "before")
	require.NoError(t, store.CreateLink(ctx, link))
	moved := *link
	moved.ExternalID = "after"
	require.NoError(t, store.UpdateLink(ctx, &moved))

	value, err := kv.Get(ctx, legacyLinkExternalIdxKey("p", "after"))
	require.NoError(t, err, "the destination's legacy entry is written")
	assert.Equal(t, link.ID, string(value))
	_, err = kv.Get(ctx, legacyLinkExternalIdxKey("p", "before"))
	assert.True(t, dberrors.IsNotFound(err), "the source's legacy entry is removed: %v", err)
}

// A failed legacy write undoes the whole link, so no partial link holds the
// subject.
func TestCreateLink_FailedLegacyIndexUndoesLink(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	fail.failOn("Put", keyPrefixLinkExtLegacy)

	link := testLink("acme", 1, "l-legacy-fail", "p", "subject")
	require.ErrorIs(t, store.CreateLink(ctx, link), errLinkCoverKV)

	_, err := store.GetLinkByExternal(ctx, "p", "subject")
	assert.ErrorIs(t, err, ErrLinkNotFound, "the subject is not held")
	_, err = fail.Get(ctx, linkRecKey(link.ID))
	assert.True(t, dberrors.IsNotFound(err), "the record is removed: %v", err)
	_, err = fail.Get(ctx, linkUserIdxKey(link.UserID, link.ID))
	assert.True(t, dberrors.IsNotFound(err), "the user index is removed: %v", err)

	fail.failOn("", "")
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 1, "l-legacy-fail", "p", "subject")))
}

// TestFederationManager_LinkOfAnotherPairIsNoLink pins that a link store
// answer naming another provider or external ID is treated as no link by the
// lookup, the login path and LinkAccount.
func TestFederationManager_LinkOfAnotherPairIsNoLink(t *testing.T) {
	ctx := context.Background()

	t.Run("lookup", func(t *testing.T) {
		for _, foreign := range []*FederatedIdentity{
			testLink("tenant1", 999, "l-other-provider", "p1/x", "ext-1"),
			testLink("tenant1", 999, "l-other-external", "p1", "ext-2"),
		} {
			links := &foreignLinkStore{MemoryFederationStorage: NewMemoryFederationStorage(), foreign: foreign}
			manager, _, _ := newKeyTestManager(t, NewMemoryProviderStorage(), links)
			got, err := manager.linkByExternal(ctx, &ExternalProvider{ID: "p1"}, "ext-1")
			assert.ErrorIs(t, err, ErrLinkNotFound, "link %s", foreign.ID)
			assert.Nil(t, got)
		}
	})

	t.Run("login", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		links := &foreignLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}
		manager, identityStore, _ := newKeyTestManager(t, providers, links)

		victim, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
			Email:    "victim@example.com",
			Username: "victim",
		})
		require.NoError(t, err)
		links.foreign = testLink("tenant1", victim.ID, "l-victim", "other", "ext-1")

		provider := createTestProvider("tenant1", "idp-p1")
		provider.ID = "p1"
		provider.ApplyDefaults()
		provider.AutoProvision = false
		provider.AllowLinking = false
		provider = persistTestProvider(t, providers, provider)

		state := &FederationCallbackState{Nonce: "n", ProviderID: provider.ID, TenantID: "tenant1"}
		result, err := manager.processAuthentication(ctx, provider, map[string]interface{}{"sub": "ext-1"}, state)
		require.Error(t, err)
		var disabled *JITProvisioningDisabledError
		assert.ErrorAs(t, err, &disabled, "the login finds no link: %v", err)
		assert.Nil(t, result, "the login never signs in as the other link's user")
	})

	t.Run("link account", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		inner := NewMemoryFederationStorage()
		links := &foreignLinkStore{
			MemoryFederationStorage: inner,
			foreign:                 testLink("tenant1", 999, "l-other", "other", "ext-1"),
		}
		manager, identityStore, _ := newKeyTestManager(t, providers, links)

		srv := userInfoServer(t, `{"sub":"ext-1","email":"caller@example.com","email_verified":true,"name":"Caller"}`)
		provider := createTestProvider("tenant1", "idp-p1")
		provider.ID = "p1"
		provider.UserInfoURL = srv.URL
		provider.ApplyDefaults()
		require.NoError(t, providers.CreateProvider(ctx, provider))

		caller, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
			Lifecycle: LifecycleActive,
			ID:        "caller",
			Email:     "caller@example.com",
			Username:  "caller",
		})
		require.NoError(t, err)

		require.NoError(t, manager.LinkAccount(ctx, caller.ID, "tenant1", "p1", "ext-token"),
			"another provider's link does not hold the pair")

		got, err := inner.GetLinkByExternal(ctx, "p1", "ext-1")
		require.NoError(t, err)
		assert.Equal(t, caller.ID, got.UserID)
		assert.Equal(t, "p1", got.ProviderID)
	})
}

// TestProviderID_SeparatorRefusedOnCreate pins that no create path accepts a
// provider ID containing "/", as a validation error, and stores nothing.
func TestProviderID_SeparatorRefusedOnCreate(t *testing.T) {
	ctx := context.Background()
	requireInvalidID := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		requireErrorCode(t, err, dberrors.ErrValidation)
		var invalid *ProviderIDInvalidError
		require.ErrorAs(t, err, &invalid)
		assert.Equal(t, "a/b", invalid.ProviderID)
	}

	t.Run("RegisterProvider", func(t *testing.T) {
		manager, providers, _ := newLinksTestManager(t, NewMemoryFederationStorage())
		requireInvalidID(t, manager.RegisterProvider(ctx, linksTestProvider("acme", "a/b")))
		_, err := providers.GetProvider(ctx, "acme", "a/b")
		assert.ErrorIs(t, err, ErrProviderNotFound)
	})

	t.Run("memory CreateProvider", func(t *testing.T) {
		providers := NewMemoryProviderStorage()
		p := linksTestProvider("acme", "a/b")
		p.ApplyDefaults()
		requireInvalidID(t, providers.CreateProvider(ctx, p))
		_, err := providers.GetProvider(ctx, "acme", "a/b")
		assert.ErrorIs(t, err, ErrProviderNotFound)
		_, err = providers.GetProviderByName(ctx, "acme", p.Name)
		assert.ErrorIs(t, err, ErrProviderNotFound)
	})

	t.Run("backend CreateProvider", func(t *testing.T) {
		kv := newRoutingTestKV()
		kv.barrierTenant("acme")
		providers := NewBackendProviderStorage(kv)
		p := linksTestProvider("acme", "a/b")
		p.ApplyDefaults()
		requireInvalidID(t, providers.CreateProvider(ctx, p))
		_, err := providers.GetProvider(ctx, "acme", "a/b")
		assert.ErrorIs(t, err, ErrProviderNotFound)
		_, err = providers.GetProviderByName(ctx, "acme", p.Name)
		assert.ErrorIs(t, err, ErrProviderNotFound)
	})

	t.Run("IDs without the separator are accepted", func(t *testing.T) {
		manager, providers, _ := newLinksTestManager(t, NewMemoryFederationStorage())
		require.NoError(t, manager.RegisterProvider(ctx, linksTestProvider("acme", "a:b")))
		_, err := providers.GetProvider(ctx, "acme", "a:b")
		require.NoError(t, err)
	})
}

// TestProviderID_ExistingSeparatorIDStaysUsable pins that a provider stored
// under an ID containing "/" before the create check existed can still be
// read and updated.
func TestProviderID_ExistingSeparatorIDStaysUsable(t *testing.T) {
	ctx := context.Background()

	t.Run("memory", func(t *testing.T) {
		manager, providers, _ := newLinksTestManager(t, NewMemoryFederationStorage())
		seeded := *linksTestProvider("acme", "a/b")
		seeded.ApplyDefaults()
		seeded.Created = time.Now().Add(-time.Hour)
		providers.mu.Lock()
		providers.providers[makeKey("acme", "a/b")] = &seeded
		providers.providersByName[makeKey("acme", seeded.Name)] = &seeded
		providers.mu.Unlock()

		got, err := manager.GetProvider(ctx, "acme", "a/b")
		require.NoError(t, err)
		got.Scopes = []string{"openid"}
		require.NoError(t, manager.UpdateProvider(ctx, got))

		updated, err := providers.GetProvider(ctx, "acme", "a/b")
		require.NoError(t, err)
		assert.Equal(t, []string{"openid"}, updated.Scopes)
		assert.True(t, updated.Created.Equal(seeded.Created))
	})

	t.Run("backend", func(t *testing.T) {
		kv := newRoutingTestKV()
		kv.barrierTenant("acme")
		providers := NewBackendProviderStorage(kv)
		tctx := tenantctx.WithTenant(ctx, "acme")
		seeded := linksTestProvider("acme", "a/b")
		seeded.ApplyDefaults()
		seeded.Created = time.Now().Add(-time.Hour)
		data, err := json.Marshal(seeded)
		require.NoError(t, err)
		require.NoError(t, kv.Put(tctx, providerRecKey("a/b"), data))
		require.NoError(t, kv.Put(tctx, providerNameIdxKey(seeded.Name), []byte("a/b")))

		got, err := providers.GetProvider(ctx, "acme", "a/b")
		require.NoError(t, err)
		byName, err := providers.GetProviderByName(ctx, "acme", seeded.Name)
		require.NoError(t, err)
		assert.Equal(t, "a/b", byName.ID)

		got.Scopes = []string{"openid"}
		require.NoError(t, providers.UpdateProvider(ctx, got))
		updated, err := providers.GetProvider(ctx, "acme", "a/b")
		require.NoError(t, err)
		assert.Equal(t, []string{"openid"}, updated.Scopes)
	})
}

// recreateProvider deletes loaded's provider and stores another under the same
// ID with a later Created time.
func recreateProvider(ctx context.Context, providers ProviderStorage, loaded *ExternalProvider) error {
	if err := providers.DeleteProvider(ctx, loaded.TenantID, loaded.ID); err != nil {
		return err
	}
	next := *loaded
	next.Created = loaded.Created.Add(time.Second)
	return providers.CreateProvider(ctx, &next)
}

// changingProviderStorage counts GetProvider calls. On call number changeAt
// it first runs change, then reads through, so the change lands in exactly
// that read. A changeAt of 0 only counts.
type changingProviderStorage struct {
	ProviderStorage
	mu        sync.Mutex
	calls     int
	changeAt  int
	change    func(context.Context) error
	changed   bool
	changeErr error
	// witness, when set, is evaluated on every read; lastWitness keeps the
	// value seen by the latest read.
	witness     func() bool
	lastWitness bool
}

func (s *changingProviderStorage) GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error) {
	seen := s.witness != nil && s.witness()
	s.mu.Lock()
	s.calls++
	s.lastWitness = seen
	fire := s.changeAt > 0 && s.calls == s.changeAt && s.change != nil
	s.mu.Unlock()
	if fire {
		err := s.change(ctx)
		s.mu.Lock()
		s.changed, s.changeErr = true, err
		s.mu.Unlock()
	}
	return s.ProviderStorage.GetProvider(ctx, tenantID, providerID)
}

// linkFlowRun is the outcome of one federated link flow.
type linkFlowRun struct {
	err        error
	calls      int
	changed    bool
	changeErr  error
	afterWork  bool // the last provider read came after the flow's work
	links      *MemoryFederationStorage
	providerID string
	externalID string
	userID     uint64 // 0 when the flow has no pre-existing user
}

// TestProviderChangedBeforeCreateLink_RefusesLink pins the provider re-check
// that sits right before each CreateLink. A first run of each flow with no
// change counts n, its GetProvider calls; a fresh run then changes the
// provider inside read n. Read n is the last re-read of the flow: the check
// right before CreateLink in processAuthentication's email-link path and JIT
// path, and the one right before CreateLink in LinkAccount. The earlier
// checks have already passed by then, so only that last check can refuse.
func TestProviderChangedBeforeCreateLink_RefusesLink(t *testing.T) {
	ctx := context.Background()
	changes := []struct {
		name   string
		change func(ProviderStorage, *ExternalProvider) error
	}{
		{"recreated", func(p ProviderStorage, loaded *ExternalProvider) error {
			return recreateProvider(ctx, p, loaded)
		}},
		{"deleted", func(p ProviderStorage, loaded *ExternalProvider) error {
			return p.DeleteProvider(ctx, loaded.TenantID, loaded.ID)
		}},
	}

	type changeFunc = func(ProviderStorage, *ExternalProvider) error
	newStores := func(t *testing.T) (*MemoryProviderStorage, *changingProviderStorage, *MemoryFederationStorage, *DefaultFederationManager, *IdentityStore) {
		inner := NewMemoryProviderStorage()
		wrapper := &changingProviderStorage{ProviderStorage: inner}
		links := NewMemoryFederationStorage()
		manager, identityStore, _ := newKeyTestManager(t, wrapper, links)
		return inner, wrapper, links, manager, identityStore
	}
	arm := func(wrapper *changingProviderStorage, inner ProviderStorage, loaded *ExternalProvider, changeAt int, change changeFunc) {
		wrapper.changeAt = changeAt
		if change != nil {
			wrapper.change = func(context.Context) error { return change(inner, loaded) }
		}
	}
	finish := func(wrapper *changingProviderStorage, run linkFlowRun) linkFlowRun {
		wrapper.mu.Lock()
		defer wrapper.mu.Unlock()
		run.calls, run.changed, run.changeErr = wrapper.calls, wrapper.changed, wrapper.changeErr
		run.afterWork = wrapper.lastWitness
		return run
	}

	flows := []struct {
		name string
		// reads is the flow's GetProvider count: one per provider check.
		// A removed check changes it.
		reads int
		// witnessed: the flow sets a witness of the work that comes before
		// the last check (JIT provisioning, the LinkAccount userinfo call).
		witnessed bool
		run       func(t *testing.T, changeAt int, change changeFunc) linkFlowRun
	}{
		{"JIT", 3, true, func(t *testing.T, changeAt int, change changeFunc) linkFlowRun {
			inner, wrapper, links, manager, identityStore := newStores(t)
			wrapper.witness = func() bool {
				_, err := identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
				return err == nil
			}
			provider := createTestProvider("tenant1", "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-jit"
			provider.AutoProvision = true
			provider.AllowLinking = false
			loaded := persistTestProvider(t, inner, provider)
			arm(wrapper, inner, loaded, changeAt, change)

			claims := map[string]interface{}{
				"sub":            "jit-user",
				"email":          "jit@example.com",
				"email_verified": true,
			}
			state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
			_, err := manager.processAuthentication(ctx, loaded, claims, state)
			return finish(wrapper, linkFlowRun{err: err, links: links, providerID: loaded.ID, externalID: "jit-user"})
		}},
		{"email", 3, false, func(t *testing.T, changeAt int, change changeFunc) linkFlowRun {
			inner, wrapper, links, manager, identityStore := newStores(t)
			user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
				Lifecycle: LifecycleActive,
				Email:     "linkable@example.com",
				Username:  "linkable",
			})
			require.NoError(t, err)

			provider := createTestProvider("tenant1", "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-link"
			provider.AutoProvision = false
			provider.AllowLinking = true
			loaded := persistTestProvider(t, inner, provider)
			arm(wrapper, inner, loaded, changeAt, change)

			claims := map[string]interface{}{
				"sub":            "link-user",
				"email":          "linkable@example.com",
				"email_verified": true,
			}
			state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
			_, err = manager.processAuthentication(ctx, loaded, claims, state)
			return finish(wrapper, linkFlowRun{err: err, links: links, providerID: loaded.ID, externalID: "link-user", userID: user.ID})
		}},
		{"LinkAccount", 3, true, func(t *testing.T, changeAt int, change changeFunc) linkFlowRun {
			inner, wrapper, links, manager, identityStore := newStores(t)
			var served atomic.Bool
			wrapper.witness = served.Load
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				served.Store(true)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sub":"ext-abc","email":"u@example.com","email_verified":true,"name":"U"}`))
			}))
			t.Cleanup(srv.Close)

			provider := createTestProvider("tenant1", "okta")
			provider.ID = "provider-link"
			provider.UserInfoURL = srv.URL
			provider.ApplyDefaults()
			loaded := persistTestProvider(t, inner, provider)

			user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
				Lifecycle: LifecycleActive,
				ID:        "user-link",
				Email:     "u@example.com",
				Username:  "ulink",
			})
			require.NoError(t, err)
			arm(wrapper, inner, loaded, changeAt, change)

			err = manager.LinkAccount(ctx, user.ID, "tenant1", loaded.ID, "ext-token")
			return finish(wrapper, linkFlowRun{err: err, links: links, providerID: loaded.ID, externalID: "ext-abc", userID: user.ID})
		}},
	}

	for _, change := range changes {
		for _, flow := range flows {
			t.Run(change.name+"/"+flow.name, func(t *testing.T) {
				probe := flow.run(t, 0, nil)
				require.NoError(t, probe.err, "the unchanged flow links")
				_, err := probe.links.GetLinkByExternal(ctx, probe.providerID, probe.externalID)
				require.NoError(t, err, "the unchanged flow writes its link")
				n := probe.calls
				require.Equal(t, flow.reads, n, "one provider read per provider check")
				if flow.witnessed {
					require.True(t, probe.afterWork, "the last provider read follows the flow's work")
				}

				got := flow.run(t, n, change.change)
				require.True(t, got.changed, "the change ran in the last provider read")
				require.NoError(t, got.changeErr)
				require.Equal(t, n, got.calls, "the refused flow makes no further provider read")
				requireProviderChanged(t, got.err)

				_, err = got.links.GetLinkByExternal(ctx, got.providerID, got.externalID)
				assert.ErrorIs(t, err, ErrLinkNotFound, "no link is created")
				if got.userID != 0 {
					userLinks, err := got.links.GetLinksByUser(ctx, got.userID)
					require.NoError(t, err)
					assert.Empty(t, userLinks)
				}
			})
		}
	}
}

// pausingLinkStore pauses the first CreateLink before it writes, which is
// after the flow's final successful provider read, until release is closed.
type pausingLinkStore struct {
	*MemoryFederationStorage
	paused  chan struct{}
	release chan struct{}
	once    sync.Once
}

func newPausingLinkStore() *pausingLinkStore {
	return &pausingLinkStore{
		MemoryFederationStorage: NewMemoryFederationStorage(),
		paused:                  make(chan struct{}),
		release:                 make(chan struct{}),
	}
}

func (p *pausingLinkStore) CreateLink(ctx context.Context, link *FederatedIdentity) error {
	first := false
	p.once.Do(func() { first = true })
	if first {
		close(p.paused)
		<-p.release
	}
	return p.MemoryFederationStorage.CreateLink(ctx, link)
}

// TestProviderReplacedDuringLinkWrite_LinkDoesNotBind: a link write that
// passed its final provider check pauses; the provider is deleted and its ID
// registered again; then the write resumes. The link of the old provider
// must not resolve for the replacement.
func TestProviderReplacedDuringLinkWrite_LinkDoesNotBind(t *testing.T) {
	ctx := context.Background()
	type flowSetup struct {
		manager    *DefaultFederationManager
		inner      *MemoryProviderStorage
		links      *pausingLinkStore
		loaded     *ExternalProvider
		externalID string
		run        func() error
	}
	newSetup := func(t *testing.T, provider *ExternalProvider) flowSetup {
		inner := NewMemoryProviderStorage()
		links := newPausingLinkStore()
		manager, _, _ := newKeyTestManager(t, inner, links)
		provider.ApplyDefaults()
		return flowSetup{manager: manager, inner: inner, links: links, loaded: persistTestProvider(t, inner, provider)}
	}
	callbackFlow := func(t *testing.T, id string, autoProvision, linkUser bool, sub, email string) flowSetup {
		provider := createTestProvider("tenant1", "okta")
		provider.ID = id
		provider.AutoProvision = autoProvision
		provider.AllowLinking = !autoProvision
		s := newSetup(t, provider)
		if linkUser {
			_, err := s.manager.identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, Email: email, Username: "linkable"})
			require.NoError(t, err)
		}
		claims := map[string]interface{}{"sub": sub, "email": email, "email_verified": true}
		state := &FederationCallbackState{Nonce: "n", ProviderID: id, TenantID: "tenant1"}
		s.externalID = sub
		s.run = func() error {
			_, err := s.manager.processAuthentication(ctx, s.loaded, claims, state)
			return err
		}
		return s
	}
	flows := []struct {
		name  string
		setup func(t *testing.T) flowSetup
	}{
		{"LinkAccount", func(t *testing.T) flowSetup {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sub":"ext-abc","email":"u@example.com","email_verified":true,"name":"U"}`))
			}))
			t.Cleanup(srv.Close)
			provider := createTestProvider("tenant1", "okta")
			provider.ID = "provider-link"
			provider.UserInfoURL = srv.URL
			s := newSetup(t, provider)
			user, err := s.manager.identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
				Lifecycle: LifecycleActive,
				ID:        "user-link", Email: "u@example.com", Username: "ulink",
			})
			require.NoError(t, err)
			s.externalID = "ext-abc"
			s.run = func() error { return s.manager.LinkAccount(ctx, user.ID, "tenant1", s.loaded.ID, "ext-token") }
			return s
		}},
		{"email", func(t *testing.T) flowSetup {
			return callbackFlow(t, "provider-email", false, true, "link-user", "linkable@example.com")
		}},
		{"JIT", func(t *testing.T) flowSetup {
			return callbackFlow(t, "provider-jit", true, false, "jit-user", "jit@example.com")
		}},
	}

	for _, flow := range flows {
		t.Run(flow.name, func(t *testing.T) {
			s := flow.setup(t)
			writeDone := make(chan error, 1)
			go func() { writeDone <- s.run() }()
			select {
			case <-s.links.paused:
			case err := <-writeDone:
				t.Fatalf("link write returned before it reached the paused link store: %v", err)
			}

			replaceDone := make(chan error, 1)
			go func() {
				delCtx := withRolesAssign(tenantctx.WithTenant(ctx, "tenant1"))
				if err := s.manager.DeleteProvider(delCtx, "tenant1", s.loaded.ID); err != nil {
					replaceDone <- err
					return
				}
				next := *s.loaded
				next.Created = s.loaded.Created.Add(time.Second)
				replaceDone <- s.inner.CreateProvider(ctx, &next)
			}()

			// Resume the write once the replacement has finished or is
			// waiting for the paused write: a waiting writer makes
			// TryRLock fail.
			replaced := false
			for !replaced {
				select {
				case err := <-replaceDone:
					require.NoError(t, err)
					replaced = true
					continue
				default:
				}
				if !s.manager.providerLinkMu.TryRLock() {
					break
				}
				s.manager.providerLinkMu.RUnlock()
				runtime.Gosched()
			}
			close(s.links.release)
			writeErr := <-writeDone
			if !replaced {
				require.NoError(t, <-replaceDone)
			}

			current, err := s.inner.GetProvider(ctx, "tenant1", s.loaded.ID)
			require.NoError(t, err)
			require.False(t, current.Created.Equal(s.loaded.Created), "the ID names the replacement provider")
			_, err = s.links.GetLinkByExternal(ctx, s.loaded.ID, s.externalID)
			assert.ErrorIs(t, err, ErrLinkNotFound,
				"the link written for the old provider does not resolve for the replacement (write err: %v)", writeErr)
		})
	}
}

// requireProviderChanged asserts err is the refusal of a request whose
// provider changed under it.
func requireProviderChanged(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	requireErrorCode(t, err, dberrors.ErrConflict)
	var changed *ProviderChangedError
	require.ErrorAs(t, err, &changed)
}

// TestProcessAuthentication_RefusesChangedProvider pins that a login whose
// provider was deleted, or deleted and created again under the same ID, after
// the login read it creates no link and provisions no user.
func TestProcessAuthentication_RefusesChangedProvider(t *testing.T) {
	ctx := context.Background()
	changes := []struct {
		name   string
		change func(ProviderStorage, *ExternalProvider) error
	}{
		{"recreated", func(p ProviderStorage, loaded *ExternalProvider) error {
			return recreateProvider(ctx, p, loaded)
		}},
		{"deleted", func(p ProviderStorage, loaded *ExternalProvider) error {
			return p.DeleteProvider(ctx, loaded.TenantID, loaded.ID)
		}},
	}
	for _, change := range changes {
		t.Run(change.name+"/JIT", func(t *testing.T) {
			manager, providerStorage, linkStorage, _, identityStore, _ := setupTestFederationManager(t)
			provider := createTestProvider("tenant1", "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-jit"
			provider.AutoProvision = true
			provider.AllowLinking = false
			loaded := persistTestProvider(t, providerStorage, provider)
			require.NoError(t, change.change(providerStorage, loaded))

			claims := map[string]interface{}{
				"sub":            "jit-user",
				"email":          "jit@example.com",
				"email_verified": true,
			}
			state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
			result, err := manager.processAuthentication(ctx, loaded, claims, state)
			requireProviderChanged(t, err)
			assert.Nil(t, result)

			_, err = linkStorage.GetLinkByExternal(ctx, loaded.ID, "jit-user")
			assert.ErrorIs(t, err, ErrLinkNotFound, "no link is created")
			_, err = identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
			assert.Error(t, err, "no user is provisioned")
		})

		t.Run(change.name+"/email", func(t *testing.T) {
			manager, providerStorage, linkStorage, _, identityStore, _ := setupTestFederationManager(t)
			user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
				Lifecycle: LifecycleActive,
				Email:     "linkable@example.com",
				Username:  "linkable",
			})
			require.NoError(t, err)

			provider := createTestProvider("tenant1", "okta")
			provider.ApplyDefaults()
			provider.ID = "provider-link"
			provider.AutoProvision = false
			provider.AllowLinking = true
			loaded := persistTestProvider(t, providerStorage, provider)
			require.NoError(t, change.change(providerStorage, loaded))

			claims := map[string]interface{}{
				"sub":            "link-user",
				"email":          "linkable@example.com",
				"email_verified": true,
			}
			state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
			result, err := manager.processAuthentication(ctx, loaded, claims, state)
			requireProviderChanged(t, err)
			assert.Nil(t, result)

			_, err = linkStorage.GetLinkByExternal(ctx, loaded.ID, "link-user")
			assert.ErrorIs(t, err, ErrLinkNotFound, "no link is created")
			userLinks, err := linkStorage.GetLinksByUser(ctx, user.ID)
			require.NoError(t, err)
			assert.Empty(t, userLinks)
		})
	}
}

// TestLinkAccount_RefusesProviderRecreatedDuringClaims pins that LinkAccount
// creates no link when its provider is deleted and created again while the
// claims are fetched.
func TestLinkAccount_RefusesProviderRecreatedDuringClaims(t *testing.T) {
	manager, providerStorage, linkStorage, _, identityStore, _ := setupTestFederationManager(t)
	ctx := context.Background()

	const providerID = "provider-link"
	var once sync.Once
	hookErrs := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() {
			loaded, err := providerStorage.GetProvider(ctx, "tenant1", providerID)
			if err == nil {
				err = recreateProvider(ctx, providerStorage, loaded)
			}
			hookErrs <- err
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"ext-abc","email":"u@example.com","email_verified":true,"name":"U"}`))
	}))
	t.Cleanup(srv.Close)

	provider := createTestProvider("tenant1", "okta")
	provider.ID = providerID
	provider.UserInfoURL = srv.URL
	provider.ApplyDefaults()
	require.NoError(t, providerStorage.CreateProvider(ctx, provider))

	user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{
		Lifecycle: LifecycleActive,
		ID:        "user-link",
		Email:     "u@example.com",
		Username:  "ulink",
	})
	require.NoError(t, err)

	err = manager.LinkAccount(ctx, user.ID, "tenant1", provider.ID, "ext-token")
	select {
	case hookErr := <-hookErrs:
		require.NoError(t, hookErr)
	default:
		t.Fatal("the userinfo endpoint was not called")
	}
	requireProviderChanged(t, err)

	_, err = linkStorage.GetLinkByExternal(ctx, provider.ID, "ext-abc")
	assert.ErrorIs(t, err, ErrLinkNotFound, "no link is created")
	userLinks, err := linkStorage.GetLinksByUser(ctx, user.ID)
	require.NoError(t, err)
	assert.Empty(t, userLinks)
}

// TestUpdateProvider_KeepsCreated pins that an update keeps the provider's
// Created time, so a login that read the provider before the update still
// completes.
func TestUpdateProvider_KeepsCreated(t *testing.T) {
	manager, providerStorage, _, _, _, _ := setupTestFederationManager(t)
	ctx := context.Background()

	provider := createTestProvider("tenant1", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-jit"
	provider.AutoProvision = true
	provider.AllowLinking = false
	loaded := persistTestProvider(t, providerStorage, provider)

	// A snapshot that names another incarnation is refused and changes
	// nothing; the snapshot of the read version is written.
	other := *loaded
	other.Created = loaded.Created.Add(time.Hour)
	other.Scopes = []string{"openid", "email"}
	requireErrorCode(t, manager.UpdateProvider(ctx, &other), dberrors.ErrConflict)

	update := *loaded
	update.Scopes = []string{"openid", "email"}
	require.NoError(t, manager.UpdateProvider(ctx, &update))

	stored, err := providerStorage.GetProvider(ctx, "tenant1", loaded.ID)
	require.NoError(t, err)
	assert.True(t, stored.Created.Equal(loaded.Created), "Created is kept: %v vs %v", stored.Created, loaded.Created)

	claims := map[string]interface{}{
		"sub":            "jit-user",
		"email":          "jit@example.com",
		"email_verified": true,
	}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
	result, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.Provisioned)
}

// TestDeleteProvider_LinkRemovalNamesCaller pins that the delete_links audit
// event names the authenticated caller, by account ID when the transport
// resolved one and by subject ID otherwise, and names no one without an
// authenticated caller.
func TestDeleteProvider_LinkRemovalNamesCaller(t *testing.T) {
	cases := []struct {
		name      string
		subject   *interfaces.Subject
		wantActor *AuditActor
	}{
		{
			name:      "account ID",
			subject:   &interfaces.Subject{ID: "admin", Username: "admin-user", Authenticated: true, UserID: 42},
			wantActor: &AuditActor{UserID: "42", Username: "admin-user"},
		},
		{
			name:      "subject ID",
			subject:   &interfaces.Subject{ID: "svc-admin", Username: "svc", Authenticated: true},
			wantActor: &AuditActor{UserID: "svc-admin", Username: "svc"},
		},
		{
			name:    "unauthenticated subject",
			subject: &interfaces.Subject{ID: "anon", Username: "anon"},
		},
		{name: "no subject"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			links := NewMemoryFederationStorage()
			manager, providers, audit := newLinksTestManager(t, links)
			ctx := withRolesAssign(context.Background())
			if tc.subject != nil {
				ctx = auth.SubjectIntoContext(ctx, *tc.subject)
			}
			require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))
			require.NoError(t, links.CreateLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))

			require.NoError(t, manager.DeleteProvider(ctx, "tenant1", "prov-1"))

			events := providerEvents(audit, "delete_links")
			require.Len(t, events, 1)
			if tc.wantActor == nil {
				assert.Nil(t, events[0].Actor)
				return
			}
			require.NotNil(t, events[0].Actor)
			assert.Equal(t, tc.wantActor.UserID, events[0].Actor.UserID)
			assert.Equal(t, tc.wantActor.Username, events[0].Actor.Username)
		})
	}
}

// TestProviderLinkRemovalError_MessageOmitsCause pins that the refusal of a
// delete whose link removal failed does not carry the store failure in its
// message, and that the failure stays reachable.
func TestProviderLinkRemovalError_MessageOmitsCause(t *testing.T) {
	cause := errors.New("store unavailable")

	direct := &ProviderLinkRemovalError{ProviderID: "prov-1", Cause: cause}
	assert.NotContains(t, direct.Error(), cause.Error())
	assert.Contains(t, direct.Error(), "prov-1")
	assert.ErrorIs(t, direct, cause)

	withReason := &ProviderLinkRemovalError{ProviderID: "prov-1", Reason: "fixed reason", Cause: cause}
	assert.Contains(t, withReason.Error(), "fixed reason")
	assert.NotContains(t, withReason.Error(), cause.Error())

	manager, providers, audit := newLinksTestManager(t, failingLinkStore{
		FederationStorage: NewMemoryFederationStorage(),
		removeErr:         cause,
	})
	ctx := withRolesAssign(context.Background())
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

	err := manager.DeleteProvider(ctx, "tenant1", "prov-1")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), cause.Error())
	assert.ErrorIs(t, err, cause)
	var removal *ProviderLinkRemovalError
	require.ErrorAs(t, err, &removal)

	deleteEvents := providerEvents(audit, "delete")
	require.Len(t, deleteEvents, 1)
	assert.NotContains(t, deleteEvents[0].Details["error"], cause.Error())
}

// TestDeleteProvider_MissingProviderBeforeLinkCheck pins that deleting a
// provider that does not exist reports it missing before any link lookup, so
// a failing link store neither changes the answer nor records a removal.
func TestDeleteProvider_MissingProviderBeforeLinkCheck(t *testing.T) {
	cases := []struct {
		name  string
		links FederationStorage
	}{
		{"lookup fails", failingLinkStore{FederationStorage: NewMemoryFederationStorage(), lookupErr: errors.New("lookup failed")}},
		{"links reported", failingLinkStore{FederationStorage: NewMemoryFederationStorage(), removeErr: errors.New("removal failed")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _, audit := newLinksTestManager(t, tc.links)
			ctx := withRolesAssign(context.Background())

			err := manager.DeleteProvider(ctx, "tenant1", "missing")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrProviderNotFound)
			var notFound *ProviderNotFoundError
			assert.ErrorAs(t, err, &notFound)
			var grant *ProviderDeleteGrantError
			assert.False(t, errors.As(err, &grant), "no link lookup is reported")
			var removal *ProviderLinkRemovalError
			assert.False(t, errors.As(err, &removal), "no link removal is reported")

			assert.Empty(t, providerEvents(audit, "delete_links"))
			assert.Empty(t, providerEvents(audit, "delete"))
		})
	}
}

var errLinkCoverKV = errors.New("store unavailable")

// linkCoverFailKV fails every call of one operation on keys under one prefix.
type linkCoverFailKV struct {
	interfaces.KVStore
	op     string
	prefix string
}

func (k *linkCoverFailKV) fails(op, key string) bool {
	return k.op == op && strings.HasPrefix(key, k.prefix)
}

func (k *linkCoverFailKV) failOn(op, prefix string) { k.op, k.prefix = op, prefix }

func (k *linkCoverFailKV) Get(ctx context.Context, key string) ([]byte, error) {
	if k.fails("Get", key) {
		return nil, errLinkCoverKV
	}
	return k.KVStore.Get(ctx, key)
}

func (k *linkCoverFailKV) Put(ctx context.Context, key string, value []byte) error {
	if k.fails("Put", key) {
		return errLinkCoverKV
	}
	return k.KVStore.Put(ctx, key, value)
}

// PutIfAbsent forwards the guarded create to the wrapped store, failing as a
// Put does.
func (k *linkCoverFailKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if k.fails("Put", key) {
		return false, errLinkCoverKV
	}
	return k.KVStore.(linkIndexReserver).PutIfAbsent(ctx, key, value)
}

// CompareAndSwap forwards the conditional write to the wrapped store, failing
// as a Put does.
func (k *linkCoverFailKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if k.fails("Put", key) {
		return false, errLinkCoverKV
	}
	return k.KVStore.(linkIndexReserver).CompareAndSwap(ctx, key, expected, next)
}

func (k *linkCoverFailKV) Delete(ctx context.Context, key string) error {
	if k.fails("Delete", key) {
		return errLinkCoverKV
	}
	return k.KVStore.Delete(ctx, key)
}

func (k *linkCoverFailKV) Scan(ctx context.Context, prefix string, fn func(string, []byte) error) error {
	if k.fails("Scan", prefix) {
		return errLinkCoverKV
	}
	return k.KVStore.Scan(ctx, prefix, fn)
}

func newLinkCoverBackend(t *testing.T) (*linkCoverFailKV, *BackendFederationStorage, context.Context) {
	t.Helper()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	fail := &linkCoverFailKV{KVStore: kv}
	return fail, NewBackendFederationStorage(fail), tenantctx.WithTenant(context.Background(), "acme")
}

// reclaimOnGetKV runs onGet once, before the first Get of key.
type reclaimOnGetKV struct {
	*linkCoverFailKV
	key   string
	onGet func()
}

func (k *reclaimOnGetKV) Get(ctx context.Context, key string) ([]byte, error) {
	if key == k.key && k.onGet != nil {
		hook := k.onGet
		k.onGet = nil
		hook()
	}
	return k.linkCoverFailKV.Get(ctx, key)
}

// TestCreateLink_ConcurrentSameSubjectOneWins pins that concurrent first
// creates of one external subject are decided by the guarded reservation of
// its external index: exactly one wins, and the index names the winner.
func TestCreateLink_ConcurrentSameSubjectOneWins(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	const n = 16
	errs := make([]error, n)
	links := make([]*FederatedIdentity, n)
	var start, done sync.WaitGroup
	start.Add(1)
	for i := 0; i < n; i++ {
		links[i] = testLink("acme", uint64(i+1), "l-race-"+strconv.Itoa(i), "p", "subject")
		done.Add(1)
		go func(i int) {
			defer done.Done()
			start.Wait()
			errs[i] = store.CreateLink(ctx, links[i])
		}(i)
	}
	start.Done()
	done.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "only one create of the subject wins")
			winner = i
			continue
		}
		requireErrorCode(t, err, dberrors.ErrAlreadyExists)
	}
	require.NotEqual(t, -1, winner, "one create of the subject wins")

	got, err := store.GetLinkByExternal(ctx, "p", "subject")
	require.NoError(t, err)
	assert.Equal(t, links[winner].ID, got.ID)
	assert.Equal(t, links[winner].UserID, got.UserID)
}

// TestCreateLink_RefusedSecondCreateKeepsTheWinnersIndex pins that a refused
// create of an already linked subject leaves the winner's link resolvable.
func TestCreateLink_RefusedSecondCreateKeepsTheWinnersIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	winner := testLink("acme", 1, "l-win", "p", "subject")
	require.NoError(t, store.CreateLink(ctx, winner))
	err := store.CreateLink(ctx, testLink("acme", 2, "l-lose", "p", "subject"))
	requireErrorCode(t, err, dberrors.ErrAlreadyExists)

	got, err := store.GetLinkByExternal(ctx, "p", "subject")
	require.NoError(t, err)
	assert.Equal(t, winner.ID, got.ID)
	byUser, err := store.GetLinksByUser(ctx, 1)
	require.NoError(t, err)
	require.Len(t, byUser, 1)
	assert.Equal(t, winner.ID, byUser[0].ID)
}

// TestCreateLink_FailedUserIndexReleasesOnlyItsOwnIndex pins that a create
// whose user-index write fails releases the external index it reserved and
// its record, and that the release never removes an index another link owns.
func TestCreateLink_FailedUserIndexReleasesOnlyItsOwnIndex(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	fail.failOn("Put", keyPrefixLinkUserIdx)

	link := testLink("acme", 1, "l-own", "p", "subject")
	err := store.CreateLink(ctx, link)
	require.ErrorIs(t, err, errLinkCoverKV)

	extKey := linkExternalIdxKey("p", "subject")
	released, err := fail.Get(ctx, extKey)
	require.NoError(t, err)
	assert.True(t, isReleasedLinkIndex(released), "the reserved index is left a released tombstone: %q", released)
	_, err = store.GetLinkByExternal(ctx, "p", "subject")
	assert.ErrorIs(t, err, ErrLinkNotFound, "a released index names no link")
	_, err = fail.Get(ctx, linkRecKey(link.ID))
	assert.True(t, dberrors.IsNotFound(err), "the record is removed: %v", err)

	fail.failOn("", "")
	retry := testLink("acme", 1, "l-own", "p", "subject")
	require.NoError(t, store.CreateLink(ctx, retry))

	deleted, err := store.deleteExternalIndexIfOwned(withTenant(ctx, "acme"), extKey, "other-id")
	require.NoError(t, err)
	assert.False(t, deleted, "an index another link owns is not released")
	got, err := store.GetLinkByExternal(ctx, "p", "subject")
	require.NoError(t, err)
	assert.Equal(t, retry.ID, got.ID)
}

// A released marker an interrupted release left behind is a tombstone a later
// link claims, and a repeated release of the old link never removes it.
func TestCreateLink_ClaimsReleasedIndexTombstone(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	extKey := linkExternalIdxKey("p", "sub-1")
	require.NoError(t, fail.Put(withTenant(ctx, "acme"), extKey,
		[]byte(releasedLinkIndexPrefix+ensureTenantEncoded("acme", "l-gone"))))

	link := testLink("acme", 1, "l-new", "p", "sub-1")
	require.NoError(t, store.CreateLink(ctx, link))
	got, err := store.GetLinkByExternal(ctx, "p", "sub-1")
	require.NoError(t, err)
	assert.Equal(t, link.ID, got.ID)

	// A release of a link, then a second delete of it, leaves a newer
	// link's claim in place.
	require.NoError(t, store.DeleteLink(ctx, link.ID))
	newer := testLink("acme", 2, "l-newer", "p", "sub-1")
	require.NoError(t, store.CreateLink(ctx, newer))
	_ = store.DeleteLink(ctx, link.ID)
	got, err = store.GetLinkByExternal(ctx, "p", "sub-1")
	require.NoError(t, err)
	assert.Equal(t, newer.ID, got.ID)
}

// hideOnceKV reports the key hidden as not found on its first Get: a
// concurrent create that reserves the key after the taken-check passed.
type hideOnceKV struct {
	*linkCoverFailKV
	hidden string
	done   bool
}

func (k *hideOnceKV) Get(ctx context.Context, key string) ([]byte, error) {
	if key == k.hidden && !k.done {
		k.done = true
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "test.get"}
	}
	return k.linkCoverFailKV.Get(ctx, key)
}

// TestDeleteOrphanLinkIndexes_KeepsAnIndexReclaimedMeanwhile pins that orphan
// cleanup removes a record-less entry only while it still holds the value the
// scan read: a link that claimed the key between the scan and the removal
// keeps its index.
func TestDeleteOrphanLinkIndexes_KeepsAnIndexReclaimedMeanwhile(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	extKey := linkExternalIdxKey("p", "s")
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 7, "l-new", "p", "s")))
	newID := ensureTenantEncoded("acme", "l-new")
	goneID := ensureTenantEncoded("acme", "l-gone")
	// The entry the scan reads names a link whose record is gone.
	require.NoError(t, fail.Put(ctx, extKey, []byte(goneID)))

	hooked := &reclaimOnGetKV{linkCoverFailKV: fail, key: linkRecKey(goneID)}
	hooked.onGet = func() {
		// The reclaim races the scan: the new link owns the key again.
		require.NoError(t, fail.Put(ctx, extKey, []byte(newID)))
	}
	racing := NewBackendFederationStorage(hooked)

	require.NoError(t, racing.DeleteOrphanLinkIndexes(ctx, "acme", "p"))
	require.Nil(t, hooked.onGet, "the scan must read the gone link's record")
	got, err := racing.GetLinkByExternal(ctx, "p", "s")
	require.NoError(t, err, "the reclaimed index must survive the cleanup")
	assert.Equal(t, newID, got.ID)
}

// TestDeleteOrphanLinkIndexes_ReturnsAReleaseFailure: when releasing an
// orphan index entry fails, the cleanup stops and returns that error.
func TestDeleteOrphanLinkIndexes_ReturnsAReleaseFailure(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	extKey := linkExternalIdxKey("p", "s")
	goneID := ensureTenantEncoded("acme", "l-gone")
	// An index entry whose link record does not exist.
	require.NoError(t, fail.Put(ctx, extKey, []byte(goneID)))
	fail.failOn("Put", extKey)

	err := store.DeleteOrphanLinkIndexes(ctx, "acme", "p")
	require.ErrorIs(t, err, errLinkCoverKV)
}

// deleteHookKV runs onDelete once, before the first Delete of key.
type deleteHookKV struct {
	*linkCoverFailKV
	key      string
	onDelete func()
}

func (k *deleteHookKV) Delete(ctx context.Context, key string) error {
	if key == k.key && k.onDelete != nil {
		hook := k.onDelete
		k.onDelete = nil
		hook()
	}
	return k.linkCoverFailKV.Delete(ctx, key)
}

// TestCreateLinkRollback_NeverDeletesAClaimedIndex pins that releasing an
// index on a store without a conditional delete never removes it by key: a
// link that claims the subject after the release keeps its index, through a
// second release of the first link too.
func TestCreateLinkRollback_NeverDeletesAClaimedIndex(t *testing.T) {
	fail, _, ctx := newLinkCoverBackend(t)
	extKey := linkExternalIdxKey("p", "sub-1")
	hooked := &deleteHookKV{linkCoverFailKV: fail, key: extKey}
	store := NewBackendFederationStorage(hooked)
	linkA := ensureTenantEncoded("acme", "l-a")
	require.NoError(t, fail.Put(ctx, extKey, []byte(linkA)))

	// Should a release still delete by key, B claims the subject between the
	// release's swap and its delete, after the marker is cleaned up.
	var claimErr error
	hooked.onDelete = func() {
		_ = fail.KVStore.Delete(ctx, extKey)
		claimErr = store.CreateLink(ctx, testLink("acme", 8, "l-b", "p", "sub-1"))
	}
	store.deleteExternalIndexIfOwned(ctx, extKey, linkA)
	if hooked.onDelete != nil {
		hooked.onDelete = nil
		claimErr = store.CreateLink(ctx, testLink("acme", 8, "l-b", "p", "sub-1"))
	}
	require.NoError(t, claimErr)
	store.deleteExternalIndexIfOwned(ctx, extKey, linkA)

	got, err := store.GetLinkByExternal(ctx, "p", "sub-1")
	require.NoError(t, err, "the index B claimed is kept")
	assert.Equal(t, ensureTenantEncoded("acme", "l-b"), got.ID)
}

// A link move reserves its destination before it releases its source: a
// destination reserved by another link after the taken-check refuses the
// move and leaves both links resolvable; a write that fails after the
// reservation releases it and keeps the old index.
func TestUpdateLink_ReservesNewIndexBeforeRelease(t *testing.T) {
	fail, _, ctx := newLinkCoverBackend(t)
	kv := &hideOnceKV{linkCoverFailKV: fail, hidden: linkExternalIdxKey("p", "b")}
	store := NewBackendFederationStorage(kv)

	a := testLink("acme", 1, "l-a", "p", "a")
	require.NoError(t, store.CreateLink(ctx, a))
	b := testLink("acme", 2, "l-b", "p", "b")
	require.NoError(t, store.CreateLink(ctx, b))
	kv.done = false

	moved := testLink("acme", 1, "l-a", "p", "b")
	err := store.UpdateLink(ctx, moved)
	requireErrorCode(t, err, dberrors.ErrAlreadyExists)
	got, err := store.GetLinkByExternal(ctx, "p", "b")
	require.NoError(t, err)
	assert.Equal(t, b.ID, got.ID)
	got, err = store.GetLinkByExternal(ctx, "p", "a")
	require.NoError(t, err)
	assert.Equal(t, a.ID, got.ID)

	fail.failOn("Put", keyPrefixLinkUserIdx)
	require.ErrorIs(t, store.UpdateLink(ctx, testLink("acme", 3, "l-a", "p", "c")), errLinkCoverKV)
	fail.failOn("", "")
	_, err = store.GetLinkByExternal(ctx, "p", "c")
	assert.ErrorIs(t, err, ErrLinkNotFound, "a failed move releases its reservation")
	got, err = store.GetLinkByExternal(ctx, "p", "a")
	require.NoError(t, err)
	assert.Equal(t, a.ID, got.ID)
}

// unguardedKV hides the routing store's guarded-create verbs.
type unguardedKV struct {
	interfaces.KVStore
}

// TestNewBackendFederationStorage_WithoutGuardedCreateRefuses pins that a
// store without a guarded create refuses every link write rather than write
// the external index unguarded.
func TestNewBackendFederationStorage_WithoutGuardedCreateRefuses(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(unguardedKV{KVStore: kv})
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	err := store.CreateLink(ctx, testLink("acme", 1, "l-1", "p", "subject"))
	requireErrorCode(t, err, dberrors.ErrInternal)
	var unguarded *LinkStoreUnguardedError
	assert.ErrorAs(t, err, &unguarded)
	assert.Equal(t, 0, kv.stores["acme"].keyCount(), "a refused create writes nothing")
	assert.Equal(t, 0, kv.shared.keyCount(), "a refused create writes nothing")
}

func unencodableLink(link *FederatedIdentity) *FederatedIdentity {
	link.Claims = map[string]interface{}{"c": make(chan int)}
	return link
}

func TestLinkKeyCover_BackendCreateLink_Refusals(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 1, "l-c1", "p", "x")))

	err := store.CreateLink(ctx, testLink("acme", 2, "l-c1", "p", "y"))
	assert.ErrorIs(t, err, ErrLinkAlreadyExists, "a link ID is written once")

	fail.failOn("Get", legacyLinkExternalIdxKey("p", "c2"))
	err = store.CreateLink(ctx, testLink("acme", 2, "l-c2", "p", "c2"))
	assert.ErrorIs(t, err, errLinkCoverKV, "a failed legacy index read refuses the link")

	fail.failOn("Put", linkRecKey(ensureTenantEncoded("acme", "l-c3")))
	err = store.CreateLink(ctx, testLink("acme", 2, "l-c3", "p", "c3"))
	assert.ErrorIs(t, err, errLinkCoverKV)

	fail.failOn("Put", linkExternalIdxKey("p", "c4"))
	err = store.CreateLink(ctx, testLink("acme", 2, "l-c4", "p", "c4"))
	assert.ErrorIs(t, err, errLinkCoverKV)

	fail.failOn("", "")
	err = store.CreateLink(ctx, unencodableLink(testLink("acme", 2, "l-c5", "p", "c5")))
	requireErrorCode(t, err, dberrors.ErrInternal)
}

func TestLinkKeyCover_BackendGetLinkByExternal_StoreErrors(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)

	// An index entry whose record is gone resolves no link.
	require.NoError(t, fail.Put(ctx, linkExternalIdxKey("p", "gone"), []byte(ensureTenantEncoded("acme", "l-gone"))))
	_, err := store.GetLinkByExternal(ctx, "p", "gone")
	assert.ErrorIs(t, err, ErrLinkNotFound)

	// A record that cannot be decoded is an internal error.
	badID := ensureTenantEncoded("acme", "l-bad")
	require.NoError(t, fail.Put(ctx, linkExternalIdxKey("p", "bad"), []byte(badID)))
	require.NoError(t, fail.Put(ctx, linkRecKey(badID), []byte("{")))
	_, err = store.GetLinkByExternal(ctx, "p", "bad")
	requireErrorCode(t, err, dberrors.ErrInternal)

	// A failed index read is returned, not taken as no link.
	fail.failOn("Get", linkExternalIdxKey("p", "idx"))
	_, err = store.GetLinkByExternal(ctx, "p", "idx")
	assert.ErrorIs(t, err, errLinkCoverKV)

	// A failed record read is returned too.
	fail.failOn("", "")
	link := testLink("acme", 3, "l-rec", "p", "rec")
	require.NoError(t, store.CreateLink(ctx, link))
	fail.failOn("Get", linkRecKey(link.ID))
	_, err = store.GetLinkByExternal(ctx, "p", "rec")
	assert.ErrorIs(t, err, errLinkCoverKV)
}

func TestLinkKeyCover_BackendUpdateLink_Refusals(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)

	require.Error(t, store.UpdateLink(ctx, &FederatedIdentity{}), "an invalid link is refused")
	assert.ErrorIs(t, store.UpdateLink(ctx, testLink("acme", 1, "l-none", "p", "none")), ErrLinkNotFound)

	a := testLink("acme", 1, "l-a", "p", "a")
	require.NoError(t, store.CreateLink(ctx, a))
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 2, "l-b", "p", "b")))

	moved := *a
	moved.ExternalID = "b"
	err := store.UpdateLink(ctx, &moved)
	requireErrorCode(t, err, dberrors.ErrAlreadyExists)
	var exists *LinkExternalExistsError
	require.ErrorAs(t, err, &exists, "the pair of another link is taken")

	moved.ExternalID = "a2"
	fail.failOn("Get", legacyLinkExternalIdxKey("p", "a2"))
	assert.ErrorIs(t, store.UpdateLink(ctx, &moved), errLinkCoverKV)

	fail.failOn("Put", linkExternalIdxKey("p", "a2"))
	assert.ErrorIs(t, store.UpdateLink(ctx, &moved), errLinkCoverKV)

	rehomed := *a
	rehomed.UserID = 9
	fail.failOn("Put", linkUserIdxPrefix(9))
	assert.ErrorIs(t, store.UpdateLink(ctx, &rehomed), errLinkCoverKV)

	fail.failOn("", "")
	bad := *a
	err = store.UpdateLink(ctx, unencodableLink(&bad))
	requireErrorCode(t, err, dberrors.ErrInternal)
}

// TestLinkTaken_IndexGetErrorRefusesWrite: a read of the length-prefixed
// external index that fails for any reason other than not-found must refuse
// the link write. Falling through to the legacy key would answer "not taken"
// for a pair whose link only has the new index entry, and the write would
// overwrite that entry.
func TestLinkTaken_IndexGetErrorRefusesWrite(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	held := testLink("acme", 1, "l-held", "p", "held")
	require.NoError(t, store.CreateLink(ctx, held))
	other := testLink("acme", 2, "l-other", "p", "other")
	require.NoError(t, store.CreateLink(ctx, other))

	fail.failOn("Get", linkExternalIdxKey("p", "held"))
	err := store.CreateLink(ctx, testLink("acme", 3, "l-dup", "p", "held"))
	assert.ErrorIs(t, err, errLinkCoverKV, "a failed index read refuses CreateLink")

	moved := *other
	moved.ExternalID = "held"
	err = store.UpdateLink(ctx, &moved)
	assert.ErrorIs(t, err, errLinkCoverKV, "a failed index read refuses UpdateLink")

	fail.failOn("", "")
	got, err := store.GetLinkByExternal(ctx, "p", "held")
	require.NoError(t, err)
	assert.Equal(t, held.ID, got.ID, "the existing index entry is intact")
	_, err = store.GetLink(ctx, ensureTenantEncoded("acme", "l-dup"))
	assert.Error(t, err, "the refused link was not written")
	got, err = store.GetLinkByExternal(ctx, "p", "other")
	require.NoError(t, err)
	assert.Equal(t, other.ID, got.ID, "the refused update left the other link in place")
}

func TestLinkKeyCover_BackendDeleteUserLinks_StoreErrors(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)

	fail.failOn("Scan", linkUserIdxPrefix(1))
	assert.ErrorIs(t, store.DeleteUserLinks(ctx, 1), errLinkCoverKV)

	fail.failOn("", "")
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 1, "l-d1", "p", "d1")))
	// A failed legacy index read does not stop the delete.
	fail.failOn("Get", legacyLinkExternalIdxKey("p", "d1"))
	require.NoError(t, store.DeleteUserLinks(ctx, 1))
	fail.failOn("", "")
	_, err := store.GetLinkByExternal(ctx, "p", "d1")
	assert.ErrorIs(t, err, ErrLinkNotFound)

	link := testLink("acme", 1, "l-d2", "p", "d2")
	require.NoError(t, store.CreateLink(ctx, link))
	fail.failOn("Delete", linkRecKey(link.ID))
	assert.ErrorIs(t, store.DeleteUserLinks(ctx, 1), errLinkCoverKV)
}

func TestLinkKeyCover_ProviderErrors_Messages(t *testing.T) {
	changed := &ProviderChangedError{ProviderID: "p1", Cause: errLinkCoverKV}
	assert.Equal(t, "provider p1 changed while the request was in progress", changed.Error())
	assert.NotContains(t, changed.Error(), errLinkCoverKV.Error(), "the cause is not in the message")
	assert.ErrorIs(t, changed, errLinkCoverKV)
	assert.NoError(t, (&ProviderChangedError{ProviderID: "p1"}).Unwrap())

	invalid := &ProviderIDInvalidError{ProviderID: "a/b", Reason: "must not contain '/'"}
	assert.Equal(t, "invalid provider ID a/b: must not contain '/'", invalid.Error())
}

// linkCoverProviders fails provider reads or updates on demand.
type linkCoverProviders struct {
	ProviderStorage
	getErr    error
	updateErr error
}

func (p *linkCoverProviders) GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.ProviderStorage.GetProvider(ctx, tenantID, providerID)
}

func (p *linkCoverProviders) UpdateProvider(ctx context.Context, provider *ExternalProvider) error {
	if p.updateErr != nil {
		return p.updateErr
	}
	return p.ProviderStorage.UpdateProvider(ctx, provider)
}

// linkCoverLinks fails link writes on demand.
type linkCoverLinks struct {
	FederationStorage
	createErr error
}

func (l *linkCoverLinks) CreateLink(ctx context.Context, link *FederatedIdentity) error {
	if l.createErr != nil {
		return l.createErr
	}
	return l.FederationStorage.CreateLink(ctx, link)
}

func TestLinkKeyCover_UpdateProvider_Refusals(t *testing.T) {
	ctx := context.Background()
	providers := &linkCoverProviders{ProviderStorage: NewMemoryProviderStorage()}
	manager, _, _ := newKeyTestManager(t, providers, NewMemoryFederationStorage())

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-update"
	provider.ApplyDefaults()
	stored := persistTestProvider(t, providers, provider)

	invalid := *stored
	invalid.TenantID = ""
	require.Error(t, manager.UpdateProvider(ctx, &invalid))

	providers.getErr = errLinkCoverKV
	next := *stored
	err := manager.UpdateProvider(ctx, &next)
	assert.ErrorIs(t, err, errLinkCoverKV, "a failed provider read refuses the update")
	providers.getErr = nil

	providers.updateErr = errLinkCoverKV
	next = *stored
	err = manager.UpdateProvider(ctx, &next)
	assert.ErrorIs(t, err, errLinkCoverKV)
	providers.updateErr = nil

	current, err := providers.GetProvider(ctx, "tenant1", stored.ID)
	require.NoError(t, err)
	assert.True(t, current.Created.Equal(stored.Created), "the refused updates leave the provider as it was")
}

func TestLinkKeyCover_LinkAccount_Refusals(t *testing.T) {
	ctx := context.Background()
	var body atomic.Value
	body.Store(`{"sub":"ext-1","email":"a@example.com","email_verified":true}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srv.Close)

	providers := &linkCoverProviders{ProviderStorage: NewMemoryProviderStorage()}
	links := &linkCoverLinks{FederationStorage: NewMemoryFederationStorage()}
	manager, identityStore, _ := newKeyTestManager(t, providers, links)

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-cover"
	provider.UserInfoURL = srv.URL
	provider.ApplyDefaults()
	persistTestProvider(t, providers, provider)

	alice, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, ID: "user-a", Email: "a@example.com", Username: "user-a"})
	require.NoError(t, err)
	bob, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, ID: "user-b", Email: "b@example.com", Username: "user-b"})
	require.NoError(t, err)

	providers.getErr = errLinkCoverKV
	err = manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, "tok")
	assert.ErrorIs(t, err, errLinkCoverKV, "a failed provider read refuses the link")
	providers.getErr = nil

	body.Store(`{"email":"a@example.com"}`)
	require.Error(t, manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, "tok"), "a userinfo answer without a subject links nothing")
	body.Store(`{"sub":"ext-1","email":"a@example.com","email_verified":true}`)

	links.createErr = errLinkCoverKV
	err = manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, "tok")
	assert.ErrorIs(t, err, errLinkCoverKV)
	links.createErr = nil

	require.NoError(t, manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, "tok"))

	require.Error(t, manager.LinkAccount(ctx, bob.ID, "tenant1", provider.ID, "tok"), "the subject is linked to another user")
	bobLinks, err := links.GetLinksByUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.Empty(t, bobLinks)

	body.Store(`{"sub":"ext-2","email":"a@example.com","email_verified":true}`)
	err = manager.LinkAccount(ctx, alice.ID, "tenant1", provider.ID, "tok")
	assert.ErrorIs(t, err, ErrFederatedIdentityAlreadyLinked, "a user has one link per provider")

	got, err := links.GetLinkByExternal(ctx, provider.ID, "ext-1")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, got.UserID)
	_, err = links.GetLinkByExternal(ctx, provider.ID, "ext-2")
	assert.ErrorIs(t, err, ErrLinkNotFound)
}

// A failed external-index delete keeps the link record, so the link stays
// findable and a retry of the delete finishes the cleanup.
func TestLinkKeyCover_BackendDeleteLink_IndexDeleteErrorKeepsRecord(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	link := testLink("acme", 1, "l-x", "p", "x")
	require.NoError(t, store.CreateLink(ctx, link))

	fail.failOn("Put", linkExternalIdxKey("p", "x"))
	require.ErrorIs(t, store.DeleteLink(ctx, link.ID), errLinkCoverKV)
	fail.failOn("", "")

	got, err := store.GetLinkByExternal(ctx, "p", "x")
	require.NoError(t, err)
	assert.Equal(t, link.ID, got.ID)

	require.NoError(t, store.DeleteLink(ctx, link.ID))
	_, err = store.GetLinkByExternal(ctx, "p", "x")
	require.ErrorIs(t, err, ErrLinkNotFound)
	require.NoError(t, store.CreateLink(ctx, testLink("acme", 2, "l-y", "p", "x")))
}

// TestLinkKeyCover_BackendDeleteLink_KeepsIndexTakenOverByAnotherLink: once
// a later link of the same subject owns the external index, deleting the
// earlier link must not release that index entry.
func TestLinkKeyCover_BackendDeleteLink_KeepsIndexTakenOverByAnotherLink(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	a := testLink("acme", 1, "l-a", "p", "sub-1")
	require.NoError(t, store.CreateLink(ctx, a))

	// Link B takes over the subject's index entries.
	require.NoError(t, fail.Delete(ctx, linkExternalIdxKey("p", "sub-1")))
	require.NoError(t, fail.Delete(ctx, legacyLinkExternalIdxKey("p", "sub-1")))
	b := testLink("acme", 2, "l-b", "p", "sub-1")
	require.NoError(t, store.CreateLink(ctx, b))

	require.NoError(t, store.DeleteLink(ctx, a.ID))
	got, err := store.GetLinkByExternal(ctx, "p", "sub-1")
	require.NoError(t, err, "the index entry of the later link must survive")
	assert.Equal(t, b.ID, got.ID)

	require.NoError(t, store.DeleteLink(ctx, b.ID))
	_, err = store.GetLinkByExternal(ctx, "p", "sub-1")
	require.ErrorIs(t, err, ErrLinkNotFound)
}

// TestCreateLink_OrphanIndexFromInterruptedWriteIsReclaimed: an external
// index entry naming a link record that does not exist (what a write
// stopped between reserving the index and storing the record left) must
// not hold the subject for good.
func TestCreateLink_OrphanIndexFromInterruptedWriteIsReclaimed(t *testing.T) {
	fail, store, ctx := newLinkCoverBackend(t)
	orphanID := ensureTenantEncoded("acme", "l-lost")
	require.NoError(t, fail.Put(ctx, linkExternalIdxKey("p", "sub-1"), []byte(orphanID)))

	_, err := store.GetLinkByExternal(ctx, "p", "sub-1")
	require.ErrorIs(t, err, ErrLinkNotFound)

	link := testLink("acme", 1, "l-new", "p", "sub-1")
	require.NoError(t, store.CreateLink(ctx, link))
	got, err := store.GetLinkByExternal(ctx, "p", "sub-1")
	require.NoError(t, err)
	assert.Equal(t, link.ID, got.ID)
}

// TestEmailLink_RefusedLinkKeepsRoles pins that an email link whose link
// write is refused leaves the user's roles as they were.
func TestEmailLink_RefusedLinkKeepsRoles(t *testing.T) {
	ctx := context.Background()
	inner := NewMemoryProviderStorage()
	wrapper := &changingProviderStorage{ProviderStorage: inner}
	links := NewMemoryFederationStorage()
	manager, identityStore, _ := newKeyTestManager(t, wrapper, links)

	roleA, err := identityStore.CreateRole(ctx, "tenant1", CreateRoleOptions{ID: "role-a", Name: "role-a"})
	require.NoError(t, err)
	roleB, err := identityStore.CreateRole(ctx, "tenant1", CreateRoleOptions{ID: "role-b", Name: "role-b"})
	require.NoError(t, err)
	user, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, Email: "linkable@example.com", Username: "linkable"})
	require.NoError(t, err)
	require.NoError(t, identityStore.AssignRole(ctx, "tenant1", user.ID, roleA.ID))
	manager.linkGuard = accountLinkGuard{roles: []*Role{roleA}, mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}

	provider := createTestProvider("tenant1", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-link"
	provider.AutoProvision = false
	provider.AllowLinking = true
	provider.ClaimMappings.Groups = "groups"
	provider.ClaimMappings.GroupRoleMappings = []GroupRoleMapping{{Group: "eng", RoleID: roleB.ID}}
	loaded := persistTestProvider(t, inner, provider)
	wrapper.changeAt = 2
	wrapper.change = func(context.Context) error { return recreateProvider(ctx, inner, loaded) }

	claims := map[string]interface{}{
		"sub":            "link-user",
		"email":          "linkable@example.com",
		"email_verified": true,
		"groups":         []interface{}{"eng"},
	}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
	_, err = manager.processAuthentication(ctx, loaded, claims, state)
	requireProviderChanged(t, err)

	roles, err := identityStore.GetUserRoles(ctx, "tenant1", user.ID)
	require.NoError(t, err)
	ids := make([]string, 0, len(roles))
	for _, r := range roles {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{roleA.ID}, ids, "a refused link must not change the user's roles")
}

// lookupFailingLinkStore answers a store error for the first external
// lookup (the login's link resolution) and answers later ones from the
// store, so a login that ignored the error would go on to link.
type lookupFailingLinkStore struct {
	*MemoryFederationStorage
	mu     sync.Mutex
	failed bool
}

func (s *lookupFailingLinkStore) GetLinkByExternal(ctx context.Context, providerID, externalID string) (*FederatedIdentity, error) {
	s.mu.Lock()
	first := !s.failed
	s.failed = true
	s.mu.Unlock()
	if first {
		return nil, errors.New("store unavailable")
	}
	return s.MemoryFederationStorage.GetLinkByExternal(ctx, providerID, externalID)
}

// TestProcessAuthentication_LinkLookupErrorStopsLogin pins that a failed
// link lookup is not read as "no link": the login stops before linking or
// provisioning.
func TestProcessAuthentication_LinkLookupErrorStopsLogin(t *testing.T) {
	ctx := context.Background()
	providers := NewMemoryProviderStorage()
	inner := NewMemoryFederationStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, &lookupFailingLinkStore{MemoryFederationStorage: inner})

	provider := createTestProvider("tenant1", "okta")
	provider.ApplyDefaults()
	provider.ID = "provider-jit"
	provider.AutoProvision = true
	provider.AllowLinking = true
	loaded := persistTestProvider(t, providers, provider)

	claims := map[string]interface{}{"sub": "jit-user", "email": "jit@example.com", "email_verified": true}
	state := &FederationCallbackState{Nonce: "n", ProviderID: loaded.ID, TenantID: "tenant1"}
	_, err := manager.processAuthentication(ctx, loaded, claims, state)
	require.Error(t, err)

	_, err = identityStore.GetUserByEmail(ctx, "tenant1", "jit@example.com")
	assert.Error(t, err, "no user is provisioned")
	linked, err := inner.HasLinksForProvider(ctx, "tenant1", loaded.ID)
	require.NoError(t, err)
	assert.False(t, linked, "no link is created")
}
