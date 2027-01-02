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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const guardTenant = "acme"

// conditionalStore is a store under test: its app storage and the claim store
// it would use for guardTenant.
type conditionalStore struct {
	name string
	apps interface {
		AppStorage
		ConditionalAppStorage
	}
	claims fleetClaimStore
}

func conditionalStores() []conditionalStore {
	memory := NewMemoryStorage()
	backend := NewBackendStorage(newRoutingTestKV())
	return []conditionalStore{
		{name: "memory", apps: memory, claims: &memory.fleetClaims},
		{name: "backend", apps: backend, claims: backendFleetClaimStore{s: backend, tenantID: guardTenant}},
	}
}

func guardCtx() context.Context {
	return tenantctx.WithTenant(context.Background(), guardTenant)
}

func guardApp(secret string) *Application {
	return &Application{
		ClientID:     FleetNodeClientID(guardTenant, "node-1"),
		TenantID:     guardTenant,
		Name:         "node-1",
		ClientSecret: secret,
	}
}

func holdsSecret(secret string) func(*Application) bool {
	return func(app *Application) bool { return app.ClientSecret == secret }
}

func storedSecret(t *testing.T, apps AppStorage, clientID string) (string, bool) {
	t.Helper()
	app, err := apps.GetAppByTenant(guardCtx(), guardTenant, clientID)
	if dberrors.IsNotFound(err) {
		return "", false
	}
	if err != nil {
		t.Fatalf("GetAppByTenant: %v", err)
	}
	return app.ClientSecret, true
}

// ReplaceAppIf and DeleteAppIf change the record only while owned accepts it,
// and report false for one that is absent or of another tenant.
func TestConditionalAppStorage_ChangesOnlyAnOwnedRecord(t *testing.T) {
	for _, st := range conditionalStores() {
		t.Run(st.name, func(t *testing.T) {
			ctx := guardCtx()
			app := guardApp("written")
			clientID := app.ClientID

			if ok, err := st.apps.ReplaceAppIf(ctx, guardTenant, clientID, holdsSecret("written"), guardApp("restored")); err != nil || ok {
				t.Fatalf("ReplaceAppIf(absent) = (%v, %v), want false", ok, err)
			}
			if ok, err := st.apps.DeleteAppIf(ctx, guardTenant, clientID, holdsSecret("written")); err != nil || ok {
				t.Fatalf("DeleteAppIf(absent) = (%v, %v), want false", ok, err)
			}
			if err := st.apps.CreateApp(ctx, app); err != nil {
				t.Fatalf("CreateApp: %v", err)
			}

			if ok, err := st.apps.ReplaceAppIf(ctx, guardTenant, clientID, holdsSecret("other"), guardApp("restored")); err != nil || ok {
				t.Fatalf("ReplaceAppIf(not owned) = (%v, %v), want false", ok, err)
			}
			if ok, err := st.apps.DeleteAppIf(ctx, guardTenant, clientID, holdsSecret("other")); err != nil || ok {
				t.Fatalf("DeleteAppIf(not owned) = (%v, %v), want false", ok, err)
			}
			otherCtx := tenantctx.WithTenant(context.Background(), "globex")
			everything := func(*Application) bool { return true }
			if ok, err := st.apps.ReplaceAppIf(otherCtx, "globex", clientID, everything, guardApp("restored")); err != nil || ok {
				t.Fatalf("ReplaceAppIf(another tenant) = (%v, %v), want false", ok, err)
			}
			if ok, err := st.apps.DeleteAppIf(otherCtx, "globex", clientID, everything); err != nil || ok {
				t.Fatalf("DeleteAppIf(another tenant) = (%v, %v), want false", ok, err)
			}
			if secret, _ := storedSecret(t, st.apps, clientID); secret != "written" {
				t.Fatalf("a refused change wrote %q", secret)
			}

			if ok, err := st.apps.ReplaceAppIf(ctx, guardTenant, clientID, holdsSecret("written"), guardApp("restored")); err != nil || !ok {
				t.Fatalf("ReplaceAppIf(owned) = (%v, %v), want true", ok, err)
			}
			if secret, _ := storedSecret(t, st.apps, clientID); secret != "restored" {
				t.Fatalf("after the replace the store holds %q, want restored", secret)
			}
			if ok, err := st.apps.DeleteAppIf(ctx, guardTenant, clientID, holdsSecret("restored")); err != nil || !ok {
				t.Fatalf("DeleteAppIf(owned) = (%v, %v), want true", ok, err)
			}
			if _, found := storedSecret(t, st.apps, clientID); found {
				t.Fatal("the owned record survived its delete")
			}
		})
	}
}

