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
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// hasLinksHookStore runs afterHas once, after the first provider link check
// answered, so a test can write a link between the check and the delete.
type hasLinksHookStore struct {
	*hookedLinkStore
	afterHas func()
}

func (h *hasLinksHookStore) HasLinksForProvider(ctx context.Context, tenantID, providerID string) (bool, error) {
	linked, err := h.MemoryFederationStorage.HasLinksForProvider(ctx, tenantID, providerID)
	if hook := h.afterHas; hook != nil {
		h.afterHas = nil
		hook()
	}
	return linked, err
}

// newDeleteRaceManager builds one server's federation manager over the shared
// provider and link stores, with the production link guard over a plain
// account, as the server wires one.
func newDeleteRaceManager(t *testing.T, providers ProviderStorage, links FederationStorage, users *IdentityStore) *DefaultFederationManager {
	t.Helper()
	manager, err := NewFederationManager(
		WithProviderStorage(providers),
		WithLinkStorage(links),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(users),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
		WithFederationLinkTargetGuard(accountLinkGuard{mfa: NewMemoryMFAStorage(), lister: stubLinkLister{}}),
		WithFederationHTTPClient(loopbackIdPTestClient()),
	)
	require.NoError(t, err)
	return manager
}

type deleteRaceFixture struct {
	providers *MemoryProviderStorage
	links     *hasLinksHookStore
	users     *IdentityStore
	a, b      *DefaultFederationManager
	provider  *ExternalProvider
	body      *atomic.Value
}

func newDeleteRaceFixture(t *testing.T) *deleteRaceFixture {
	t.Helper()
	f := &deleteRaceFixture{
		providers: NewMemoryProviderStorage(),
		links:     &hasLinksHookStore{hookedLinkStore: &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}},
		users: NewIdentityStore(IdentityStoreOptions{
			UserStorage: newMockUserStorage(),
			RoleStorage: newMockRoleStorage(),
		}),
		body: &atomic.Value{},
	}
	f.a = newDeleteRaceManager(t, f.providers, f.links, f.users)
	f.b = newDeleteRaceManager(t, f.providers, f.links, f.users)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(f.body.Load().(string)))
	}))
	t.Cleanup(srv.Close)

	provider := createTestProvider("tenant1", "okta")
	provider.ID = "provider-del"
	provider.UserInfoURL = srv.URL
	provider.ApplyDefaults()
	f.provider = persistTestProvider(t, f.providers, provider)
	return f
}

// link links a new account with the given name through manager B.
func (f *deleteRaceFixture) link(t *testing.T, name string) (uint64, error) {
	t.Helper()
	ctx := context.Background()
	user, err := f.users.CreateUser(ctx, "tenant1", CreateUserOptions{ID: "user-" + name, Email: name + "@example.com", Username: "u" + name, Lifecycle: LifecycleActive})
	require.NoError(t, err)
	f.body.Store(`{"sub":"ext-` + name + `","email":"` + name + `@example.com","email_verified":true,"name":"U"}`)
	return user.ID, f.b.LinkAccount(ctx, user.ID, "tenant1", f.provider.ID, "token-"+name)
}

func (f *deleteRaceFixture) providerLinks(t *testing.T, userID uint64) []*FederatedIdentity {
	t.Helper()
	links, err := f.links.GetLinksByUser(context.Background(), userID)
	require.NoError(t, err)
	var out []*FederatedIdentity
	for _, l := range links {
		if l.ProviderID == f.provider.ID {
			out = append(out, l)
		}
	}
	return out
}

func withoutRolesAssign(ctx context.Context) context.Context {
	return WithCallerGrantDecider(ctx, func(context.Context, string, string) error {
		return errors.New("roles:assign is not held")
	})
}

func requireLinkRefusedProviderChanged(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var changed *ProviderChangedError
	require.ErrorAs(t, err, &changed)
}

