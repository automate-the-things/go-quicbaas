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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func testProvider(tenantID, id, name string) *ExternalProvider {
	return &ExternalProvider{
		ID:       id,
		TenantID: tenantID,
		Name:     name,
		Type:     ProviderTypeOAuth2,
	}
}

func testLink(tenantID string, userID uint64, id, providerID, externalID string) *FederatedIdentity {
	return &FederatedIdentity{
		ID:         id,
		UserID:     userID,
		TenantID:   tenantID,
		ProviderID: providerID,
		ExternalID: externalID,
		LastLogin:  time.Now(),
	}
}

func testState(tenantID, nonce, providerID string) *LoginState {
	return &LoginState{
		Nonce:       nonce,
		ProviderID:  providerID,
		TenantID:    tenantID,
		RedirectURI: "https://example.com/cb",
		ExpiresAt:   time.Now().Add(10 * time.Minute),
	}
}

// (a) Provider lands in the barrier tenant's store, not the shared store.
func TestBackendProviderStorage_BarrierIsolation(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	tenantStore := kv.barrierTenant("acme")
	store := NewBackendProviderStorage(kv)
	ctx := context.Background()

	if err := store.CreateProvider(ctx, testProvider("acme", "p1", "Okta")); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if kv.shared.keyCount() != 0 {
		t.Fatal("provider leaked into shared store")
	}
	if tenantStore.keyCount() == 0 {
		t.Fatal("provider not in barrier store")
	}

	got, err := store.GetProvider(ctx, "acme", "p1")
	if err != nil || got.Name != "Okta" {
		t.Fatalf("GetProvider = %v, %v", got, err)
	}
	byName, err := store.GetProviderByName(ctx, "acme", "Okta")
	if err != nil || byName.ID != "p1" {
		t.Fatalf("GetProviderByName = %v, %v", byName, err)
	}
}

// (c) Provider sealed fail-closed.
func TestBackendProviderStorage_SealedFailsClosed(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	kv.sealTenant("acme")
	store := NewBackendProviderStorage(kv)
	ctx := context.Background()

	if err := store.CreateProvider(ctx, testProvider("acme", "p1", "Okta")); !errors.Is(err, errTenantSealedTest) {
		t.Fatalf("CreateProvider(sealed) err = %v, want sealed", err)
	}
	if kv.shared.keyCount() != 0 {
		t.Fatalf("sealed op wrote to shared store: %d", kv.shared.keyCount())
	}
}

var (
	errProviderReserveTest = errors.New("test kv: reservation outcome unknown")
	errProviderRemoveTest  = errors.New("test kv: conditional delete failed")
	errProviderReadTest    = errors.New("test kv: read failed")
)

// providerCreateKV is a routingTestKV that refuses a cancelled context, as
// the production store does, and lets a test decide single calls. Each hook
// runs with no lock held; a hook that returns an error replaces the call.
type providerCreateKV struct {
	*routingTestKV
	beforeGet    func(key string) error
	beforePut    func(key string, value []byte) error
	beforeDelete func(key string) error
}

func (k *providerCreateKV) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if k.beforeGet != nil {
		if err := k.beforeGet(key); err != nil {
			return nil, err
		}
	}
	return k.routingTestKV.Get(ctx, key)
}

func (k *providerCreateKV) Put(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if k.beforePut != nil {
		if err := k.beforePut(key, value); err != nil {
			return err
		}
	}
	return k.routingTestKV.Put(ctx, key, value)
}

func (k *providerCreateKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if k.beforePut != nil {
		if err := k.beforePut(key, value); err != nil {
			return false, err
		}
	}
	return k.routingTestKV.PutIfAbsent(ctx, key, value)
}

func (k *providerCreateKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if k.beforeDelete != nil {
		if err := k.beforeDelete(key); err != nil {
			return false, err
		}
	}
	return k.routingTestKV.CompareAndDelete(ctx, key, expected)
}

