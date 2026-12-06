// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// UpdateProvider reconciles the name index; DeleteProvider clears record + index.
func TestBackendProviderStorage_UpdateDeleteList(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendProviderStorage(kv)
	ctx := context.Background()

	if err := store.CreateProvider(ctx, testProvider("acme", "p1", "Okta")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	// Rename the provider; the old name index must stop resolving.
	p := testProvider("acme", "p1", "OktaRenamed")
	if err := store.UpdateProvider(ctx, p); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}
	if _, err := store.GetProviderByName(ctx, "acme", "Okta"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("old name index still resolves: %v", err)
	}
	byName, err := store.GetProviderByName(ctx, "acme", "OktaRenamed")
	if err != nil || byName.ID != "p1" {
		t.Fatalf("GetProviderByName(new) = %v, %v", byName, err)
	}

	// Updating a missing provider errors.
	if err := store.UpdateProvider(ctx, testProvider("acme", "missing", "X")); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("UpdateProvider(missing) err = %v, want ErrProviderNotFound", err)
	}

	// Rename collision: create a second provider then rename onto its name.
	if err := store.CreateProvider(ctx, testProvider("acme", "p2", "Auth0")); err != nil {
		t.Fatalf("CreateProvider(p2): %v", err)
	}
	if err := store.UpdateProvider(ctx, testProvider("acme", "p1", "Auth0")); err == nil {
		t.Fatal("UpdateProvider onto existing name want collision error")
	}

	// List with pagination across the two providers.
	all, err := store.ListProviders(ctx, "acme", ListOptions{})
	if err != nil || len(all) != 2 {
		t.Fatalf("ListProviders = %d, %v; want 2, nil", len(all), err)
	}
	page, err := store.ListProviders(ctx, "acme", ListOptions{Limit: 1})
	if err != nil || len(page) != 1 {
		t.Fatalf("ListProviders(limit 1) = %d, %v; want 1, nil", len(page), err)
	}
	none, err := store.ListProviders(ctx, "acme", ListOptions{Offset: 99})
	if err != nil || len(none) != 0 {
		t.Fatalf("ListProviders(offset 99) = %d, %v; want 0, nil", len(none), err)
	}

	// Delete the renamed provider; record + name index gone.
	if err := store.DeleteProvider(ctx, "acme", "p1"); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	if _, err := store.GetProvider(ctx, "acme", "p1"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("GetProvider after delete err = %v, want ErrProviderNotFound", err)
	}

	// Delete of a missing provider errors.
	if err := store.DeleteProvider(ctx, "acme", "p1"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("DeleteProvider(missing) err = %v, want ErrProviderNotFound", err)
	}
}

// providerWriteRaceKV runs interfere once, just before the first write to
// key, by Put or by CompareAndSwap, so a test can change the record between
// a writer's read and its write.
type providerWriteRaceKV struct {
	*routingTestKV
	key       string
	interfere func(ctx context.Context, inner *routingTestKV)
}

func (k *providerWriteRaceKV) race(ctx context.Context, key string) {
	if f := k.interfere; f != nil && key == k.key {
		k.interfere = nil
		f(ctx, k.routingTestKV)
	}
}

func (k *providerWriteRaceKV) Put(ctx context.Context, key string, value []byte) error {
	k.race(ctx, key)
	return k.routingTestKV.Put(ctx, key, value)
}

func (k *providerWriteRaceKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.race(ctx, key)
	return k.routingTestKV.CompareAndSwap(ctx, key, expected, next)
}