// TestDeleteProvider_LinkWrittenBeforeCheck_NeedsGrant: a link another server
// wrote before the delete's link check makes the delete take roles:assign;
// without it the delete is refused, the link stays, and the provider takes
// links again.
func TestDeleteProvider_LinkWrittenBeforeCheck_NeedsGrant(t *testing.T) {
	f := newDeleteRaceFixture(t)
	userID, err := f.link(t, "first")
	require.NoError(t, err)

	err = f.a.DeleteProvider(withoutRolesAssign(context.Background()), "tenant1", f.provider.ID)
	var grantErr *ProviderDeleteGrantError
	require.ErrorAs(t, err, &grantErr)
	assert.Len(t, f.providerLinks(t, userID), 1, "the refused delete keeps the link")

	_, err = f.providers.GetProvider(context.Background(), "tenant1", f.provider.ID)
	require.NoError(t, err, "the refused delete keeps the provider")
	secondID, err := f.link(t, "second")
	require.NoError(t, err, "the refused delete leaves the provider open to links")
	assert.Len(t, f.providerLinks(t, secondID), 1)
}

// TestDeleteProvider_LinkWrittenAfterCheck_IsRefused: a link another server
// tries to write after the delete's link check is refused, so the delete that
// found no link needs no roles:assign and leaves no link behind.
func TestDeleteProvider_LinkWrittenAfterCheck_IsRefused(t *testing.T) {
	f := newDeleteRaceFixture(t)
	var userID uint64
	var linkErr error
	f.links.afterHas = func() { userID, linkErr = f.link(t, "late") }

	// A provider that can gain links takes roles:assign to delete (#2882).
	require.NoError(t, f.a.DeleteProvider(withRolesAssign(context.Background()), "tenant1", f.provider.ID))
	require.NotZero(t, userID, "the hook ran")
	requireLinkRefusedProviderChanged(t, linkErr)
	assert.Empty(t, f.providerLinks(t, userID), "the refused link is gone")
	_, err := f.providers.GetProvider(context.Background(), "tenant1", f.provider.ID)
	require.Error(t, err, "the provider is deleted")
}

// failFirstDeleteKV fails the first Delete of key and passes every other
// call through.
type failFirstDeleteKV struct {
	interfaces.KVStore
	key    string
	failed bool
}

func (k *failFirstDeleteKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).PutIfAbsent(ctx, key, value)
}

func (k *failFirstDeleteKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).CompareAndSwap(ctx, key, expected, next)
}

func (k *failFirstDeleteKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if key == k.key && !k.failed {
		k.failed = true
		return false, errors.New("index delete failed")
	}
	return k.KVStore.(linkIndexConditionalDeleter).CompareAndDelete(ctx, key, expected)
}

func (k *failFirstDeleteKV) Delete(ctx context.Context, key string) error {
	if key == k.key && !k.failed {
		k.failed = true
		return errors.New("index delete failed")
	}
	return k.KVStore.Delete(ctx, key)
}

// TestDeleteProvider_RetryClearsOrphanExternalIndex checks a provider delete
// whose last external index removal failed: the link record is gone, so the
// retry finds no links, and it must still remove the index left behind, or
// the subject stays taken for any provider later registered under the ID.
func TestDeleteProvider_RetryClearsOrphanExternalIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	extKey := linkExternalIdxKey("p", "ext-1")
	failing := &failFirstDeleteKV{KVStore: kv, key: extKey}
	links := NewBackendFederationStorage(failing)
	providers := NewMemoryProviderStorage()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mgr := newIncarnationTestManager(t, providers, links, now)
	ctx := tenantctx.WithTenant(withEveryGrant(context.Background()), "acme")
	granted := WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	cur, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
		ID: "l-1", UserID: 7, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1",
		ProviderCreated: cur.Created, Created: now, Updated: now,
	}))

	require.Error(t, mgr.DeleteProvider(granted, "acme", "p"), "the first delete fails on the index removal")
	require.True(t, failing.failed)
	require.NoError(t, mgr.DeleteProvider(granted, "acme", "p"))

	_, err = kv.Get(ctx, extKey)
	require.True(t, dberrors.IsNotFound(err), "the retry must remove the orphan external index, got %v", err)

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	again, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.NoError(t, mgr.createLinkForCurrentProvider(ctx, "acme", again, "test", &FederatedIdentity{
		ID: "l-2", UserID: 8, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1", Created: now, Updated: now,
	}), "the subject must be free for the provider registered again")
}