// providerCreateFixture is a provider store over a providerCreateKV. plain is
// a second store over the same data without the hooks: another server.
type providerCreateFixture struct {
	kv     *providerCreateKV
	tenant *memStore
	store  *BackendProviderStorage
	plain  *BackendProviderStorage
}

func newProviderCreateFixture() *providerCreateFixture {
	inner := newRoutingTestKV()
	tenant := inner.barrierTenant("acme")
	kv := &providerCreateKV{routingTestKV: inner}
	return &providerCreateFixture{
		kv:     kv,
		tenant: tenant,
		store:  NewBackendProviderStorage(kv),
		plain:  NewBackendProviderStorage(inner),
	}
}

// failReservation fails the first write of the index of name after running
// before, which may be nil.
func (f *providerCreateFixture) failReservation(name string, before func(value []byte)) {
	failed := false
	f.kv.beforePut = func(key string, value []byte) error {
		if failed || key != providerNameIdxKey(name) {
			return nil
		}
		failed = true
		if before != nil {
			before(value)
		}
		return errProviderReserveTest
	}
}

// requireNamed asserts that the provider id is stored and found by name.
func (f *providerCreateFixture) requireNamed(t *testing.T, id, name string) {
	t.Helper()
	got, err := f.plain.GetProvider(context.Background(), "acme", id)
	require.NoError(t, err)
	require.Equal(t, name, got.Name)
	got, err = f.plain.GetProviderByName(context.Background(), "acme", name)
	require.NoError(t, err)
	require.Equal(t, id, got.ID)
}

// requireNoProvider asserts that no record of id is stored or listed.
func (f *providerCreateFixture) requireNoProvider(t *testing.T, id string) {
	t.Helper()
	_, err := f.plain.GetProvider(context.Background(), "acme", id)
	require.ErrorIs(t, err, ErrProviderNotFound)
	all, err := f.plain.ListProviders(context.Background(), "acme", ListOptions{})
	require.NoError(t, err)
	for _, p := range all {
		require.NotEqual(t, id, p.ID)
	}
}