// A write that lands between the comparison and the swap is kept: the store
// decides on the bytes the comparison saw.
func TestBackendStorage_ConditionalChangeKeepsACompetingWrite(t *testing.T) {
	for _, op := range []string{"replace", "delete"} {
		t.Run(op, func(t *testing.T) {
			ctx := guardCtx()
			storage := NewBackendStorage(newRoutingTestKV())
			app := guardApp("written")
			if err := storage.CreateApp(ctx, app); err != nil {
				t.Fatalf("CreateApp: %v", err)
			}
			competed := false
			owned := func(current *Application) bool {
				if !competed {
					competed = true
					if err := storage.UpdateApp(ctx, guardApp("competitor")); err != nil {
						t.Fatalf("competing UpdateApp: %v", err)
					}
				}
				return current.ClientSecret == "written"
			}
			var ok bool
			var err error
			if op == "replace" {
				ok, err = storage.ReplaceAppIf(ctx, guardTenant, app.ClientID, owned, guardApp("restored"))
			} else {
				ok, err = storage.DeleteAppIf(ctx, guardTenant, app.ClientID, owned)
			}
			if err != nil || ok {
				t.Fatalf("%s over a competing write = (%v, %v), want false", op, ok, err)
			}
			if secret, _ := storedSecret(t, storage, app.ClientID); secret != "competitor" {
				t.Fatalf("the store holds %q, want the competing write kept", secret)
			}
			legacy, err := storage.readLegacyApp(ctx, "test", app.ClientID)
			if err != nil || legacy.state != legacyAppOwnerEntry || !legacy.of(guardTenant, app.ClientID) {
				t.Fatalf("the legacy key = %+v, %v, want the owner entry", legacy, err)
			}
		})
	}
}

