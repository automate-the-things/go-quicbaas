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
	"bytes"
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// createTenants stores the tenant records of ids.
func createTenants(t *testing.T, storage TenantStorage, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := storage.CreateTenant(context.Background(), &Tenant{ID: id, Name: id}); err != nil {
			t.Fatalf("CreateTenant %s: %v", id, err)
		}
	}
}

// otherTenant returns the one of t1 and t2 that id is not.
func otherTenant(id string) string {
	if id == "t1" {
		return "t2"
	}
	return "t1"
}

// TestDeleteTenant_LeavesTheOtherTenantsApplication proves the deletion of a
// tenant removes its own application and nothing of another tenant's that has
// the same client ID, whichever tenant the ID spells and the legacy copy names.
func TestDeleteTenant_LeavesTheOtherTenantsApplication(t *testing.T) {
	for name, newStore := range tenantStores() {
		for _, deleted := range []string{"t1", "t2"} {
			for _, first := range []string{"t1", "t2"} {
				t.Run(name+"/delete "+deleted+"/created first "+first, func(t *testing.T) {
					ctx := context.Background()
					kv := newStore()
					storage := NewBackendStorage(kv)
					kept := otherTenant(deleted)
					createTenants(t, storage, "t1", "t2")
					secrets := map[string]string{}
					for _, tenantID := range []string{first, otherTenant(first)} {
						plaintext, digest := newSecret(t)
						secrets[tenantID] = plaintext
						if err := storage.CreateApp(ctx, &Application{ClientID: sharedClientID, TenantID: tenantID, ClientSecret: digest}); err != nil {
							t.Fatalf("CreateApp %s: %v", tenantID, err)
						}
					}
					legacyBefore := legacyOwner(t, kv, kept, sharedClientID)

					if err := storage.DeleteTenant(ctx, deleted); err != nil {
						t.Fatalf("DeleteTenant: %v", err)
					}

					if !hasKey(t, kv, kept, appKey(kept, sharedClientID)) {
						t.Errorf("the record of %s is gone", kept)
					}
					if !hasKey(t, kv, kept, appTenantKey(kept, sharedClientID)) {
						t.Errorf("the index entry of %s is gone", kept)
					}
					want := legacyBefore
					if want == deleted {
						want = ""
					}
					if got := legacyOwner(t, kv, kept, sharedClientID); got != want {
						t.Errorf("the legacy copy belongs to %q, want %q", got, want)
					}
					if valid, err := checkInTenant(t, NewAppManager(storage, nil), kept, sharedClientID, secrets[kept]); err != nil || !valid {
						t.Errorf("the application of %s authenticates: %v, %v, want true, nil", kept, valid, err)
					}
					for _, key := range []string{appKey(deleted, sharedClientID), appTenantKey(deleted, sharedClientID)} {
						if hasKey(t, kv, deleted, key) {
							t.Errorf("%s is still there", key)
						}
					}
				})
			}
		}
	}
}