// TestDeleteProvider_LinkRemovalFails_ClearsDeletePending pins that a delete
// refused because the provider's links could not be removed reopens the
// provider to links.
func TestDeleteProvider_LinkRemovalFails_ClearsDeletePending(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	failing := &failFirstDeleteKV{KVStore: kv, key: linkExternalIdxKey("p", "ext-1")}
	links := NewBackendFederationStorage(failing)
	providers := NewMemoryProviderStorage()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mgr := newIncarnationTestManager(t, providers, links, now)
	ctx := tenantctx.WithTenant(withEveryGrant(context.Background()), "acme")
	granted := WithCallerGrantDecider(ctx, func(_ context.Context, resource, action string) error {
		if resource == "roles" && action == "assign" {
			return nil
		}
		return errors.New("denied")
	})

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	cur, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.NoError(t, links.CreateLink(ctx, &FederatedIdentity{
		ID: "l-1", UserID: 7, TenantID: "acme", ProviderID: "p", ExternalID: "ext-1",
		ProviderCreated: cur.Created, Created: now, Updated: now,
	}))

	require.Error(t, mgr.DeleteProvider(granted, "acme", "p"), "the delete fails on the link removal")
	require.True(t, failing.failed)
	stored, err := mgr.GetProvider(ctx, "acme", "p")
	require.NoError(t, err, "a refused delete keeps the provider")
	require.False(t, stored.DeletePending, "a refused delete clears its marker")
}

// TestDeleteProvider_RecordDeleteFails_ClearsDeletePending pins the same for
// a delete whose provider record could not be removed.
func TestDeleteProvider_RecordDeleteFails_ClearsDeletePending(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	failing := &failFirstDeleteKV{KVStore: kv, key: providerRecKey("p")}
	providers := NewBackendProviderStorage(failing)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mgr := newIncarnationTestManager(t, providers, NewMemoryFederationStorage(), now)
	ctx := tenantctx.WithTenant(withEveryGrant(context.Background()), "acme")
	granted := WithCallerGrantDecider(ctx, func(_ context.Context, resource, action string) error {
		if resource == "roles" && action == "assign" {
			return nil
		}
		return errors.New("denied")
	})

	require.NoError(t, mgr.RegisterProvider(ctx, linksTestProvider("acme", "p")))
	require.Error(t, mgr.DeleteProvider(granted, "acme", "p"), "the delete fails on the record removal")
	require.True(t, failing.failed)
	stored, err := mgr.GetProvider(ctx, "acme", "p")
	require.NoError(t, err, "a refused delete keeps the provider")
	require.False(t, stored.DeletePending, "a refused delete clears its marker")
}

// TestDeleteProviderIf_ReturnsNameIndexReleaseFailure pins that a delete
// whose name-index release fails reports the failure instead of success: a
// stale index would block registering the name again.
func TestDeleteProviderIf_ReturnsNameIndexReleaseFailure(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	p := linksTestProvider("acme", "p")
	failing := &failFirstDeleteKV{KVStore: kv, key: providerNameIdxKey(p.Name)}
	providers := NewBackendProviderStorage(failing)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	require.NoError(t, providers.CreateProvider(ctx, p))
	stored, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)

	err = providers.DeleteProviderIf(ctx, "acme", "p", stored.Created)
	require.Error(t, err, "a failed name-index release is reported")
	require.True(t, failing.failed)
	var qb *dberrors.QBError
	require.ErrorAs(t, err, &qb)
	require.Equal(t, dberrors.ErrInternal, qb.Code)
	require.Contains(t, err.Error(), "name index was not released")
}