// MemoryStorage checks and writes in one hold of its lock: a competing writer
// running beside the replace is never lost.
func TestMemoryStorage_ConditionalChangeKeepsACompetingWrite(t *testing.T) {
	ctx := guardCtx()
	for i := 0; i < 200; i++ {
		storage := NewMemoryStorage()
		app := guardApp("written")
		if err := storage.CreateApp(ctx, app); err != nil {
			t.Fatalf("CreateApp: %v", err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = storage.UpdateApp(ctx, guardApp("competitor"))
		}()
		go func() {
			defer wg.Done()
			_, _ = storage.ReplaceAppIf(ctx, guardTenant, app.ClientID, holdsSecret("written"), guardApp("restored"))
		}()
		wg.Wait()
		if secret, _ := storedSecret(t, storage, app.ClientID); secret != "competitor" {
			t.Fatalf("round %d: the store holds %q, want the competing write kept", i, secret)
		}
	}
}

// A conditional change leaves the owner entry as it is, so the client ID alone
// leads to the replaced record; a legacy copy holding other bytes is left as it
// is.
func TestBackendStorage_ConditionalChangeFollowsTheLegacyCopy(t *testing.T) {
	ctx := guardCtx()
	storage := NewBackendStorage(newRoutingTestKV())
	app := guardApp("written")
	if err := storage.CreateApp(ctx, app); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if ok, err := storage.ReplaceAppIf(ctx, guardTenant, app.ClientID, holdsSecret("written"), guardApp("restored")); err != nil || !ok {
		t.Fatalf("ReplaceAppIf = (%v, %v), want true", ok, err)
	}
	if legacy, err := storage.readLegacyApp(ctx, "test", app.ClientID); err != nil || legacy.state != legacyAppOwnerEntry {
		t.Fatalf("the legacy key = %+v, %v, want the owner entry", legacy, err)
	}
	if found, err := storage.locateLegacyApp(ctx, "test", app.ClientID); err != nil || found.app == nil || found.app.ClientSecret != "restored" {
		t.Fatalf("the legacy key leads to %+v, %v, want the replaced record", found.app, err)
	}

	other := []byte(`{"client_id":"someone else's"}`)
	if err := storage.put(ctx, legacyAppKey(app.ClientID), other); err != nil {
		t.Fatalf("put legacy: %v", err)
	}
	if ok, err := storage.DeleteAppIf(ctx, guardTenant, app.ClientID, holdsSecret("restored")); err != nil || !ok {
		t.Fatalf("DeleteAppIf = (%v, %v), want true", ok, err)
	}
	if got, err := storage.get(ctx, legacyAppKey(app.ClientID)); err != nil || string(got) != string(other) {
		t.Fatalf("a legacy copy with other bytes = (%q, %v), want it kept", got, err)
	}
	if _, err := storage.get(ctx, appTenantKey(guardTenant, app.ClientID)); !dberrors.IsNotFound(err) {
		t.Fatalf("the tenant index entry of the deleted application: %v, want it removed", err)
	}
}

// failingPrimaryDeleteKV fails the first two guarded deletes of one key: the
// removal and its confirmation.
type failingPrimaryDeleteKV struct {
	*routingTestKV
	key   string
	calls atomic.Int32
}

func (k *failingPrimaryDeleteKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if key == k.key && k.calls.Add(1) <= 2 {
		return false, errors.New("the store did not answer the delete")
	}
	return k.routingTestKV.CompareAndDelete(ctx, key, expected)
}

// A delete that fails on the deletion marker, its last step, leaves no
// application, and its repeat leaves neither key.
func TestBackendStorage_RepeatedDeleteAfterAPrimaryFailureLeavesNoCopy(t *testing.T) {
	ctx := guardCtx()
	app := guardApp("written")
	kv := &failingPrimaryDeleteKV{routingTestKV: newRoutingTestKV(), key: appKey(guardTenant, app.ClientID)}
	storage := NewBackendStorage(kv)
	if err := storage.CreateApp(ctx, app); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if _, err := storage.DeleteAppIf(ctx, guardTenant, app.ClientID, holdsSecret("written")); err == nil {
		t.Fatal("DeleteAppIf over a failing primary delete returned no error")
	}
	if secret, found := storedSecret(t, storage, app.ClientID); found {
		t.Fatalf("after the failed delete the primary holds %q, want no application", secret)
	}
	if record, err := storage.readAppRecord(ctx, guardTenant, app.ClientID); err != nil || record.state != appRecordDeleted {
		t.Fatalf("after the failed delete the primary = %+v, %v, want the deletion marker", record, err)
	}
	if ok, err := storage.DeleteAppIf(ctx, guardTenant, app.ClientID, holdsSecret("written")); err != nil || !ok {
		t.Fatalf("the repeated DeleteAppIf = (%v, %v), want true", ok, err)
	}
	for _, key := range []string{appKey(guardTenant, app.ClientID), legacyAppKey(app.ClientID)} {
		if _, err := storage.get(ctx, key); !dberrors.IsNotFound(err) {
			t.Fatalf("key %q after the repeated delete: %v, want not found", key, err)
		}
	}
	if _, err := storage.GetApp(ctx, app.ClientID); !dberrors.IsNotFound(err) {
		t.Fatalf("GetApp after the delete: %v, want not found", err)
	}
}

// verbsOnlyKV is a store with only the plain verbs: no guarded create, replace or
// delete.
type verbsOnlyKV struct {
	interfaces.KVStore
}

// A store without the guarded verbs refuses conditional changes and claims
// before it writes anything.
func TestBackendStorage_RefusesGuardedWritesWithoutTheVerbs(t *testing.T) {
	ctx := guardCtx()
	inner := newRoutingTestKV()
	storage := NewBackendStorage(verbsOnlyKV{KVStore: inner})
	app := guardApp("written")
	if err := NewBackendStorage(inner).CreateApp(ctx, app); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	before := inner.shared.keyCount()
	everything := func(*Application) bool { return true }

	var unsupported *guardedDeleteUnsupportedError
	if _, err := storage.ReplaceAppIf(ctx, guardTenant, app.ClientID, everything, guardApp("restored")); !errors.As(err, &unsupported) {
		t.Fatalf("ReplaceAppIf = %v, want the guarded-write refusal", err)
	}
	if _, err := storage.DeleteAppIf(ctx, guardTenant, app.ClientID, everything); !errors.As(err, &unsupported) {
		t.Fatalf("DeleteAppIf = %v, want the guarded-write refusal", err)
	}
	if _, err := storage.ClaimFleetEnrolment(ctx, guardTenant, "node-1", time.Minute); !errors.As(err, &unsupported) {
		t.Fatalf("ClaimFleetEnrolment = %v, want the guarded-write refusal", err)
	}
	if secret, _ := storedSecret(t, storage, app.ClientID); secret != "written" {
		t.Fatalf("a refused change wrote %q", secret)
	}
	if after := inner.shared.keyCount(); after != before {
		t.Fatalf("the refusals wrote %d keys", after-before)
	}
}

// fakeClock is a clock a test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// One enrolment holds a node's claim at a time. An expired claim is taken
// over only once the skew allowance has passed too; its old holder can then
// neither renew it nor release its successor's.
func TestFleetEnrolmentClaim_Lifecycle(t *testing.T) {
	const ttl = time.Minute
	for _, st := range conditionalStores() {
		t.Run(st.name, func(t *testing.T) {
			ctx := guardCtx()
			key := fleetEnrolmentClaimKey(guardTenant, "node-1")
			t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
			clock := &fakeClock{now: t0}

			first, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, ttl, clock.Now)
			if err != nil {
				t.Fatalf("first claim: %v", err)
			}
			if _, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, ttl, clock.Now); !errors.Is(err, ErrFleetEnrolmentClaimed) {
				t.Fatalf("second claim while held = %v, want ErrFleetEnrolmentClaimed", err)
			}

			// The holder renews: the expiry moves with it.
			clock.set(t0.Add(30 * time.Second))
			if err := first.Renew(ctx, ttl); err != nil {
				t.Fatalf("Renew by the holder: %v", err)
			}
			renewedExpiry := t0.Add(30*time.Second + ttl)

			// Expired, but not by more than the allowance: still held.
			clock.set(renewedExpiry.Add(fleetEnrolmentClaimSkew))
			if _, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, ttl, clock.Now); !errors.Is(err, ErrFleetEnrolmentClaimed) {
				t.Fatalf("claim within the skew allowance = %v, want ErrFleetEnrolmentClaimed", err)
			}

			clock.set(renewedExpiry.Add(fleetEnrolmentClaimSkew + time.Nanosecond))
			successor, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, ttl, clock.Now)
			if err != nil {
				t.Fatalf("takeover after expiry and allowance: %v", err)
			}
			if err := first.Renew(ctx, ttl); !errors.Is(err, ErrFleetEnrolmentClaimLost) {
				t.Fatalf("Renew after a takeover = %v, want ErrFleetEnrolmentClaimLost", err)
			}
			if err := first.Release(ctx); err != nil {
				t.Fatalf("Release after a takeover: %v", err)
			}
			if _, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, ttl, clock.Now); !errors.Is(err, ErrFleetEnrolmentClaimed) {
				t.Fatalf("claim after the old holder's release = %v, want the successor's claim kept", err)
			}
			if err := successor.Release(ctx); err != nil {
				t.Fatalf("Release by the successor: %v", err)
			}
			if _, err := st.claims.get(ctx, key); !dberrors.IsNotFound(err) {
				t.Fatalf("the claim key after its release: %v, want not found", err)
			}
			if err := successor.Release(ctx); err != nil {
				t.Fatalf("a second Release: %v, want no error", err)
			}
		})
	}
}