// TestMemoryStorage_DeleteTenantLeavesTheOtherTenantsApplication proves the
// in-memory store decides by the tenant of the record, not by the client ID.
func TestMemoryStorage_DeleteTenantLeavesTheOtherTenantsApplication(t *testing.T) {
	ctx := context.Background()
	storage := NewMemoryStorage()
	createTenants(t, storage, "t1", "t2")
	if err := storage.CreateApp(ctx, &Application{ClientID: sharedClientID, TenantID: "t1"}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if err := storage.DeleteTenant(ctx, "t2"); err != nil {
		t.Fatalf("DeleteTenant: %v", err)
	}
	if _, err := storage.GetAppByTenant(ctx, "t1", sharedClientID); err != nil {
		t.Errorf("the application of t1 after the deletion of t2: %v", err)
	}
}

// seedTenantWithApp stores the tenant t1 with one application that has every
// key an application can have, and returns the keys of the application.
func seedTenantWithApp(t *testing.T, kv interfaces.KVStore, clientID string) map[string]string {
	t.Helper()
	createTenants(t, NewBackendStorage(kv), "t1")
	putApp(t, kv, "t1", legacyAppKey(clientID), seedScopedApp(t, kv, "t1", clientID))
	putRaw(t, kv, "t1", KeyPrefixAppIndex+clientID, []byte(clientID))
	return map[string]string{
		"record":           appKey("t1", clientID),
		"legacy copy":      legacyAppKey(clientID),
		"old global index": KeyPrefixAppIndex + clientID,
		"index entry":      appTenantKey("t1", clientID),
	}
}

// TestDeleteTenant_IncompleteDeleteIsAnError proves a store fault on any key
// of an application fails the deletion of its tenant, keeps the tenant and the
// index entry, and a repeat finishes.
func TestDeleteTenant_IncompleteDeleteIsAnError(t *testing.T) {
	const clientID = "app_t1_half"
	for name := range seedTenantWithApp(t, newMockKVStore(), clientID) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			kv := newMockKVStore()
			key := seedTenantWithApp(t, kv, clientID)[name]

			broken := NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: key})
			if err := broken.DeleteTenant(ctx, "t1"); !errors.Is(err, errDeleteFault) {
				t.Fatalf("DeleteTenant = %v, want the store's fault", err)
			}
			for _, left := range []string{tenantKey("t1"), appTenantKey("t1", clientID)} {
				if !hasKey(t, kv, "t1", left) {
					t.Errorf("%s is gone after a failed deletion", left)
				}
			}
			if err := NewBackendStorage(kv).DeleteTenant(ctx, "t1"); err != nil {
				t.Fatalf("the repeated deletion: %v", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
		})
	}
}

// TestDeleteTenant_LegacyReadFaultIsAnError proves a legacy copy that could
// not be read fails the deletion and keeps the application.
func TestDeleteTenant_LegacyReadFaultIsAnError(t *testing.T) {
	const clientID = "app_t1_half"
	kv := newMockKVStore()
	keys := seedTenantWithApp(t, kv, clientID)
	storage := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
	if err := storage.DeleteTenant(context.Background(), "t1"); err == nil || dberrors.IsNotFound(err) {
		t.Errorf("DeleteTenant = %v, want the store's fault", err)
	}
	for name, key := range keys {
		if !hasKey(t, kv, "t1", key) {
			t.Errorf("the %s is gone", name)
		}
	}
}

// TestDeleteTenant_UnreadableRecords proves a corrupt record of the tenant
// does not block its deletion, and a legacy copy that does not say whose it is
// stays with its index key.
func TestDeleteTenant_UnreadableRecords(t *testing.T) {
	const clientID = "app_t1_corrupt"
	for name, tt := range map[string]struct {
		key         string
		keepsLegacy bool
	}{
		"corrupt record":      {key: appKey("t1", clientID)},
		"corrupt legacy copy": {key: legacyAppKey(clientID), keepsLegacy: true},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			seedTenantWithApp(t, kv, clientID)
			putRaw(t, kv, "t1", tt.key, []byte("{not json"))
			if err := NewBackendStorage(kv).DeleteTenant(context.Background(), "t1"); err != nil {
				t.Fatalf("DeleteTenant: %v", err)
			}
			for _, key := range []string{tenantKey("t1"), appKey("t1", clientID), appTenantKey("t1", clientID)} {
				if hasKey(t, kv, "t1", key) {
					t.Errorf("%s is still there", key)
				}
			}
			for _, key := range []string{legacyAppKey(clientID), KeyPrefixAppIndex + clientID} {
				if got := hasKey(t, kv, "t1", key); got != tt.keepsLegacy {
					t.Errorf("%s is there: %v, want %v", key, got, tt.keepsLegacy)
				}
			}
		})
	}
}

// readHookKV runs hook once, right after the first read of key returned.
type readHookKV struct {
	guardedStoreKV
	key  string
	hook func()
}

func (k *readHookKV) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := k.guardedStoreKV.Get(ctx, key)
	if key == k.key && k.hook != nil {
		hook := k.hook
		k.hook = nil
		hook()
	}
	return data, err
}