// TestDeleteProvider_DelayedPastReRegister_KeepsNewProvider delays a delete
// after its link check while another server deletes the provider and
// registers a new one under the same ID: the delayed delete refuses and the
// new provider stays, unmarked, on both provider stores.
func TestDeleteProvider_DelayedPastReRegister_KeepsNewProvider(t *testing.T) {
	stores := map[string]func() ProviderStorage{
		"memory": func() ProviderStorage { return NewMemoryProviderStorage() },
		"backend": func() ProviderStorage {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			return NewBackendProviderStorage(kv)
		},
	}
	for name, newStore := range stores {
		t.Run(name, func(t *testing.T) {
			providers := newStore()
			links := &hasLinksHookStore{hookedLinkStore: &hookedLinkStore{MemoryFederationStorage: NewMemoryFederationStorage()}}
			nowA := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			mgrA := newIncarnationTestManager(t, providers, links, nowA)
			mgrB := newIncarnationTestManager(t, providers, links, nowA.Add(time.Hour))
			ctx := tenantctx.WithTenant(context.Background(), "acme")
			ctx = WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })

			require.NoError(t, mgrA.RegisterProvider(ctx, linksTestProvider("acme", "p")))
			old, err := mgrA.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)

			var hookErr error
			links.afterHas = func() {
				if hookErr = mgrB.DeleteProvider(ctx, "acme", "p"); hookErr != nil {
					return
				}
				hookErr = mgrB.RegisterProvider(ctx, linksTestProvider("acme", "p"))
			}

			require.Error(t, mgrA.DeleteProvider(ctx, "acme", "p"), "the delayed delete refuses")
			require.NoError(t, hookErr, "the other server deleted and re-registered the provider")
			stored, err := mgrA.GetProvider(ctx, "acme", "p")
			require.NoError(t, err, "the re-registered provider stays")
			require.False(t, stored.Created.Equal(old.Created), "the stored provider is the new incarnation")
			require.False(t, stored.DeletePending, "the delayed delete leaves no marker on the new provider")
		})
	}
}

// staleNameFixture registers provider p and deletes it with a failed name
// index release, so the index of p's name outlives its provider.
func staleNameFixture(t *testing.T) (*failFirstDeleteKV, *BackendProviderStorage, context.Context, string) {
	t.Helper()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	p := linksTestProvider("acme", "p")
	failing := &failFirstDeleteKV{KVStore: kv, key: providerNameIdxKey(p.Name)}
	providers := NewBackendProviderStorage(failing)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, providers.CreateProvider(ctx, p))
	stored, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.Error(t, providers.DeleteProviderIf(ctx, "acme", "p", stored.Created))
	require.True(t, failing.failed, "the name index release failed")
	idx, err := failing.Get(ctx, providerNameIdxKey(p.Name))
	require.NoError(t, err, "the name index outlived its provider")
	require.Equal(t, "p", string(idx))
	return failing, providers, ctx, p.Name
}

// requireProviderNameExists asserts err is the typed name-in-use conflict.
func requireProviderNameExists(t *testing.T, err error) {
	t.Helper()
	requireErrorCode(t, err, dberrors.ErrAlreadyExists)
	var nameErr *ProviderNameExistsError
	require.ErrorAs(t, err, &nameErr)
}

// readFailKV fails every Get of key with err and passes every other call
// through.
type readFailKV struct {
	*failFirstDeleteKV
	key string
	err error
}

func (k *readFailKV) Get(ctx context.Context, key string) ([]byte, error) {
	if key == k.key {
		return nil, k.err
	}
	return k.failFirstDeleteKV.Get(ctx, key)
}

// nameBarrierKV holds the first two reservations of key until both have
// arrived, so two registrations pass their name checks before either
// reserves the index.
type nameBarrierKV struct {
	*failFirstDeleteKV
	key     string
	arrived atomic.Int32
	both    chan struct{}
}

func (k *nameBarrierKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if key == k.key {
		switch k.arrived.Add(1) {
		case 1:
			select {
			case <-k.both:
			case <-time.After(10 * time.Second):
			}
		case 2:
			close(k.both)
		}
	}
	return k.failFirstDeleteKV.PutIfAbsent(ctx, key, value)
}