// An undecodable claim record is never taken over.
func TestFleetEnrolmentClaim_UndecodableRecordIsNotTakenOver(t *testing.T) {
	for _, st := range conditionalStores() {
		t.Run(st.name, func(t *testing.T) {
			ctx := guardCtx()
			key := fleetEnrolmentClaimKey(guardTenant, "node-1")
			if ok, err := st.claims.create(ctx, key, []byte("not json")); err != nil || !ok {
				t.Fatalf("create = (%v, %v)", ok, err)
			}
			far := func() time.Time { return time.Now().Add(24 * time.Hour) }
			_, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, time.Minute, far)
			if err == nil || errors.Is(err, ErrFleetEnrolmentClaimed) {
				t.Fatalf("claim over an undecodable record = %v, want an error", err)
			}
			if got, _ := st.claims.get(ctx, key); string(got) != "not json" {
				t.Fatalf("the undecodable record was replaced by %q", got)
			}
		})
	}
}

// Of many concurrent claimers exactly one wins.
func TestFleetEnrolmentClaim_ConcurrentClaimersHaveOneWinner(t *testing.T) {
	for _, st := range conditionalStores() {
		t.Run(st.name, func(t *testing.T) {
			ctx := guardCtx()
			key := fleetEnrolmentClaimKey(guardTenant, "node-1")
			var winners atomic.Int32
			var wg sync.WaitGroup
			for i := 0; i < 32; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := acquireFleetEnrolmentClaim(ctx, st.claims, key, time.Minute, time.Now)
					switch {
					case err == nil:
						winners.Add(1)
					case !errors.Is(err, ErrFleetEnrolmentClaimed):
						t.Errorf("claim: %v", err)
					}
				}()
			}
			wg.Wait()
			if n := winners.Load(); n != 1 {
				t.Fatalf("%d claimers won, want exactly one", n)
			}
		})
	}
}