// TestCreateProvider_ReservationFails_LeavesNothing checks that a
// registration whose name reservation failed leaves no key behind and that
// the same provider can be registered again.
func TestCreateProvider_ReservationFails_LeavesNothing(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	f.failReservation("Okta", nil)

	err := f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta"))
	require.ErrorIs(t, err, errProviderReserveTest)
	f.requireNoProvider(t, "p1")
	require.Zero(t, f.tenant.keyCount(), "nothing is stored")

	require.NoError(t, f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta")))
	f.requireNamed(t, "p1", "Okta")
}

// TestCreateProvider_ReservationFailsAfterStored_IsComplete checks that a
// reservation that was stored although it returned an error registers the
// provider: the record and its name are both there, and both stay.
func TestCreateProvider_ReservationFailsAfterStored_IsComplete(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	f.failReservation("Okta", func(value []byte) {
		require.NoError(t, f.tenant.Put(context.Background(), providerNameIdxKey("Okta"), value))
	})

	require.NoError(t, f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta")))
	f.requireNamed(t, "p1", "Okta")
}

// TestCreateProvider_IndexUnreadable_RemovesRecord checks that a registration
// that cannot read whether its name was stored removes its record, and that
// the index it may leave blocks neither the name nor the ID.
func TestCreateProvider_IndexUnreadable_RemovesRecord(t *testing.T) {
	t.Parallel()
	for _, retryID := range []string{"p1", "p2"} {
		t.Run("retry as "+retryID, func(t *testing.T) {
			t.Parallel()
			f := newProviderCreateFixture()
			f.failReservation("Okta", func(value []byte) {
				require.NoError(t, f.tenant.Put(context.Background(), providerNameIdxKey("Okta"), value))
				f.kv.beforeGet = func(key string) error {
					if key == providerNameIdxKey("Okta") {
						return errProviderReadTest
					}
					return nil
				}
			})

			err := f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta"))
			require.ErrorIs(t, err, errProviderReserveTest)
			require.ErrorIs(t, err, errProviderReadTest)
			f.requireNoProvider(t, "p1")

			f.kv.beforeGet = nil
			require.NoError(t, f.store.CreateProvider(context.Background(), testProvider("acme", retryID, "Okta")))
			f.requireNamed(t, retryID, "Okta")
		})
	}
}

// TestCreateProvider_RemovalFailsToo_JoinsBothErrors checks that a
// registration that could not remove its record reports both failures.
func TestCreateProvider_RemovalFailsToo_JoinsBothErrors(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	f.failReservation("Okta", nil)
	f.kv.beforeDelete = func(string) error { return errProviderRemoveTest }

	err := f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta"))
	require.ErrorIs(t, err, errProviderReserveTest)
	require.ErrorIs(t, err, errProviderRemoveTest)
	require.ErrorContains(t, err, "its record was not removed")
}

// TestCreateProvider_Cancelled_StillRemovesRecord checks that a request
// cancelled during the reservation does not keep the record from being
// removed.
func TestCreateProvider_Cancelled_StillRemovesRecord(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.failReservation("Okta", func([]byte) { cancel() })

	err := f.store.CreateProvider(ctx, testProvider("acme", "p1", "Okta"))
	require.ErrorIs(t, err, errProviderReserveTest)
	f.requireNoProvider(t, "p1")
	require.Zero(t, f.tenant.keyCount(), "nothing is stored")
}

// TestCreateProvider_CancelledAfterLosingName_StillRemovesRecord checks the
// same for a request cancelled while it reads who holds its name.
func TestCreateProvider_CancelledAfterLosingName_StillRemovesRecord(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raced := false
	f.kv.beforePut = func(key string, _ []byte) error {
		if key == providerNameIdxKey("Okta") && !raced {
			raced = true
			require.NoError(t, f.plain.CreateProvider(context.Background(), testProvider("acme", "p2", "Okta")))
			cancel()
		}
		return nil
	}

	err := f.store.CreateProvider(ctx, testProvider("acme", "p1", "Okta"))
	require.ErrorIs(t, err, context.Canceled)
	f.requireNoProvider(t, "p1")
	f.requireNamed(t, "p2", "Okta")
}

// TestCreateProvider_RecordWriteFailsAfterStored_RemovesRecord checks that a
// record write that was stored although it returned an error is undone.
func TestCreateProvider_RecordWriteFailsAfterStored_RemovesRecord(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	failed := false
	f.kv.beforePut = func(key string, value []byte) error {
		if key != providerRecKey("p1") || failed {
			return nil
		}
		failed = true
		require.NoError(t, f.tenant.Put(context.Background(), key, value))
		return errProviderReserveTest
	}

	err := f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta"))
	require.ErrorIs(t, err, errProviderReserveTest)
	require.Zero(t, f.tenant.keyCount(), "nothing is stored")
	require.NoError(t, f.store.CreateProvider(context.Background(), testProvider("acme", "p1", "Okta")))
	f.requireNamed(t, "p1", "Okta")
}

// TestCreateProvider_ReservationFails_ConcurrentCalls checks what a failed
// registration removes when another call wrote between its record and its
// failed reservation.
func TestCreateProvider_ReservationFails_ConcurrentCalls(t *testing.T) {
	t.Parallel()
	bg := context.Background()

	t.Run("name taken by another provider", func(t *testing.T) {
		t.Parallel()
		f := newProviderCreateFixture()
		f.failReservation("Okta", func([]byte) {
			require.NoError(t, f.plain.CreateProvider(bg, testProvider("acme", "p2", "Okta")))
		})
		err := f.store.CreateProvider(bg, testProvider("acme", "p1", "Okta"))
		require.ErrorIs(t, err, errProviderReserveTest)
		f.requireNoProvider(t, "p1")
		f.requireNamed(t, "p2", "Okta")
	})

	t.Run("deletion marker set and cleared", func(t *testing.T) {
		t.Parallel()
		f := newProviderCreateFixture()
		f.failReservation("Okta", func([]byte) {
			require.NoError(t, f.plain.SetProviderDeletePending(bg, "acme", "p1", true))
			require.NoError(t, f.plain.SetProviderDeletePending(bg, "acme", "p1", false))
		})
		err := f.store.CreateProvider(bg, testProvider("acme", "p1", "Okta"))
		require.ErrorIs(t, err, errProviderReserveTest)
		require.Zero(t, f.tenant.keyCount(), "a marker does not keep a provider without its name")
	})

	t.Run("deleted by another call", func(t *testing.T) {
		t.Parallel()
		f := newProviderCreateFixture()
		f.failReservation("Okta", func([]byte) {
			require.NoError(t, f.plain.DeleteProvider(bg, "acme", "p1"))
		})
		err := f.store.CreateProvider(bg, testProvider("acme", "p1", "Okta"))
		require.ErrorIs(t, err, errProviderReserveTest)
		require.Zero(t, f.tenant.keyCount())
	})

	t.Run("registered again under another name", func(t *testing.T) {
		t.Parallel()
		f := newProviderCreateFixture()
		f.failReservation("Okta", func([]byte) {
			require.NoError(t, f.plain.DeleteProvider(bg, "acme", "p1"))
			require.NoError(t, f.plain.CreateProvider(bg, testProvider("acme", "p1", "Auth0")))
		})
		err := f.store.CreateProvider(bg, testProvider("acme", "p1", "Okta"))
		require.ErrorIs(t, err, errProviderReserveTest)
		f.requireNamed(t, "p1", "Auth0")
	})

	t.Run("updated, its index not written yet", func(t *testing.T) {
		t.Parallel()
		f := newProviderCreateFixture()
		var updated []byte
		f.failReservation("Okta", func([]byte) {
			p, err := f.plain.GetProvider(bg, "acme", "p1")
			require.NoError(t, err)
			p.ClientID = "changed-client"
			updated, err = json.Marshal(p)
			require.NoError(t, err)
			require.NoError(t, f.tenant.Put(bg, providerRecKey("p1"), updated))
		})
		err := f.store.CreateProvider(bg, testProvider("acme", "p1", "Okta"))
		require.ErrorIs(t, err, errProviderReserveTest)
		stored, err := f.tenant.Get(bg, providerRecKey("p1"))
		require.NoError(t, err, "the update's record stays")
		require.Equal(t, updated, stored)
	})
}

// TestCreateProvider_SameIDAtOnce_OneWins checks that of two registrations of
// one ID that both passed the ID check, one succeeds, the other is told the
// provider exists, and the stored record and name are the winner's.
func TestCreateProvider_SameIDAtOnce_OneWins(t *testing.T) {
	t.Parallel()
	f := newProviderCreateFixture()
	var mu sync.Mutex
	arrived := 0
	both := make(chan struct{})
	f.kv.beforePut = func(key string, _ []byte) error {
		if key != providerRecKey("p1") {
			return nil
		}
		mu.Lock()
		arrived++
		if arrived == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
			return nil
		case <-time.After(10 * time.Second):
			return errProviderReserveTest
		}
	}

	names := []string{"Okta", "Auth0"}
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f.store.CreateProvider(context.Background(), testProvider("acme", "p1", name))
		}()
	}
	wg.Wait()

	winner, loser := 0, 1
	if errs[winner] != nil {
		winner, loser = loser, winner
	}
	require.NoError(t, errs[winner])
	require.ErrorIs(t, errs[loser], ErrProviderAlreadyExists)
	f.requireNamed(t, "p1", names[winner])
	_, err := f.tenant.Get(context.Background(), providerNameIdxKey(names[loser]))
	require.True(t, dberrors.IsNotFound(err), "the loser reserves no name, got %v", err)
}