// reRegisterBeforeReleaseKV runs hook once, just before the first conditional
// delete of key.
type reRegisterBeforeReleaseKV struct {
	*failFirstDeleteKV
	key  string
	hook func()
}

func (k *reRegisterBeforeReleaseKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if key == k.key && k.hook != nil {
		hook := k.hook
		k.hook = nil
		hook()
	}
	return k.failFirstDeleteKV.CompareAndDelete(ctx, key, expected)
}

// TestBackendProviderName_RegisterAfterFailedRelease checks that a name whose
// index outlived its provider can be registered again, under a new provider
// ID and under the same one.
func TestBackendProviderName_RegisterAfterFailedRelease(t *testing.T) {
	for _, id := range []string{"q", "p"} {
		t.Run("id="+id, func(t *testing.T) {
			_, providers, ctx, name := staleNameFixture(t)
			again := linksTestProvider("acme", id)
			again.Name = name
			require.NoError(t, providers.CreateProvider(ctx, again))
			got, err := providers.GetProviderByName(ctx, "acme", name)
			require.NoError(t, err)
			require.Equal(t, id, got.ID)
			require.Equal(t, again.Created.UnixNano(), got.Created.UnixNano())
		})
	}
}

// TestBackendProviderName_StaleNameReadErrorRefuses checks that a store error
// on the index read, or on the read of the record it names, refuses the
// registration and leaves the index and the records as they were.
func TestBackendProviderName_StaleNameReadErrorRefuses(t *testing.T) {
	injected := errors.New("store read failed")
	for _, tc := range []struct{ name, key string }{
		{"index", providerNameIdxKey(linksTestProvider("acme", "p").Name)},
		{"record", providerRecKey("p")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failing, _, ctx, name := staleNameFixture(t)
			providers := NewBackendProviderStorage(&readFailKV{failFirstDeleteKV: failing, key: tc.key, err: injected})
			again := linksTestProvider("acme", "q")
			again.Name = name
			err := providers.CreateProvider(ctx, again)
			require.ErrorIs(t, err, injected)

			idx, err := failing.Get(ctx, providerNameIdxKey(name))
			require.NoError(t, err, "the index stays")
			require.Equal(t, "p", string(idx))
			_, err = failing.Get(ctx, providerRecKey("q"))
			require.True(t, dberrors.IsNotFound(err), "no record is written")
			_, err = failing.Get(ctx, providerRecKey("p"))
			require.True(t, dberrors.IsNotFound(err), "the deleted record stays deleted")
		})
	}
}

// TestBackendProviderName_LiveNameStillRefused checks that a name whose
// provider exists is refused by create and by both rename paths.
func TestBackendProviderName_LiveNameStillRefused(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	providers := NewBackendProviderStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	live := linksTestProvider("acme", "p")
	require.NoError(t, providers.CreateProvider(ctx, live))

	dup := linksTestProvider("acme", "q")
	dup.Name = live.Name
	requireProviderNameExists(t, providers.CreateProvider(ctx, dup))
	_, err := providers.GetProvider(ctx, "acme", "q")
	require.ErrorIs(t, err, ErrProviderNotFound)

	other := linksTestProvider("acme", "r")
	require.NoError(t, providers.CreateProvider(ctx, other))
	read, err := providers.GetProvider(ctx, "acme", "r")
	require.NoError(t, err)
	rename := *read
	rename.Name = live.Name
	requireProviderNameExists(t, providers.UpdateProvider(ctx, &rename))
	rename = *read
	rename.Name = live.Name
	requireProviderNameExists(t, providers.updateProviderAt(ctx, &rename,
		providerVersion{Created: read.Created, Updated: read.Updated}))

	got, err := providers.GetProviderByName(ctx, "acme", live.Name)
	require.NoError(t, err)
	require.Equal(t, "p", got.ID)
	got, err = providers.GetProvider(ctx, "acme", "r")
	require.NoError(t, err)
	require.Equal(t, other.Name, got.Name, "a refused rename leaves the record")
}