func newProviderWriteRaceStore(t *testing.T) (*BackendProviderStorage, *providerWriteRaceKV, context.Context) {
	t.Helper()
	inner := newRoutingTestKV()
	inner.barrierTenant("acme")
	kv := &providerWriteRaceKV{routingTestKV: inner, key: providerRecKey("p1")}
	store := NewBackendProviderStorage(kv)
	ctx := context.Background()
	if err := store.CreateProvider(ctx, testProvider("acme", "p1", "Okta")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	return store, kv, tenantctx.WithTenant(ctx, "acme")
}

// TestSetProviderDeletePending_DoesNotRestoreAChangedProvider checks that
// the deletion marker does not write back the provider it read: a change
// made between its read and its write is kept, and the marker still lands.
func TestSetProviderDeletePending_DoesNotRestoreAChangedProvider(t *testing.T) {
	store, kv, tctx := newProviderWriteRaceStore(t)
	kv.interfere = func(ctx context.Context, inner *routingTestKV) {
		changed, err := store.GetProvider(ctx, "acme", "p1")
		if err != nil {
			t.Fatalf("GetProvider: %v", err)
		}
		changed.ClientID = "changed-client"
		data, err := json.Marshal(changed)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if err := inner.Put(tctx, providerRecKey("p1"), data); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}

	if err := store.SetProviderDeletePending(context.Background(), "acme", "p1", true); err != nil {
		t.Fatalf("SetProviderDeletePending: %v", err)
	}
	got, err := store.GetProvider(context.Background(), "acme", "p1")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if got.ClientID != "changed-client" {
		t.Fatalf("ClientID = %q, want the concurrent change kept", got.ClientID)
	}
	if !got.DeletePending {
		t.Fatal("DeletePending = false, want the marker set")
	}
}

// TestSetProviderDeletePending_DeletedProviderStaysDeleted checks that the
// deletion marker does not bring back a provider deleted between its read
// and its write.
func TestSetProviderDeletePending_DeletedProviderStaysDeleted(t *testing.T) {
	store, kv, tctx := newProviderWriteRaceStore(t)
	kv.interfere = func(_ context.Context, inner *routingTestKV) {
		if err := inner.Delete(tctx, providerRecKey("p1")); err != nil {
			t.Fatalf("Delete: %v", err)
		}
	}

	err := store.SetProviderDeletePending(context.Background(), "acme", "p1", false)
	if !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("SetProviderDeletePending err = %v, want ErrProviderNotFound", err)
	}
	if _, err := store.GetProvider(context.Background(), "acme", "p1"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("GetProvider err = %v, want the deleted provider to stay deleted", err)
	}
}

// UpdateLink reconciles external + user indexes; DeleteLink clears everything.
func TestBackendFederationStorage_UpdateDeleteLink(t *testing.T) {
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 30001, "l1", "p1", "ext-123")
	if err := store.CreateLink(ctx, link); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	// Change external id and owner; both indexes must follow.
	updated := testLink("acme", 30002, link.ID, "p1", "ext-456")
	if err := store.UpdateLink(ctx, updated); err != nil {
		t.Fatalf("UpdateLink: %v", err)
	}
	if _, err := store.GetLinkByExternal(ctx, "p1", "ext-123"); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("old external index still resolves: %v", err)
	}
	byExt, err := store.GetLinkByExternal(ctx, "p1", "ext-456")
	if err != nil || byExt.UserID != 30002 {
		t.Fatalf("GetLinkByExternal(new) = %v, %v", byExt, err)
	}
	byUser, err := store.GetLinksByUser(ctx, 30002)
	if err != nil || len(byUser) != 1 {
		t.Fatalf("GetLinksByUser(u2) = %d, %v; want 1, nil", len(byUser), err)
	}

	// Updating a missing link errors.
	missing := testLink("acme", 30009, "missing", "p1", "ext-x")
	if err := store.UpdateLink(ctx, missing); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("UpdateLink(missing) err = %v, want ErrLinkNotFound", err)
	}

	// DeleteLink clears the record plus indexes.
	if err := store.DeleteLink(ctx, link.ID); err != nil {
		t.Fatalf("DeleteLink: %v", err)
	}
	if _, err := store.GetLink(ctx, link.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("GetLink after delete err = %v, want ErrLinkNotFound", err)
	}
	if _, err := store.GetLinkByExternal(ctx, "p1", "ext-456"); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("external index survived DeleteLink: %v", err)
	}

	// Delete of a missing link errors.
	if err := store.DeleteLink(ctx, link.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("DeleteLink(missing) err = %v, want ErrLinkNotFound", err)
	}
}

// racingUserIdxKV fails the first user-index Put. Before failing it, it runs
// race once: the test uses it to land a concurrent create of the same
// external subject between the failing create's index write and its rollback.
type racingUserIdxKV struct {
	interfaces.KVStore
	race   func(ctx context.Context, kv interfaces.KVStore)
	failed bool
}

var errRacingUserIdxKV = errors.New("injected user-index put failure")

func (k *racingUserIdxKV) Put(ctx context.Context, key string, value []byte) error {
	if !k.failed && strings.HasPrefix(key, keyPrefixLinkUserIdx) {
		k.failed = true
		if k.race != nil {
			k.race(ctx, k.KVStore)
		}
		return errRacingUserIdxKV
	}
	return k.KVStore.Put(ctx, key, value)
}

func (k *racingUserIdxKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).PutIfAbsent(ctx, key, value)
}

func (k *racingUserIdxKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).CompareAndSwap(ctx, key, expected, next)
}