// TestDeleteTenant_LegacyCopyChangesOwnerMeanwhile proves the legacy copy goes
// only while it holds the bytes that named the deleted tenant.
func TestDeleteTenant_LegacyCopyChangesOwnerMeanwhile(t *testing.T) {
	kv := newMockKVStore()
	seedTenantWithApp(t, kv, sharedClientID)
	hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(sharedClientID), hook: func() {
		putApp(t, kv, "t2", legacyAppKey(sharedClientID), &Application{ClientID: sharedClientID, TenantID: "t2"})
	}}
	if err := NewBackendStorage(hooked).DeleteTenant(context.Background(), "t1"); err != nil {
		t.Fatalf("DeleteTenant: %v", err)
	}
	if got := legacyOwner(t, kv, "t2", sharedClientID); got != "t2" {
		t.Errorf("the legacy copy belongs to %q, want t2", got)
	}
	if !hasKey(t, kv, "t2", KeyPrefixAppIndex+sharedClientID) {
		t.Error("the old index key of the copy of t2 is gone")
	}
}

// TestDeleteTenant_RefusesAStoreWithoutGuardedWrites proves the deletion is
// refused before anything is written when the store cannot decide a
// conditional delete.
func TestDeleteTenant_RefusesAStoreWithoutGuardedWrites(t *testing.T) {
	kv := newMockKVStore()
	seedTenantWithApp(t, kv, "app_t1_kept")
	before := maps.Clone(kv.(*mockKVStore).data)
	err := NewBackendStorage(&unguardedKVStore{KVStore: kv}).DeleteTenant(context.Background(), "t1")
	if err == nil || !strings.Contains(err.Error(), "guarded writes") {
		t.Errorf("DeleteTenant = %v, want a refusal", err)
	}
	if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
		t.Error("the refused deletion changed the store")
	}
}

// TestTenantManager_RefusesAStoreWithoutGuardedWrites proves the manager asks
// the storage whether it can delete a tenant before it removes the first user,
// the prompts, the key or the database of the tenant.
func TestTenantManager_RefusesAStoreWithoutGuardedWrites(t *testing.T) {
	const tenantID = "tenant-kept"
	ctx := context.Background()
	kv := newMockKVStore()
	createTenants(t, NewBackendStorage(kv), tenantID)
	seedScopedApp(t, kv, tenantID, "app_kept")
	before := maps.Clone(kv.(*mockKVStore).data)

	users := NewMemoryStorage()
	userIDs := seedTenantUsers(t, users, tenantID, 2)
	prompts := &purgingPromptSeeder{}
	keys := newMockDEKProvisioner()
	if err := keys.ProvisionDEK(ctx, tenantID); err != nil {
		t.Fatalf("ProvisionDEK: %v", err)
	}
	databases := &residueProvisioner{}
	mgr := NewDefaultTenantManager(NewBackendStorage(&unguardedKVStore{KVStore: kv}))
	mgr.SetUserStorage(users)
	mgr.SetPromptSeeder(prompts)
	mgr.SetDEKProvisioner(keys)
	mgr.SetProvisioner(databases)

	err := mgr.DeleteTenant(ctx, tenantID)
	if err == nil || !strings.Contains(err.Error(), "guarded writes") {
		t.Errorf("DeleteTenant = %v, want a refusal", err)
	}
	for _, id := range userIDs {
		if _, err := users.GetUser(ctx, tenantID, id); err != nil {
			t.Errorf("user %d after the refusal: %v", id, err)
		}
	}
	if len(prompts.purged) != 0 {
		t.Errorf("the prompts of %v were purged", prompts.purged)
	}
	if !keys.isProvisioned(tenantID) {
		t.Error("the key of the tenant is gone")
	}
	if databases.deprovisioned {
		t.Error("the database of the tenant is gone")
	}
	if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
		t.Error("the refused deletion changed the store")
	}
}