// TestBackendProviderName_StaleNameHasOneWinner checks that two concurrent
// registrations over one stale name, both past the name check, leave exactly
// one provider holding the name.
func TestBackendProviderName_StaleNameHasOneWinner(t *testing.T) {
	failing, _, ctx, name := staleNameFixture(t)
	barrier := &nameBarrierKV{failFirstDeleteKV: failing, key: providerNameIdxKey(name), both: make(chan struct{})}
	providers := NewBackendProviderStorage(barrier)

	ids := []string{"q", "r"}
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		p := linksTestProvider("acme", id)
		p.Name = name
		wg.Add(1)
		go func(i int, p *ExternalProvider) {
			defer wg.Done()
			errs[i] = providers.CreateProvider(ctx, p)
		}(i, p)
	}
	wg.Wait()
	require.Equal(t, int32(2), barrier.arrived.Load(), "both registrations reached the reservation")

	winner, loser := -1, -1
	for i, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "only one registration succeeds")
			winner = i
			continue
		}
		requireProviderNameExists(t, err)
		loser = i
	}
	require.NotEqual(t, -1, winner)
	require.NotEqual(t, -1, loser)
	got, err := providers.GetProviderByName(ctx, "acme", name)
	require.NoError(t, err)
	require.Equal(t, ids[winner], got.ID, "the index names the winner")
	_, err = providers.GetProvider(ctx, "acme", ids[loser])
	require.ErrorIs(t, err, ErrProviderNotFound, "the loser leaves no record")
}

// TestBackendProviderName_RenameFailedReleaseFreesOldName checks that a
// rename whose old-index release fails still lands and returns the failure,
// the old name no longer resolves to the renamed provider, and another
// provider can take it.
func TestBackendProviderName_RenameFailedReleaseFreesOldName(t *testing.T) {
	renames := map[string]func(*BackendProviderStorage, context.Context, *ExternalProvider, *ExternalProvider) error{
		"UpdateProvider": func(s *BackendProviderStorage, ctx context.Context, next, _ *ExternalProvider) error {
			return s.UpdateProvider(ctx, next)
		},
		"updateProviderAt": func(s *BackendProviderStorage, ctx context.Context, next, read *ExternalProvider) error {
			return s.updateProviderAt(ctx, next, providerVersion{Created: read.Created, Updated: read.Updated})
		},
	}
	for name, rename := range renames {
		t.Run(name, func(t *testing.T) {
			kv := newRoutingTestKV()
			kv.barrierTenant("acme")
			p := linksTestProvider("acme", "p")
			oldName := p.Name
			failing := &failFirstDeleteKV{KVStore: kv, key: providerNameIdxKey(oldName)}
			providers := NewBackendProviderStorage(failing)
			ctx := tenantctx.WithTenant(context.Background(), "acme")
			require.NoError(t, providers.CreateProvider(ctx, p))
			read, err := providers.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)

			next := *read
			next.Name = "renamed"
			err = rename(providers, ctx, &next, read)
			requireErrorCode(t, err, dberrors.ErrInternal)
			require.ErrorContains(t, err, "old name index was not released")
			require.True(t, failing.failed, "the old-index release failed")
			stored, err := providers.GetProvider(ctx, "acme", "p")
			require.NoError(t, err)
			require.Equal(t, "renamed", stored.Name, "the rename lands")

			_, err = providers.GetProviderByName(ctx, "acme", oldName)
			require.ErrorIs(t, err, ErrProviderNotFound)
			got, err := providers.GetProviderByName(ctx, "acme", "renamed")
			require.NoError(t, err)
			require.Equal(t, "p", got.ID)

			taker := linksTestProvider("acme", "q")
			taker.Name = oldName
			require.NoError(t, providers.CreateProvider(ctx, taker))
			got, err = providers.GetProviderByName(ctx, "acme", oldName)
			require.NoError(t, err)
			require.Equal(t, "q", got.ID)
		})
	}
}