// (b) Link by-ID lookup parses tenant from encoded id; external/user indexes
// route by context tenant.
func TestBackendFederationStorage_LinkRouting(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendFederationStorage(kv)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	link := testLink("acme", 30001, "l1", "p1", "ext-123")
	if err := store.CreateLink(ctx, link); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if kv.shared.keyCount() != 0 {
		t.Fatal("link leaked into shared store")
	}
	if tenant, _ := decodeTenantID(link.ID); tenant != "acme" {
		t.Fatalf("link id not tenant-encoded: %q", link.ID)
	}

	// GetLink with empty context resolves via the encoded id.
	got, err := store.GetLink(context.Background(), link.ID)
	if err != nil || got.UserID != 30001 {
		t.Fatalf("GetLink = %v, %v", got, err)
	}

	byExt, err := store.GetLinkByExternal(ctx, "p1", "ext-123")
	if err != nil || byExt.ID != link.ID {
		t.Fatalf("GetLinkByExternal = %v, %v", byExt, err)
	}

	byUser, err := store.GetLinksByUser(ctx, 30001)
	if err != nil || len(byUser) != 1 {
		t.Fatalf("GetLinksByUser = %d, %v; want 1, nil", len(byUser), err)
	}

	if err := store.DeleteUserLinks(ctx, 30001); err != nil {
		t.Fatalf("DeleteUserLinks: %v", err)
	}
	if _, err := store.GetLink(context.Background(), link.ID); !errors.Is(err, ErrLinkNotFound) {
		t.Fatalf("after delete GetLink err = %v, want ErrLinkNotFound", err)
	}
}