// TestTenantManager_DeleteKeepsTheCodeOfAConflict proves the caller of the
// manager is told of a conflict, and of no other failure as one.
func TestTenantManager_DeleteKeepsTheCodeOfAConflict(t *testing.T) {
	const tenantID, clientID = "tenant-busy", "app_busy"
	for name, tc := range map[string]struct {
		wrap func(guardedStoreKV) interfaces.KVStore
		want dberrors.ErrorCode
	}{
		"conflict": {
			wrap: func(kv guardedStoreKV) interfaces.KVStore {
				return &contendedKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
			},
			want: dberrors.ErrConflict,
		},
		"store fault": {
			wrap: func(kv guardedStoreKV) interfaces.KVStore {
				return &deleteFaultKV{guardedStoreKV: kv, key: appKey(tenantID, clientID)}
			},
			want: dberrors.ErrStorage,
		},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			createTenants(t, NewBackendStorage(kv), tenantID)
			putApp(t, kv, tenantID, legacyAppKey(clientID), seedScopedApp(t, kv, tenantID, clientID))
			mgr := NewDefaultTenantManager(NewBackendStorage(tc.wrap(guardedStore(t, kv))))
			requireCode(t, mgr.DeleteTenant(context.Background(), tenantID), tc.want)
		})
	}
}

// writeFaultKV fails every write of one key and serves everything else.
type writeFaultKV struct {
	guardedStoreKV
	key string
}

var errWriteFault = errors.New("write refused by the test store")

func (f *writeFaultKV) Put(ctx context.Context, key string, value []byte) error {
	if key == f.key {
		return errWriteFault
	}
	return f.guardedStoreKV.Put(ctx, key, value)
}

func (f *writeFaultKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if key == f.key {
		return false, errWriteFault
	}
	return f.guardedStoreKV.PutIfAbsent(ctx, key, value)
}

func (f *writeFaultKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if key == f.key {
		return false, errWriteFault
	}
	return f.guardedStoreKV.CompareAndSwap(ctx, key, expected, next)
}

// TestListApps_SharedClientID proves each tenant's list shows its own
// application, whichever tenant the client ID spells.
func TestListApps_SharedClientID(t *testing.T) {
	for name, newStore := range tenantStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			kv := newStore()
			for _, tenantID := range []string{"t1", "t2"} {
				seedScopedApp(t, kv, tenantID, sharedClientID)
			}
			for _, tenantID := range []string{"t1", "t2"} {
				apps, err := NewBackendStorage(kv).ListApps(ctx, tenantID, ListOptions{})
				if err != nil || len(apps) != 1 {
					t.Fatalf("ListApps %s = %d applications, %v, want one", tenantID, len(apps), err)
				}
				if apps[0].TenantID != tenantID || apps[0].Name != "app of "+tenantID {
					t.Errorf("the list of %s shows %q of %s", tenantID, apps[0].Name, apps[0].TenantID)
				}
			}
		})
	}
}

// TestUpdateApp_FailedWriteIsAnError proves a rotation whose write of the
// record failed is an error and keeps the record, that a repeat ends the old
// secret, and that the legacy key is never written.
func TestUpdateApp_FailedWriteIsAnError(t *testing.T) {
	const clientID = "app_t1_rotated"
	for name, copied := range map[string]bool{"own legacy copy": true, "absent legacy copy": false} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			kv := newMockKVStore()
			data := kv.(*mockKVStore).data
			plaintext, digest := newSecret(t)
			old := &Application{ClientID: clientID, TenantID: "t1", ClientSecret: digest}
			putApp(t, kv, "t1", appKey("t1", clientID), old)
			if copied {
				putApp(t, kv, "t1", legacyAppKey(clientID), old)
			}
			before := maps.Clone(data)
			broken := NewAppManager(NewBackendStorage(&writeFaultKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID)}), nil)
			if _, err := broken.RotateSecretInTenant(ctx, "t1", clientID); !errors.Is(err, errWriteFault) {
				t.Fatalf("RotateSecretInTenant = %v, want the store's fault", err)
			}
			if !maps.EqualFunc(before, data, bytes.Equal) {
				t.Error("the failed rotation changed the store")
			}
			// A fault of the legacy key does not reach a rotation.
			storage := NewBackendStorage(&writeFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
			rotated, err := NewAppManager(storage, nil).RotateSecretInTenant(ctx, "t1", clientID)
			if err != nil {
				t.Fatalf("the repeated rotation: %v", err)
			}
			if !bytes.Equal(before[legacyAppKey(clientID)], data[legacyAppKey(clientID)]) {
				t.Error("the rotation wrote the legacy key")
			}
			if validByID(storage, clientID, plaintext) || validInTenant(t, storage, "t1", clientID, plaintext) {
				t.Error("the old secret still authenticates")
			}
			if !validByID(storage, clientID, rotated.ClientSecret) || !validInTenant(t, storage, "t1", clientID, rotated.ClientSecret) {
				t.Error("the new secret does not authenticate")
			}
		})
	}
}

