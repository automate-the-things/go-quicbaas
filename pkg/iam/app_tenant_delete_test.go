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
	"encoding/json"
	"errors"
	"maps"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// sharedClientID is a client ID both tenants of these tests hold. It encodes
// t2, so a lookup by client ID alone finds the record of t2.
const sharedClientID = "app_t2_shared"

// guardedStoreKV is a store with the guarded writes the server's stores have.
type guardedStoreKV interface {
	interfaces.KVStore
	tenantCreator
	appSwapper
	linkIndexConditionalDeleter
}

// guardedStore returns kv with its guarded writes, so that a wrapper that
// embeds it has them too.
func guardedStore(t *testing.T, kv interfaces.KVStore) guardedStoreKV {
	t.Helper()
	guarded, ok := kv.(guardedStoreKV)
	if !ok {
		t.Fatalf("%T has no guarded writes", kv)
	}
	return guarded
}

// putApp stores app under key in the store of tenantID.
func putApp(t *testing.T, kv interfaces.KVStore, tenantID, key string, app *Application) {
	t.Helper()
	data, err := json.Marshal(app)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	putRaw(t, kv, tenantID, key, data)
}

func putRaw(t *testing.T, kv interfaces.KVStore, tenantID, key string, data []byte) {
	t.Helper()
	if err := kv.Put(appTenantContext(context.Background(), tenantID), key, data); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
}

// seedScopedApp stores the scoped record and the index entry of clientID in
// tenantID, without a legacy copy.
func seedScopedApp(t *testing.T, kv interfaces.KVStore, tenantID, clientID string) *Application {
	t.Helper()
	app := &Application{ClientID: clientID, TenantID: tenantID, Name: "app of " + tenantID}
	putApp(t, kv, tenantID, appKey(tenantID, clientID), app)
	putRaw(t, kv, tenantID, appTenantKey(tenantID, clientID), []byte(clientID))
	return app
}

// hasKey reports whether the store of tenantID holds key.
func hasKey(t *testing.T, kv interfaces.KVStore, tenantID, key string) bool {
	t.Helper()
	data, err := kv.Get(appTenantContext(context.Background(), tenantID), key)
	if err != nil && !dberrors.IsNotFound(err) {
		t.Fatalf("Get %s: %v", key, err)
	}
	return err == nil && data != nil
}

// legacyOwner returns the tenant the legacy copy of clientID in the store of
// tenantID names, or "" when there is none.
func legacyOwner(t *testing.T, kv interfaces.KVStore, tenantID, clientID string) string {
	t.Helper()
	if !hasKey(t, kv, tenantID, legacyAppKey(clientID)) {
		return ""
	}
	data, err := kv.Get(appTenantContext(context.Background(), tenantID), legacyAppKey(clientID))
	if err != nil {
		t.Fatalf("Get legacy copy: %v", err)
	}
	var app Application
	if err := json.Unmarshal(data, &app); err != nil {
		t.Fatalf("Unmarshal legacy copy: %v", err)
	}
	return app.TenantID
}