// State token by-token lookup parses tenant from encoded token.
func TestBackendStateStorage_TokenRouting(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendStateStorage(kv, nil)
	ctx := context.Background()

	state := testState("acme", "nonce-1", "p1")
	if err := store.SaveState(ctx, state); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if kv.shared.keyCount() != 0 {
		t.Fatal("state leaked into shared store")
	}
	if tenant, _ := decodeTenantID(state.Nonce); tenant != "acme" {
		t.Fatalf("state nonce not tenant-encoded: %q", state.Nonce)
	}

	// TakeState with empty context resolves via the encoded token.
	got, err := store.TakeState(context.Background(), state.Nonce)
	if err != nil || got.ProviderID != "p1" {
		t.Fatalf("TakeState = %v, %v", got, err)
	}

	if _, err := store.TakeState(context.Background(), state.Nonce); !errors.Is(err, ErrStateNotFound) {
		t.Fatalf("second TakeState err = %v, want ErrStateNotFound", err)
	}
}

// State sealed fail-closed.
func TestBackendStateStorage_SealedFailsClosed(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	kv.sealTenant("acme")
	store := NewBackendStateStorage(kv, nil)
	ctx := context.Background()

	if err := store.SaveState(ctx, testState("acme", "nonce-1", "p1")); !errors.Is(err, errTenantSealedTest) {
		t.Fatalf("SaveState(sealed) err = %v, want sealed", err)
	}
	if kv.shared.keyCount() != 0 {
		t.Fatalf("sealed op wrote to shared store: %d", kv.shared.keyCount())
	}
}

// CleanupExpired sweeps states per tenant via the lister.
func TestBackendStateStorage_CleanupExpiredPerTenant(t *testing.T) {
	t.Parallel()
	kv := newRoutingTestKV()
	kv.barrierTenant("acme")
	store := NewBackendStateStorage(kv, staticTenantLister{ids: []string{"acme"}})
	ctx := context.Background()

	expired := testState("acme", "old", "p1")
	expired.ExpiresAt = time.Now().Add(-time.Hour)
	if err := store.SaveState(ctx, expired); err != nil {
		t.Fatalf("SaveState(expired): %v", err)
	}
	if err := store.SaveState(ctx, testState("acme", "new", "p1")); err != nil {
		t.Fatalf("SaveState(fresh): %v", err)
	}

	n, err := store.CleanupExpired(ctx)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if n != 1 {
		t.Fatalf("CleanupExpired removed %d, want 1", n)
	}
}