// TestUpdateProvider_RenameReleaseFailureIsReportedAndAudited checks that a
// rename through the manager that lands but cannot release the old name
// returns the failure, drops the provider's cached client and records a
// failed update, and that the renamed provider can be updated afterwards.
func TestUpdateProvider_RenameReleaseFailureIsReportedAndAudited(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	p := linksTestProvider("acme", "p")
	failing := &failFirstDeleteKV{KVStore: kv, key: providerNameIdxKey(p.Name)}
	providers := NewBackendProviderStorage(failing)
	manager := newIncarnationTestManager(t, providers, NewMemoryFederationStorage(), time.Now())
	audit := newFederationTestAuditLogger()
	manager.auditLogger = audit
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, providers.CreateProvider(ctx, p))
	read, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)

	manager.clientCacheMu.Lock()
	manager.clientCache[providerCacheKey(read)] = &oauthClientCacheEntry{expiresAt: time.Now().Add(time.Hour)}
	manager.clientCacheMu.Unlock()
	cached, _ := cachedForProvider(manager, "acme", "p")
	require.True(t, cached, "the client is cached before the rename")

	next := *read
	next.Name = "renamed"
	err = manager.UpdateProvider(ctx, &next)
	require.ErrorContains(t, err, "old name index was not released")
	require.True(t, failing.failed, "the old-index release failed")

	cached, _ = cachedForProvider(manager, "acme", "p")
	require.False(t, cached, "the rename drops the cached client")
	events := providerEvents(audit, "update")
	require.Len(t, events, 1)
	require.Equal(t, AuditOutcomeFailure, events[0].Outcome)
	require.Contains(t, events[0].Details, "error")

	again, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.Equal(t, "renamed", again.Name)
	require.NoError(t, manager.UpdateProvider(ctx, again))
	stored, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	require.Equal(t, "renamed", stored.Name)
	events = providerEvents(audit, "update")
	require.Len(t, events, 2)
	require.Equal(t, AuditOutcomeSuccess, events[1].Outcome)
}

// TestBackendProviderName_DeleteProviderReportsReleaseFailure checks that
// DeleteProvider returns a failed name release and that the name can be
// registered afterwards.
func TestBackendProviderName_DeleteProviderReportsReleaseFailure(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	p := linksTestProvider("acme", "p")
	failing := &failFirstDeleteKV{KVStore: kv, key: providerNameIdxKey(p.Name)}
	providers := NewBackendProviderStorage(failing)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, providers.CreateProvider(ctx, p))

	err := providers.DeleteProvider(ctx, "acme", "p")
	require.True(t, failing.failed)
	requireErrorCode(t, err, dberrors.ErrInternal)

	again := linksTestProvider("acme", "q")
	again.Name = p.Name
	require.NoError(t, providers.CreateProvider(ctx, again))
	got, err := providers.GetProviderByName(ctx, "acme", p.Name)
	require.NoError(t, err)
	require.Equal(t, "q", got.ID)
}

// TestBackendProviderName_ReleaseKeepsReRegisteredIndex checks that a
// provider written again under the same ID and name just before the release's
// conditional delete keeps its name index.
func TestBackendProviderName_ReleaseKeepsReRegisteredIndex(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	p := linksTestProvider("acme", "p")
	base := &failFirstDeleteKV{KVStore: kv, key: "never"}
	hooked := &reRegisterBeforeReleaseKV{failFirstDeleteKV: base, key: providerNameIdxKey(p.Name)}
	providers := NewBackendProviderStorage(hooked)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	require.NoError(t, providers.CreateProvider(ctx, p))
	stored, err := providers.GetProvider(ctx, "acme", "p")
	require.NoError(t, err)
	raw, err := kv.Get(ctx, providerRecKey("p"))
	require.NoError(t, err)

	hooked.hook = func() {
		require.NoError(t, kv.Put(ctx, providerRecKey("p"), raw))
	}
	require.NoError(t, providers.DeleteProviderIf(ctx, "acme", "p", stored.Created))
	require.Nil(t, hooked.hook, "the release ran its conditional delete")

	got, err := providers.GetProviderByName(ctx, "acme", p.Name)
	require.NoError(t, err, "the index still resolves after the release")
	require.Equal(t, "p", got.ID)
}