// TestCreateApp_FailedWriteTakesTheRecordBack proves a create that could not
// write every key is an error and leaves nothing, so that it can be repeated.
func TestCreateApp_FailedWriteTakesTheRecordBack(t *testing.T) {
	const clientID = "app_t1_new"
	for name, key := range map[string]string{
		"record":      appKey("t1", clientID),
		"index entry": appTenantKey("t1", clientID),
		"legacy copy": legacyAppKey(clientID),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			kv := newMockKVStore()
			app := &Application{ClientID: clientID, TenantID: "t1"}
			broken := NewBackendStorage(&writeFaultKV{guardedStoreKV: guardedStore(t, kv), key: key})
			if err := broken.CreateApp(ctx, app); !errors.Is(err, errWriteFault) {
				t.Fatalf("CreateApp = %v, want the store's fault", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
			if err := NewBackendStorage(kv).CreateApp(ctx, app); err != nil {
				t.Fatalf("the repeated create: %v", err)
			}
			if !hasKey(t, kv, "t1", appTenantKey("t1", clientID)) || legacyOwner(t, kv, "t1", clientID) != "t1" {
				t.Error("the repeated create did not write every key")
			}
		})
	}
}

// firstWriteFaultKV fails the first guarded write of key and serves everything
// else.
type firstWriteFaultKV struct {
	guardedStoreKV
	key    string
	failed bool
}

func (f *firstWriteFaultKV) fault(key string) error {
	if key != f.key || f.failed {
		return nil
	}
	f.failed = true
	return errWriteFault
}

func (f *firstWriteFaultKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := f.fault(key); err != nil {
		return false, err
	}
	return f.guardedStoreKV.PutIfAbsent(ctx, key, value)
}

func (f *firstWriteFaultKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := f.fault(key); err != nil {
		return false, err
	}
	return f.guardedStoreKV.CompareAndSwap(ctx, key, expected, next)
}

// TestCreateApp_FailedWriteKeepsAStaleCopyOut proves a create that fails at the
// owner entry does not bring back a full copy its tenant no longer lists, also
// when a second fault stops the rollback at any step.
func TestCreateApp_FailedWriteKeepsAStaleCopyOut(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for name, second := range map[string]func(guardedStoreKV) guardedStoreKV{
		"rollback done": func(kv guardedStoreKV) guardedStoreKV { return kv },
		"legacy marker written": func(kv guardedStoreKV) guardedStoreKV {
			return &writeFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
		"record marker removed": func(kv guardedStoreKV) guardedStoreKV {
			return &deleteFaultKV{guardedStoreKV: kv, key: appKey("t1", clientID)}
		},
		"legacy marker removed": func(kv guardedStoreKV) guardedStoreKV {
			return &deleteFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
		"index entry removed": func(kv guardedStoreKV) guardedStoreKV {
			return &deleteFaultKV{guardedStoreKV: kv, key: appTenantKey("t1", clientID)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			stale := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
			if err := kv.Delete(ctx, appTenantKey("t1", clientID)); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			requireNoAuth(t, storage, clientID, stale)

			for range 2 {
				plaintext, digest := newSecret(t)
				broken := NewBackendStorage(&firstWriteFaultKV{guardedStoreKV: second(guardedStore(t, kv)), key: legacyAppKey(clientID)})
				err := broken.CreateApp(ctx, &Application{ClientID: clientID, TenantID: "t1", ClientSecret: digest})
				if !errors.Is(err, errWriteFault) {
					t.Fatalf("CreateApp = %v, want the store's fault", err)
				}
				requireNoAuth(t, storage, clientID, stale, plaintext)
			}
			if left := len(kv.(*mockKVStore).data); name == "rollback done" && left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}

			secret := createSecretApp(t, storage, "t1", clientID)
			if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t1", clientID, secret) {
				t.Error("the application of the repeated create does not authenticate")
			}
			requireNoAuth(t, storage, clientID, stale)
			if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
				t.Fatalf("DeleteAppByTenant: %v", err)
			}
			requireNoAuth(t, storage, clientID, stale, secret)
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left after the delete, want none", left)
			}
		})
	}
}