// TestDeleteAppInTenant_LeavesTheOtherTenant proves a delete in one tenant
// removes that tenant's record and index entry, and nothing of another tenant
// that holds the same client ID.
func TestDeleteAppInTenant_LeavesTheOtherTenant(t *testing.T) {
	for name, newStore := range tenantStores() {
		for _, tt := range []struct{ deleted, kept string }{{"t1", "t2"}, {"t2", "t1"}} {
			for _, owner := range []string{"t1", "t2"} {
				t.Run(name+"/delete in "+tt.deleted+"/legacy copy of "+owner, func(t *testing.T) {
					ctx := context.Background()
					kv := newStore()
					for _, tenantID := range []string{"t1", "t2"} {
						seedScopedApp(t, kv, tenantID, sharedClientID)
					}
					putApp(t, kv, tt.deleted, legacyAppKey(sharedClientID), &Application{ClientID: sharedClientID, TenantID: owner})
					storage := NewBackendStorage(kv)

					if err := NewAppManager(storage, nil).DeleteAppInTenant(ctx, tt.deleted, sharedClientID); err != nil {
						t.Fatalf("DeleteAppInTenant: %v", err)
					}

					if app, err := storage.GetAppByTenant(ctx, tt.kept, sharedClientID); err != nil || app.TenantID != tt.kept {
						t.Errorf("the record of %s = %+v, %v, want it kept", tt.kept, app, err)
					}
					if !hasKey(t, kv, tt.kept, appTenantKey(tt.kept, sharedClientID)) {
						t.Errorf("the index entry of %s is gone", tt.kept)
					}
					if app, err := storage.GetAppByTenant(ctx, tt.deleted, sharedClientID); !dberrors.IsNotFound(err) {
						t.Errorf("the record of %s = %+v, %v, want not found", tt.deleted, app, err)
					}
					if hasKey(t, kv, tt.deleted, appTenantKey(tt.deleted, sharedClientID)) {
						t.Errorf("the index entry of %s is still there", tt.deleted)
					}
					want := owner
					if owner == tt.deleted {
						want = ""
					}
					if got := legacyOwner(t, kv, tt.deleted, sharedClientID); got != want {
						t.Errorf("the legacy copy belongs to %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// TestDeleteAppInTenant_LegacyOnlyClient proves a client that exists only as a
// legacy copy is deleted in its own tenant and not found in another.
func TestDeleteAppInTenant_LegacyOnlyClient(t *testing.T) {
	for _, clientID := range []string{"portal-client", sharedClientID} {
		t.Run(clientID, func(t *testing.T) {
			ctx := context.Background()
			kv := newMockKVStore()
			putApp(t, kv, "t1", legacyAppKey(clientID), &Application{ClientID: clientID, TenantID: "t1"})
			m := NewAppManager(NewBackendStorage(kv), nil)
			if err := m.DeleteAppInTenant(ctx, "t2", clientID); !dberrors.IsNotFound(err) {
				t.Errorf("delete in t2 = %v, want not found", err)
			}
			if got := legacyOwner(t, kv, "t1", clientID); got != "t1" {
				t.Fatalf("after the delete in t2 the legacy copy belongs to %q, want t1", got)
			}
			if err := m.DeleteAppInTenant(ctx, "t1", clientID); err != nil {
				t.Fatalf("delete in t1: %v", err)
			}
			if hasKey(t, kv, "t1", legacyAppKey(clientID)) {
				t.Error("the legacy copy is still there")
			}
		})
	}
}

// TestDeleteAppInTenant_WrongTenantIsNotFound proves, over both storages, that
// a tenant that does not hold the client deletes nothing.
func TestDeleteAppInTenant_WrongTenantIsNotFound(t *testing.T) {
	for name, newStorage := range checkedStorages() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			storage := newStorage()
			if err := storage.CreateApp(ctx, &Application{ClientID: sharedClientID, TenantID: "t2"}); err != nil {
				t.Fatalf("CreateApp: %v", err)
			}
			m := NewAppManager(storage, nil)
			if err := m.DeleteAppInTenant(ctx, "t1", sharedClientID); !dberrors.IsNotFound(err) {
				t.Errorf("delete in t1 = %v, want not found", err)
			}
			if err := m.DeleteAppInTenant(ctx, "t2", "app_t2_absent"); !dberrors.IsNotFound(err) {
				t.Errorf("delete of an unknown client = %v, want not found", err)
			}
			if _, err := storage.GetAppByTenant(ctx, "t2", sharedClientID); err != nil {
				t.Fatalf("the record of t2 after the delete in t1: %v", err)
			}
			if err := m.DeleteAppInTenant(ctx, "t2", sharedClientID); err != nil {
				t.Fatalf("delete in t2: %v", err)
			}
			if _, err := storage.GetAppByTenant(ctx, "t2", sharedClientID); !dberrors.IsNotFound(err) {
				t.Errorf("the record of t2 after its delete: %v, want not found", err)
			}
		})
	}
}

// TestDeleteApp_FailedReadDeletesNothing proves a store fault, a record that
// does not decode and a record that names another owner stop a delete before
// its first write, on the scoped key and on the legacy key alike.
func TestDeleteApp_FailedReadDeletesNothing(t *testing.T) {
	const clientID = "app_t1_kept"
	scoped, legacy := appKey("t1", clientID), legacyAppKey(clientID)
	foreign, err := json.Marshal(&Application{ClientID: clientID, TenantID: "t2"})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for name, tt := range map[string]struct {
		faultKey, rawKey string
		raw              []byte
		notFound         bool
		tenantOnly       bool
	}{
		"fault on the scoped key":              {faultKey: scoped},
		"fault on the legacy key":              {faultKey: legacy},
		"corrupt scoped record":                {rawKey: scoped, raw: []byte("{not json")},
		"corrupt legacy copy":                  {rawKey: legacy, raw: []byte("{not json")},
		"scoped record that names another one": {rawKey: scoped, raw: foreign, notFound: true, tenantOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			app := seedScopedApp(t, kv, "t1", clientID)
			putApp(t, kv, "t1", legacy, app)
			if tt.rawKey != "" {
				putRaw(t, kv, "t1", tt.rawKey, tt.raw)
			}
			before := maps.Clone(kv.(*mockKVStore).data)
			storage := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: tt.faultKey})
			m := NewAppManager(storage, nil)
			deletes := map[string]func(context.Context) error{
				"in the tenant": func(ctx context.Context) error { return m.DeleteAppInTenant(ctx, "t1", clientID) },
			}
			if !tt.tenantOnly {
				deletes["unscoped"] = func(ctx context.Context) error { return m.DeleteApp(ctx, clientID) }
			}
			for path, del := range deletes {
				if err := del(context.Background()); err == nil || dberrors.IsNotFound(err) != tt.notFound {
					t.Errorf("%s: the delete = %v, want an error, not found %v", path, err, tt.notFound)
				}
				if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
					t.Fatalf("%s: the delete changed the store", path)
				}
			}
		})
	}
}

// deleteFaultKV fails the delete of one key and serves everything else.
type deleteFaultKV struct {
	guardedStoreKV
	key string
}

var errDeleteFault = errors.New("delete refused by the test store")

func (f *deleteFaultKV) Delete(ctx context.Context, key string) error {
	if key == f.key {
		return errDeleteFault
	}
	return f.guardedStoreKV.Delete(ctx, key)
}

func (f *deleteFaultKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if key == f.key {
		return false, errDeleteFault
	}
	return f.guardedStoreKV.CompareAndDelete(ctx, key, expected)
}

// TestDeleteAppInTenant_IncompleteDeleteIsAnError proves a delete that left
// the legacy copy, which still answers a lookup, is reported and can be
// repeated.
func TestDeleteAppInTenant_IncompleteDeleteIsAnError(t *testing.T) {
	const clientID = "app_t1_half"
	ctx := context.Background()
	kv := newMockKVStore()
	putApp(t, kv, "t1", legacyAppKey(clientID), seedScopedApp(t, kv, "t1", clientID))

	broken := NewAppManager(NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)}), nil)
	if err := broken.DeleteAppInTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
		t.Fatalf("DeleteAppInTenant = %v, want the store's fault", err)
	}
	if err := NewAppManager(NewBackendStorage(kv), nil).DeleteAppInTenant(ctx, "t1", clientID); err != nil {
		t.Fatalf("the repeated delete: %v", err)
	}
	if left := len(kv.(*mockKVStore).data); left != 0 {
		t.Errorf("%d keys are left, want none", left)
	}
}