func TestCreateLinkRollback_KeepsConcurrentCreatesExternalIndex(t *testing.T) {
	base := newRoutingTestKV()
	base.barrierTenant("acme")
	linkB := testLink("acme", 30002, "lb", "p1", "ext-race")
	linkB.ID = ensureTenantEncoded("acme", linkB.ID)
	kv := &racingUserIdxKV{
		KVStore: base,
		race: func(ctx context.Context, inner interfaces.KVStore) {
			// B completes: its record and its external index are stored,
			// overwriting the index A wrote a moment ago.
			data, err := json.Marshal(linkB)
			if err != nil {
				t.Fatalf("marshal B: %v", err)
			}
			if err := inner.Put(ctx, linkRecKey(linkB.ID), data); err != nil {
				t.Fatalf("put B record: %v", err)
			}
			if err := inner.Put(ctx, linkExternalIdxKey("p1", "ext-race"), []byte(linkB.ID)); err != nil {
				t.Fatalf("put B index: %v", err)
			}
		},
	}
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	linkA := testLink("acme", 30001, "la", "p1", "ext-race")
	if err := store.CreateLink(ctx, linkA); !errors.Is(err, errRacingUserIdxKV) {
		t.Fatalf("CreateLink(A) err = %v, want the injected failure", err)
	}
	owner, err := base.Get(tenantctx.WithTenant(context.Background(), "acme"), linkExternalIdxKey("p1", "ext-race"))
	if err != nil || string(owner) != linkB.ID {
		t.Fatalf("external index = %q, %v; want B's id %q", owner, err, linkB.ID)
	}
	got, err := store.GetLinkByExternal(ctx, "p1", "ext-race")
	if err != nil || got.ID != linkB.ID {
		t.Fatalf("GetLinkByExternal = %v, %v; want link B", got, err)
	}
	if _, err := store.GetLink(ctx, linkA.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("A's record survived its rollback: %v", err)
	}
}

func TestCreateLinkRollback_SingleFailureLeavesNothing(t *testing.T) {
	base := newRoutingTestKV()
	base.barrierTenant("acme")
	store := NewBackendFederationStorage(&racingUserIdxKV{KVStore: base})
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 30001, "la", "p1", "ext-one")
	if err := store.CreateLink(ctx, link); !errors.Is(err, errRacingUserIdxKV) {
		t.Fatalf("CreateLink err = %v, want the injected failure", err)
	}
	// On a store without a conditional delete the released index stays as a
	// tombstone: it names no link, and a later link of the pair claims it.
	if v, err := base.Get(ctx, linkExternalIdxKey("p1", "ext-one")); err == nil && !isReleasedLinkIndex(v) {
		t.Fatalf("external index still names a link after the rollback: %q", v)
	}
	if _, err := store.GetLinkByExternal(ctx, "p1", "ext-one"); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("GetLinkByExternal err = %v, want ErrLinkNotFound", err)
	}
	if _, err := store.GetLink(ctx, link.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("record survived the rollback: %v", err)
	}
	if err := store.CreateLink(ctx, testLink("acme", 30002, "lb", "p1", "ext-one")); err != nil {
		t.Fatalf("CreateLink of the released pair: %v", err)
	}
	got, err := store.GetLinkByExternal(ctx, "p1", "ext-one")
	if err != nil || got.ID != ensureTenantEncoded("acme", "lb") {
		t.Fatalf("GetLinkByExternal = %v, %v; want the new link", got, err)
	}
}

// overwritingExtIdxKV has a concurrent create reserve the external index
// first: the first guarded create of an external-index key finds the rival's
// id already stored there, so the creator loses the race.
type overwritingExtIdxKV struct {
	interfaces.KVStore
	otherID string
	done    bool
}

func (k *overwritingExtIdxKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if !k.done && strings.HasPrefix(key, keyPrefixLinkExternalIdx) {
		k.done = true
		if err := k.KVStore.Put(ctx, key, []byte(k.otherID)); err != nil {
			return false, err
		}
	}
	return k.KVStore.(linkIndexReserver).PutIfAbsent(ctx, key, value)
}

func (k *overwritingExtIdxKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.KVStore.(linkIndexReserver).CompareAndSwap(ctx, key, expected, next)
}

func TestCreateLinkRollback_LostIndexRaceReportsTaken(t *testing.T) {
	base := newRoutingTestKV()
	base.barrierTenant("acme")
	otherID := ensureTenantEncoded("acme", "lb")
	store := NewBackendFederationStorage(&overwritingExtIdxKV{KVStore: base, otherID: otherID})
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 30001, "la", "p1", "ext-lost")
	err := store.CreateLink(ctx, link)
	var exists *LinkExternalExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("CreateLink err = %v, want LinkExternalExistsError", err)
	}
	if _, err := store.GetLink(ctx, link.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("losing create kept its record: %v", err)
	}
	owner, err := base.Get(ctx, linkExternalIdxKey("p1", "ext-lost"))
	if err != nil || string(owner) != otherID {
		t.Fatalf("external index = %q, %v; want the winner's id", owner, err)
	}
}