// TestCreateApp_FailedWriteKeepsAVouchedCopy proves the same failed create
// leaves a full copy its tenant still lists as it was.
func TestCreateApp_FailedWriteKeepsAVouchedCopy(t *testing.T) {
	const clientID = "portal-client"
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	secret := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
	before := maps.Clone(kv.(*mockKVStore).data)
	broken := NewBackendStorage(&firstWriteFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
	err := broken.CreateApp(context.Background(), &Application{ClientID: clientID, TenantID: "t1"})
	if !errors.Is(err, errWriteFault) {
		t.Fatalf("CreateApp = %v, want the store's fault", err)
	}
	if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
		t.Error("the failed create changed the store")
	}
	if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t1", clientID, secret) {
		t.Error("the full copy no longer authenticates")
	}
}

// TestCreateApp_IndexReadFaultWritesNothing proves a create that cannot tell
// whether its tenant still lists a full copy stops before its first write.
func TestCreateApp_IndexReadFaultWritesNothing(t *testing.T) {
	const clientID = "portal-client"
	kv := newMockKVStore()
	putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
	before := maps.Clone(kv.(*mockKVStore).data)
	broken := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: appTenantKey("t1", clientID)})
	err := broken.CreateApp(context.Background(), &Application{ClientID: clientID, TenantID: "t1"})
	if err == nil || dberrors.IsNotFound(err) || errors.Is(err, ErrAlreadyExists) {
		t.Errorf("CreateApp = %v, want the store's fault", err)
	}
	if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
		t.Error("the refused create changed the store")
	}
}

// TestCreateApp_TakenIDIsAlreadyExists proves a create over a record of the
// tenant changes nothing.
func TestCreateApp_TakenIDIsAlreadyExists(t *testing.T) {
	kv := newMockKVStore()
	seedScopedApp(t, kv, "t1", sharedClientID)
	before := maps.Clone(kv.(*mockKVStore).data)
	err := NewBackendStorage(kv).CreateApp(context.Background(), &Application{ClientID: sharedClientID, TenantID: "t1", Name: "second"})
	if !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("CreateApp = %v, want already exists", err)
	}
	if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
		t.Error("the refused create changed the store")
	}
}

// TestAppWrites_LegacyCopyChangesOwnerMeanwhile proves a create, an update and
// a delete in t1 keep a legacy copy that t2 wrote between their read and their
// write.
func TestAppWrites_LegacyCopyChangesOwnerMeanwhile(t *testing.T) {
	ctx := context.Background()
	app := &Application{ClientID: sharedClientID, TenantID: "t1", Name: "written"}
	for name, write := range map[string]func(*BackendStorage) error{
		"create": func(s *BackendStorage) error { return s.CreateApp(ctx, app) },
		"update": func(s *BackendStorage) error { return s.UpdateApp(ctx, app) },
		"delete": func(s *BackendStorage) error { return s.DeleteAppByTenant(ctx, "t1", sharedClientID) },
	} {
		for _, owner := range []string{"", "t1"} {
			t.Run(name+"/legacy copy of "+owner, func(t *testing.T) {
				kv := newMockKVStore()
				if name != "create" {
					seedScopedApp(t, kv, "t1", sharedClientID)
				}
				if owner != "" {
					putApp(t, kv, "t1", legacyAppKey(sharedClientID), &Application{ClientID: sharedClientID, TenantID: owner})
				}
				read := legacyAppKey(sharedClientID)
				if name == "update" {
					read = appKey("t1", sharedClientID) // an update reads the record only
				}
				hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: read, hook: func() {
					putSecretApp(t, kv, "t2", legacyAppKey(sharedClientID), sharedClientID)
				}}
				if err := write(NewBackendStorage(hooked)); err != nil {
					t.Fatalf("write: %v", err)
				}
				if got := legacyOwner(t, kv, "t2", sharedClientID); got != "t2" {
					t.Errorf("the legacy copy belongs to %q, want t2", got)
				}
				if got, want := hasKey(t, kv, "t1", appKey("t1", sharedClientID)), name != "delete"; got != want {
					t.Errorf("the record of t1 is there: %v, want %v", got, want)
				}
			})
		}
	}
}