// unscopedAppStorage is an application store with the methods AppStorage
// names and no others.
type unscopedAppStorage struct{ AppStorage }

// TestDeleteAppInTenant_StoreWithoutTenantDeleteIsRefused proves a store that
// cannot delete within a tenant is refused, and that the delete which looks a
// client up by its ID alone does not take its place.
func TestDeleteAppInTenant_StoreWithoutTenantDeleteIsRefused(t *testing.T) {
	ctx := context.Background()
	storage := NewMemoryStorage()
	if err := storage.CreateApp(ctx, &Application{ClientID: "c1", TenantID: "t1", Name: "app"}); err != nil {
		t.Fatalf("CreateApp: %v", err)
	}

	err := NewAppManager(unscopedAppStorage{storage}, nil).DeleteAppInTenant(ctx, "t1", "c1")
	var refusal *tenantDeleteUnsupportedError
	if !errors.As(err, &refusal) {
		t.Fatalf("DeleteAppInTenant = %v, want *tenantDeleteUnsupportedError", err)
	}
	if dberrors.IsNotFound(err) {
		t.Errorf("the refusal reads as not found: %v", err)
	}
	if _, err := storage.GetAppByTenant(ctx, "t1", "c1"); err != nil {
		t.Errorf("the application is gone: %v", err)
	}
}