// takenCheckBarrierKV holds the first n reads of an external-index key until
// all n have arrived, so every concurrent create passes its taken check
// before any of them writes the index. Each store call runs under one lock,
// as one step of a real store does (the shared fake is not safe for
// concurrent use).
type takenCheckBarrierKV struct {
	*routingTestKV
	opMu    sync.Mutex
	mu      sync.Mutex
	arrived int
	n       int
	release chan struct{}
}

func (k *takenCheckBarrierKV) Get(ctx context.Context, key string) ([]byte, error) {
	if strings.HasPrefix(key, keyPrefixLinkExternalIdx) {
		k.mu.Lock()
		hold := k.arrived < k.n
		if hold {
			k.arrived++
			if k.arrived == k.n {
				close(k.release)
			}
		}
		k.mu.Unlock()
		if hold {
			<-k.release
		}
	}
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.Get(ctx, key)
}

func (k *takenCheckBarrierKV) Put(ctx context.Context, key string, value []byte) error {
	runtime.Gosched()
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.Put(ctx, key, value)
}

func (k *takenCheckBarrierKV) Delete(ctx context.Context, key string) error {
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.Delete(ctx, key)
}

func (k *takenCheckBarrierKV) Exists(ctx context.Context, key string) (bool, error) {
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.Exists(ctx, key)
}

func (k *takenCheckBarrierKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	runtime.Gosched()
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.PutIfAbsent(ctx, key, value)
}

func (k *takenCheckBarrierKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.opMu.Lock()
	defer k.opMu.Unlock()
	return k.routingTestKV.CompareAndSwap(ctx, key, expected, next)
}

// TestCreateLink_ConcurrentSameSubjectOneWins pins that of concurrent creates
// of one provider subject for different users exactly one succeeds: the
// others are refused as taken, the external index names the winner, and no
// loser's record is left.
func TestCreateLink_ConcurrentSameSubjectOneWins(t *testing.T) {
	const n = 16
	base := newRoutingTestKV()
	base.barrierTenant("acme")
	kv := &takenCheckBarrierKV{routingTestKV: base, n: n, release: make(chan struct{})}
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	links := make([]*FederatedIdentity, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		links[i] = testLink("acme", uint64(31001+i), "lc"+strconv.Itoa(i), "p1", "ext-contended")
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = store.CreateLink(ctx, links[i])
		}(i)
	}
	wg.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			if winner >= 0 {
				t.Fatalf("creates %d and %d both succeeded", winner, i)
			}
			winner = i
			continue
		}
		var exists *LinkExternalExistsError
		if !errors.As(err, &exists) {
			t.Fatalf("create %d err = %v, want LinkExternalExistsError", i, err)
		}
	}
	if winner < 0 {
		t.Fatal("no create succeeded")
	}
	owner, err := base.Get(ctx, linkExternalIdxKey("p1", "ext-contended"))
	if err != nil || string(owner) != links[winner].ID {
		t.Fatalf("external index = %q, %v; want the winner's id %q", owner, err, links[winner].ID)
	}
	for i, link := range links {
		if i == winner {
			continue
		}
		if _, err := store.GetLink(ctx, link.ID); !errors.Is(err, ErrLinkNotFound) {
			t.Fatalf("loser %d kept its record: %v", i, err)
		}
	}
}

// unguardedKV hides the store's guarded-create verbs.
type unguardedKV struct {
	interfaces.KVStore
}

// TestCreateLink_RefusedWithoutGuardedCreate pins that a store that cannot
// decide a conditional create is refused with a typed error, and nothing is
// written.
func TestCreateLink_RefusedWithoutGuardedCreate(t *testing.T) {
	base := newRoutingTestKV()
	base.barrierTenant("acme")
	store := NewBackendFederationStorage(&unguardedKV{KVStore: base})
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 30001, "la", "p1", "ext-unguarded")
	err := store.CreateLink(ctx, link)
	var qerr *dberrors.QBError
	if !errors.As(err, &qerr) || qerr.Code != dberrors.ErrInternal {
		t.Fatalf("CreateLink err = %v, want an internal QBError refusing the store", err)
	}
	var written []string
	if err := base.Scan(ctx, KeyPrefixIAM, func(k string, _ []byte) error {
		written = append(written, k)
		return nil
	}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(written) != 0 {
		t.Fatalf("refused create wrote %v", written)
	}
}