// The storages' own ClaimFleetEnrolment refuse a second claim of one node and
// grant claims of different nodes.
func TestClaimFleetEnrolment_PerNode(t *testing.T) {
	for _, claimer := range []FleetEnrolmentClaimer{NewMemoryStorage(), NewBackendStorage(newRoutingTestKV())} {
		ctx := context.Background()
		claim, err := claimer.ClaimFleetEnrolment(ctx, guardTenant, "node-1", time.Minute)
		if err != nil {
			t.Fatalf("%T: claim: %v", claimer, err)
		}
		if _, err := claimer.ClaimFleetEnrolment(ctx, guardTenant, "node-1", time.Minute); !errors.Is(err, ErrFleetEnrolmentClaimed) {
			t.Fatalf("%T: second claim = %v, want ErrFleetEnrolmentClaimed", claimer, err)
		}
		if _, err := claimer.ClaimFleetEnrolment(ctx, guardTenant, "node-2", time.Minute); err != nil {
			t.Fatalf("%T: claim of another node: %v", claimer, err)
		}
		if err := claim.Release(ctx); err != nil {
			t.Fatalf("%T: release: %v", claimer, err)
		}
		if _, err := claimer.ClaimFleetEnrolment(ctx, guardTenant, "node-1", time.Minute); err != nil {
			t.Fatalf("%T: claim after release: %v", claimer, err)
		}
	}
}