// TestUpdateApp_RecordDeletedMeanwhile proves an update that lost the record
// to a delete is not found and leaves no legacy copy behind.
func TestUpdateApp_RecordDeletedMeanwhile(t *testing.T) {
	const clientID = "app_t1_gone"
	kv := newMockKVStore()
	seedScopedApp(t, kv, "t1", clientID)
	hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID), hook: func() {
		if err := NewBackendStorage(kv).DeleteAppByTenant(context.Background(), "t1", clientID); err != nil {
			t.Errorf("DeleteAppByTenant: %v", err)
		}
	}}
	err := NewBackendStorage(hooked).UpdateApp(context.Background(), &Application{ClientID: clientID, TenantID: "t1", Name: "late"})
	if !dberrors.IsNotFound(err) {
		t.Errorf("UpdateApp = %v, want not found", err)
	}
	if left := len(kv.(*mockKVStore).data); left != 0 {
		t.Errorf("%d keys are left, want none", left)
	}
}

// contendedKV changes key after every read of it, so that no guarded write on
// the bytes read ever wins.
type contendedKV struct {
	guardedStoreKV
	key   string
	reads int
}

func (k *contendedKV) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := k.guardedStoreKV.Get(ctx, key)
	if err == nil && key == k.key {
		k.reads++
		err = k.guardedStoreKV.Put(ctx, key, append(bytes.Clone(data), ' '))
	}
	return data, err
}

// TestAppWrites_LostEveryRoundIsAConflict proves an update, a delete and the
// deletion of the tenant that lose every round say so.
func TestAppWrites_LostEveryRoundIsAConflict(t *testing.T) {
	const clientID = "app_t1_busy"
	ctx := context.Background()
	writes := map[string]func(*BackendStorage) error{
		"update": func(s *BackendStorage) error {
			return s.UpdateApp(ctx, &Application{ClientID: clientID, TenantID: "t1"})
		},
		"delete":        func(s *BackendStorage) error { return s.DeleteAppByTenant(ctx, "t1", clientID) },
		"delete tenant": func(s *BackendStorage) error { return s.DeleteTenant(ctx, "t1") },
	}
	for name, write := range writes {
		for _, key := range []string{appKey("t1", clientID), legacyAppKey(clientID)} {
			if name == "delete tenant" && key == appKey("t1", clientID) {
				continue // the deletion of a tenant takes the record as it is
			}
			if name == "update" && key == legacyAppKey(clientID) {
				continue // an update does not touch the legacy key
			}
			reads := guardedAppRounds
			if name == "delete" && key == legacyAppKey(clientID) {
				reads++ // a delete reads both keys before its first write
			}
			t.Run(name+"/"+key, func(t *testing.T) {
				kv := newMockKVStore()
				seedTenantWithApp(t, kv, clientID)
				contended := &contendedKV{guardedStoreKV: guardedStore(t, kv), key: key}
				err := write(NewBackendStorage(contended))
				requireCode(t, err, dberrors.ErrConflict)
				if contended.reads != reads {
					t.Errorf("%d reads, want %d", contended.reads, reads)
				}
				if !hasKey(t, kv, "t1", key) {
					t.Errorf("%s is gone", key)
				}
			})
		}
	}
}