// TestDeleteApp_LeavesAnotherTenantsLegacyCopy proves the unscoped delete
// removes the legacy copy of the record it found and no other one.
func TestDeleteApp_LeavesAnotherTenantsLegacyCopy(t *testing.T) {
	for owner, want := range map[string]string{"t1": "t1", "t2": ""} {
		t.Run("legacy copy of "+owner, func(t *testing.T) {
			kv := newMockKVStore()
			seedScopedApp(t, kv, "t2", sharedClientID)
			putApp(t, kv, "t2", legacyAppKey(sharedClientID), &Application{ClientID: sharedClientID, TenantID: owner})
			if err := NewBackendStorage(kv).DeleteApp(context.Background(), sharedClientID); err != nil {
				t.Fatalf("DeleteApp: %v", err)
			}
			if hasKey(t, kv, "t2", appKey("t2", sharedClientID)) {
				t.Error("the record of t2 is still there")
			}
			if got := legacyOwner(t, kv, "t2", sharedClientID); got != want {
				t.Errorf("the legacy copy belongs to %q, want %q", got, want)
			}
		})
	}
}

// TestAppWrites_LeaveAnotherTenantsLegacyCopy proves a create, an update and a
// secret rotation in t1 keep the legacy copy of t2. A create writes its owner
// entry when the key is empty or its own; the other two never write the key.
func TestAppWrites_LeaveAnotherTenantsLegacyCopy(t *testing.T) {
	ctx := context.Background()
	app := &Application{ClientID: sharedClientID, TenantID: "t1", Name: "written"}
	writes := map[string]func(*BackendStorage) error{
		"create": func(s *BackendStorage) error { return s.CreateApp(ctx, app) },
		"update": func(s *BackendStorage) error { return s.UpdateApp(ctx, app) },
		"rotate": func(s *BackendStorage) error {
			_, err := NewAppManager(s, nil).RotateSecretInTenant(ctx, "t1", sharedClientID)
			return err
		},
	}
	for name, write := range writes {
		for owner, want := range map[string]string{"": "t1", "t1": "t1", "t2": "t2"} {
			t.Run(name+"/legacy copy of "+owner, func(t *testing.T) {
				kv := newMockKVStore()
				if name != "create" {
					seedScopedApp(t, kv, "t1", sharedClientID)
				}
				if owner != "" {
					putApp(t, kv, "t1", legacyAppKey(sharedClientID), &Application{ClientID: sharedClientID, TenantID: owner})
					putRaw(t, kv, "t1", appTenantKey(owner, sharedClientID), []byte(sharedClientID))
				}
				before := bytes.Clone(kv.(*mockKVStore).data[legacyAppKey(sharedClientID)])
				if err := write(NewBackendStorage(kv)); err != nil {
					t.Fatalf("write: %v", err)
				}
				if name != "create" {
					want = owner
				}
				if got := legacyOwner(t, kv, "t1", sharedClientID); got != want {
					t.Errorf("the legacy copy belongs to %q, want %q", got, want)
				}
				legacy := kv.(*mockKVStore).data[legacyAppKey(sharedClientID)]
				if name != "create" {
					if !bytes.Equal(legacy, before) {
						t.Errorf("the legacy key changed from %q to %q", before, legacy)
					}
					return
				}
				entry, err := appStub{TenantID: "t1", ClientID: sharedClientID, OwnerEntry: true}.encode("test")
				if err != nil {
					t.Fatalf("encode: %v", err)
				}
				if bytes.Equal(entry, legacy) != (want == "t1") {
					t.Errorf("the legacy key holds the owner entry of t1: %v, want %v", !(want == "t1"), want == "t1")
				}
			})
		}
	}
}

// TestAppWrites_LegacyReadFaultWritesNothing proves a create and a delete that
// cannot tell whose the legacy value is fail before their first write.
func TestAppWrites_LegacyReadFaultWritesNothing(t *testing.T) {
	const clientID = "app_t1_kept"
	for name, write := range map[string]func(*BackendStorage, *Application) error{
		"create": func(s *BackendStorage, app *Application) error { return s.CreateApp(context.Background(), app) },
		"delete": func(s *BackendStorage, app *Application) error {
			return s.DeleteAppByTenant(context.Background(), app.TenantID, app.ClientID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			if name == "delete" {
				seedScopedApp(t, kv, "t1", clientID)
			}
			before := maps.Clone(kv.(*mockKVStore).data)
			storage := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
			if err := write(storage, &Application{ClientID: clientID, TenantID: "t1", Name: "written"}); err == nil || dberrors.IsNotFound(err) {
				t.Errorf("write = %v, want the store's fault", err)
			}
			if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
				t.Error("the write changed the store")
			}
		})
	}
}