// TestDeleteAppInTenant_IndexFaultIsAnError proves a delete that left the
// index entry is an error, and that the repeat removes the entry.
func TestDeleteAppInTenant_IndexFaultIsAnError(t *testing.T) {
	const clientID = "app_t1_half"
	ctx := context.Background()
	kv := newMockKVStore()
	putApp(t, kv, "t1", legacyAppKey(clientID), seedScopedApp(t, kv, "t1", clientID))

	broken := NewAppManager(NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: appTenantKey("t1", clientID)}), nil)
	for range 2 {
		if err := broken.DeleteAppInTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
			t.Fatalf("DeleteAppInTenant = %v, want the store's fault", err)
		}
	}
	m := NewAppManager(NewBackendStorage(kv), nil)
	if err := m.DeleteAppInTenant(ctx, "t1", clientID); err != nil {
		t.Fatalf("the repeated delete: %v", err)
	}
	if left := len(kv.(*mockKVStore).data); left != 0 {
		t.Errorf("%d keys are left, want none", left)
	}
	if err := m.DeleteAppInTenant(ctx, "t1", clientID); !dberrors.IsNotFound(err) {
		t.Errorf("the delete after the repeat = %v, want not found", err)
	}
}

// recreateKV stores a new record of an application right before its index entry
// is deleted.
type recreateKV struct {
	guardedStoreKV
	entry    string
	recreate func()
}

func (k *recreateKV) Delete(ctx context.Context, key string) error {
	if key == k.entry {
		k.recreate()
	}
	return k.guardedStoreKV.Delete(ctx, key)
}

// TestDeleteAppInTenant_KeepsTheEntryOfANewRecord proves the index never
// misses an application that was created while its predecessor was deleted.
func TestDeleteAppInTenant_KeepsTheEntryOfANewRecord(t *testing.T) {
	const clientID = "app_t1_again"
	ctx := context.Background()
	kv := newMockKVStore()
	app := seedScopedApp(t, kv, "t1", clientID)
	storage := NewBackendStorage(&recreateKV{guardedStoreKV: guardedStore(t, kv), entry: appTenantKey("t1", clientID), recreate: func() {
		putApp(t, kv, "t1", appKey("t1", clientID), app)
	}})
	if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
		t.Fatalf("DeleteAppByTenant: %v", err)
	}
	if count, err := storage.CountTenantAppIndex(ctx, "t1"); err != nil || count != 1 {
		t.Errorf("CountTenantAppIndex = %d, %v, want the new application", count, err)
	}
}

// TestAppWrites_RefuseAStoreWithoutGuardedWrites proves the application writes
// are refused before anything is written when the store cannot decide a
// conditional write.
func TestAppWrites_RefuseAStoreWithoutGuardedWrites(t *testing.T) {
	const clientID = "app_t1_kept"
	ctx := context.Background()
	for name, write := range map[string]func(*BackendStorage) error{
		"create": func(s *BackendStorage) error {
			return s.CreateApp(ctx, &Application{ClientID: "app_t1_new", TenantID: "t1"})
		},
		"update": func(s *BackendStorage) error {
			return s.UpdateApp(ctx, &Application{ClientID: clientID, TenantID: "t1"})
		},
		"delete":           func(s *BackendStorage) error { return s.DeleteApp(ctx, clientID) },
		"delete by tenant": func(s *BackendStorage) error { return s.DeleteAppByTenant(ctx, "t1", clientID) },
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			putApp(t, kv, "t1", legacyAppKey(clientID), seedScopedApp(t, kv, "t1", clientID))
			before := maps.Clone(kv.(*mockKVStore).data)
			var refusal *guardedDeleteUnsupportedError
			if err := write(NewBackendStorage(&unguardedKVStore{KVStore: kv})); !errors.As(err, &refusal) {
				t.Errorf("write = %v, want a refusal", err)
			}
			if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
				t.Error("the refused write changed the store")
			}
		})
	}
}
