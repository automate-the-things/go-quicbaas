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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// createSecretApp creates clientID in tenantID and returns its secret.
func createSecretApp(t *testing.T, storage AppStorage, tenantID, clientID string) string {
	t.Helper()
	plaintext, digest := newSecret(t)
	app := &Application{ClientID: clientID, TenantID: tenantID, ClientSecret: digest}
	if err := storage.CreateApp(context.Background(), app); err != nil {
		t.Fatalf("CreateApp %s in %s: %v", clientID, tenantID, err)
	}
	return plaintext
}

// putSecretApp stores a full application of tenantID under key and its index
// entry, as an older build did, and returns its secret.
func putSecretApp(t *testing.T, kv interfaces.KVStore, tenantID, key, clientID string) string {
	t.Helper()
	plaintext, digest := newSecret(t)
	putApp(t, kv, tenantID, key, &Application{ClientID: clientID, TenantID: tenantID, ClientSecret: digest})
	putRaw(t, kv, tenantID, appTenantKey(tenantID, clientID), []byte(clientID))
	return plaintext
}

// validByID reports whether secret authenticates clientID when no tenant is
// named.
func validByID(storage *BackendStorage, clientID, secret string) bool {
	valid, err := storage.ValidateClientSecret(context.Background(), clientID, secret)
	return err == nil && valid
}

// validInTenant reports whether secret authenticates clientID in tenantID.
func validInTenant(t *testing.T, storage *BackendStorage, tenantID, clientID, secret string) bool {
	t.Helper()
	valid, err := NewAppManager(storage, nil).ValidateClientCredentialsInTenant(context.Background(), tenantID, clientID, secret)
	return err == nil && valid
}

// requireNoAuth requires that none of secrets authenticates clientID, by its
// ID alone or in t1.
func requireNoAuth(t *testing.T, storage *BackendStorage, clientID string, secrets ...string) {
	t.Helper()
	for i, secret := range secrets {
		if validByID(storage, clientID, secret) {
			t.Errorf("secret %d authenticates by client ID", i)
		}
		if validInTenant(t, storage, "t1", clientID, secret) {
			t.Errorf("secret %d authenticates in the tenant", i)
		}
	}
}

// TestDeleteApp_RepeatStaysInItsTenant proves an unscoped delete that failed
// at any step finishes the same tenant's delete when it is repeated, and never
// touches another tenant's application with the same client ID.
func TestDeleteApp_RepeatStaysInItsTenant(t *testing.T) {
	record := appKey("t2", sharedClientID)
	for step, broken := range map[string]func(guardedStoreKV) interfaces.KVStore{
		"record": func(kv guardedStoreKV) interfaces.KVStore { return &writeFaultKV{guardedStoreKV: kv, key: record} },
		"legacy value": func(kv guardedStoreKV) interfaces.KVStore {
			return &deleteFaultKV{guardedStoreKV: kv, key: legacyAppKey(sharedClientID)}
		},
		"marker": func(kv guardedStoreKV) interfaces.KVStore { return &deleteFaultKV{guardedStoreKV: kv, key: record} },
	} {
		for _, first := range []string{"t1", "t2"} {
			if step == "legacy value" && first == "t1" {
				continue // the legacy key is t1's, so the delete has no such step
			}
			t.Run(step+"/created first "+first, func(t *testing.T) {
				ctx := context.Background()
				kv := newMockKVStore()
				storage := NewBackendStorage(kv)
				secrets := map[string]string{}
				for _, tenantID := range []string{first, otherTenant(first)} {
					secrets[tenantID] = createSecretApp(t, storage, tenantID, sharedClientID)
				}

				err := NewBackendStorage(broken(guardedStore(t, kv))).DeleteApp(ctx, sharedClientID)
				if step == "record" {
					if err == nil {
						t.Fatal("the broken delete returned no error")
					}
				} else {
					// The store may have removed the marker, so nothing asks for a repeat.
					if err != nil {
						t.Fatalf("the broken delete: %v", err)
					}
					if validInTenant(t, storage, "t2", sharedClientID, secrets["t2"]) || validByID(storage, sharedClientID, secrets["t2"]) {
						t.Error("the application of t2 authenticates after the broken delete")
					}
				}
				if err := storage.DeleteApp(ctx, sharedClientID); err != nil {
					t.Fatalf("the repeated delete: %v", err)
				}

				if !validInTenant(t, storage, "t1", sharedClientID, secrets["t1"]) {
					t.Error("the application of t1 no longer authenticates")
				}
				if !hasKey(t, kv, "t1", appTenantKey("t1", sharedClientID)) {
					t.Error("the index entry of t1 is gone")
				}
				if validInTenant(t, storage, "t2", sharedClientID, secrets["t2"]) || validByID(storage, sharedClientID, secrets["t2"]) {
					t.Error("the application of t2 still authenticates")
				}
				for _, key := range []string{record, appTenantKey("t2", sharedClientID)} {
					if hasKey(t, kv, "t2", key) {
						t.Errorf("%s is still there", key)
					}
				}
			})
		}
	}
}

// TestDeleteApp_FullCopyOnly proves the delete of an application that exists
// only as a full copy of an older build ends its secret with the first step,
// and that a repeat finishes it.
func TestDeleteApp_FullCopyOnly(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for _, key := range []string{legacyAppKey(clientID), appKey("t1", clientID)} {
		t.Run(key, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			secret := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
			broken := NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: key})
			if err := broken.DeleteApp(ctx, clientID); err != nil {
				t.Fatalf("DeleteApp: %v", err)
			}
			requireNoAuth(t, storage, clientID, secret)
			if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
				t.Fatalf("the repeated delete: %v", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
		})
	}
}

// TestUpdateApp_FailedWriteKeepsTheOldSecret proves a rotation that failed
// leaves every lookup on the secret the caller has.
func TestUpdateApp_FailedWriteKeepsTheOldSecret(t *testing.T) {
	const clientID = "portal-client"
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	secret := createSecretApp(t, storage, "t1", clientID)
	broken := NewBackendStorage(&writeFaultKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID)})
	if _, err := NewAppManager(broken, nil).RotateSecretInTenant(context.Background(), "t1", clientID); !errors.Is(err, errWriteFault) {
		t.Fatalf("RotateSecretInTenant = %v, want the store's fault", err)
	}
	if !validByID(storage, clientID, secret) {
		t.Error("the old secret no longer authenticates by client ID")
	}
	if !validInTenant(t, storage, "t1", clientID, secret) {
		t.Error("the old secret no longer authenticates in the tenant")
	}
}

// keyHookKV runs before and after once each, around the first write or delete
// of key.
type keyHookKV struct {
	guardedStoreKV
	key           string
	before, after func()
}

func (k *keyHookKV) around(key string, change func()) {
	if key != k.key {
		change()
		return
	}
	before, after := k.before, k.after
	k.before, k.after = nil, nil
	if before != nil {
		before()
	}
	change()
	if after != nil {
		after()
	}
}

func (k *keyHookKV) Put(ctx context.Context, key string, value []byte) (err error) {
	k.around(key, func() { err = k.guardedStoreKV.Put(ctx, key, value) })
	return err
}

func (k *keyHookKV) PutIfAbsent(ctx context.Context, key string, value []byte) (stored bool, err error) {
	k.around(key, func() { stored, err = k.guardedStoreKV.PutIfAbsent(ctx, key, value) })
	return stored, err
}

func (k *keyHookKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (won bool, err error) {
	k.around(key, func() { won, err = k.guardedStoreKV.CompareAndSwap(ctx, key, expected, next) })
	return won, err
}

func (k *keyHookKV) Delete(ctx context.Context, key string) (err error) {
	k.around(key, func() { err = k.guardedStoreKV.Delete(ctx, key) })
	return err
}

func (k *keyHookKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (won bool, err error) {
	k.around(key, func() { won, err = k.guardedStoreKV.CompareAndDelete(ctx, key, expected) })
	return won, err
}

// TestCreateApp_OvertakenByADelete proves a create that a complete delete
// overtook at any of its writes leaves nothing that authenticates and no index
// entry.
func TestCreateApp_OvertakenByADelete(t *testing.T) {
	const clientID = "portal-client"
	for name, key := range map[string]string{
		"record":      appKey("t1", clientID),
		"index entry": appTenantKey("t1", clientID),
		"legacy key":  legacyAppKey(clientID),
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			hooked := NewBackendStorage(&keyHookKV{guardedStoreKV: guardedStore(t, kv), key: key, after: func() {
				if err := storage.DeleteAppByTenant(context.Background(), "t1", clientID); err != nil {
					t.Errorf("DeleteAppByTenant: %v", err)
				}
			}})
			secret := createSecretApp(t, hooked, "t1", clientID)
			requireNoAuth(t, storage, clientID, secret)
			if _, err := storage.GetApp(context.Background(), clientID); !dberrors.IsNotFound(err) {
				t.Errorf("GetApp = %v, want not found", err)
			}
			for _, left := range []string{appKey("t1", clientID), appTenantKey("t1", clientID)} {
				if hasKey(t, kv, "t1", left) {
					t.Errorf("%s is still there", left)
				}
			}
		})
	}
}

// TestDeleteTenant_RotationMeanwhile proves a rotation at any point of the
// deletion of a tenant leaves nothing that authenticates.
func TestDeleteTenant_RotationMeanwhile(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for name, key := range map[string]string{
		"legacy value": legacyAppKey(clientID),
		"record":       appKey("t1", clientID),
		"index entry":  appTenantKey("t1", clientID),
	} {
		for _, point := range []string{"before", "after"} {
			for _, copied := range []bool{false, true} {
				t.Run(name+"/"+point+map[bool]string{true: "/full copy"}[copied], func(t *testing.T) {
					kv := newMockKVStore()
					storage := NewBackendStorage(kv)
					createTenants(t, storage, "t1")
					secrets := []string{createSecretApp(t, storage, "t1", clientID)}
					if copied {
						secrets = append(secrets, putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID))
					}
					hooked := &keyHookKV{guardedStoreKV: guardedStore(t, kv), key: key}
					rotate := func() {
						app, err := NewAppManager(storage, nil).RotateSecretInTenant(ctx, "t1", clientID)
						if err == nil {
							secrets = append(secrets, app.ClientSecret)
						} else if !dberrors.IsNotFound(err) {
							t.Errorf("RotateSecretInTenant: %v", err)
						}
					}
					if point == "before" {
						hooked.before = rotate
					} else {
						hooked.after = rotate
					}
					if err := NewBackendStorage(hooked).DeleteTenant(ctx, "t1"); err != nil {
						t.Fatalf("DeleteTenant: %v", err)
					}
					requireNoAuth(t, storage, clientID, secrets...)
					if left := len(kv.(*mockKVStore).data); left != 0 {
						t.Errorf("%d keys are left, want none", left)
					}
				})
			}
		}
	}
}

// TestGetApp_FullCopyOfAnOlderBuild proves a full copy answers only while its
// tenant has its index entry and no record, and a deletion marker and an owner entry never do.
func TestGetApp_FullCopyOfAnOlderBuild(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	copied := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
	if !validByID(storage, clientID, copied) || !validInTenant(t, storage, "t1", clientID, copied) {
		t.Fatal("a full copy without a record does not authenticate")
	}

	recorded := putSecretApp(t, kv, "t1", appKey("t1", clientID), clientID)
	if !validByID(storage, clientID, recorded) || !validInTenant(t, storage, "t1", clientID, recorded) {
		t.Error("the record does not authenticate beside a full copy")
	}
	requireNoAuth(t, storage, clientID, copied)

	if err := kv.Delete(ctx, appKey("t1", clientID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := kv.Delete(ctx, appTenantKey("t1", clientID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	requireNoAuth(t, storage, clientID, copied)

	putRaw(t, kv, "t1", appKey("t1", clientID), []byte(`{"tenant_id":"t1","client_id":"portal-client","deleted":true}`))
	requireNoAuth(t, storage, clientID, copied, recorded)
	for name, read := range map[string]func() (*Application, error){
		"GetApp":         func() (*Application, error) { return storage.GetApp(ctx, clientID) },
		"GetAppByTenant": func() (*Application, error) { return storage.GetAppByTenant(ctx, "t1", clientID) },
	} {
		if app, err := read(); !dberrors.IsNotFound(err) {
			t.Errorf("%s over a deletion marker = %+v, %v, want not found", name, app, err)
		}
	}
	if err := storage.UpdateApp(ctx, &Application{ClientID: clientID, TenantID: "t1"}); !dberrors.IsNotFound(err) {
		t.Errorf("UpdateApp over a deletion marker = %v, want not found", err)
	}

	kv = newMockKVStore()
	storage = NewBackendStorage(kv)
	putRaw(t, kv, "t1", legacyAppKey(clientID), []byte(`{"tenant_id":"t1","client_id":"portal-client","owner_entry":true}`))
	if app, err := storage.GetApp(ctx, clientID); !dberrors.IsNotFound(err) {
		t.Errorf("GetApp over an owner entry without a record = %+v, %v, want not found", app, err)
	}
	if app, err := storage.GetAppByTenant(ctx, "t1", clientID); !dberrors.IsNotFound(err) {
		t.Errorf("GetAppByTenant over an owner entry without a record = %+v, %v, want not found", app, err)
	}
	if err := storage.DeleteAppByTenant(ctx, "t1", clientID); !dberrors.IsNotFound(err) {
		t.Errorf("DeleteAppByTenant over an owner entry without a record = %v, want not found", err)
	}
}

// TestGetApp_MarkerDoesNotFallBack proves a client ID whose tenant is being
// deleted from does not resolve to another tenant's application.
func TestGetApp_MarkerDoesNotFallBack(t *testing.T) {
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	secret := createSecretApp(t, storage, "t1", sharedClientID)
	putRaw(t, kv, "t2", appKey("t2", sharedClientID), []byte(`{"tenant_id":"t2","client_id":"app_t2_shared","deleted":true}`))
	if app, err := storage.GetApp(appTenantContext(context.Background(), "t1"), sharedClientID); !dberrors.IsNotFound(err) {
		t.Errorf("GetApp = %+v, %v, want not found", app, err)
	}
	if !validInTenant(t, storage, "t1", sharedClientID, secret) {
		t.Error("the application of t1 does not authenticate in its tenant")
	}
}

// TestCreateApp_ReplacesADeletionMarker proves a create takes the place of an
// unfinished delete, and that one that fails puts the marker back.
func TestCreateApp_ReplacesADeletionMarker(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	old := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
	unfinished := NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
	if err := unfinished.DeleteAppByTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
		t.Fatalf("DeleteAppByTenant = %v, want the store's fault", err)
	}

	_, digest := newSecret(t)
	app := &Application{ClientID: clientID, TenantID: "t1", ClientSecret: digest}
	broken := NewBackendStorage(&writeFaultKV{guardedStoreKV: guardedStore(t, kv), key: appTenantKey("t1", clientID)})
	if err := broken.CreateApp(ctx, app); !errors.Is(err, errWriteFault) {
		t.Fatalf("CreateApp = %v, want the store's fault", err)
	}
	requireNoAuth(t, storage, clientID, old)

	secret := createSecretApp(t, storage, "t1", clientID)
	if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t1", clientID, secret) {
		t.Error("the new application does not authenticate")
	}
	requireNoAuth(t, storage, clientID, old)
}

// TestDeleteApp_KeepsTheOwnerEntryOfANewRecord proves a delete that an equal
// create overtook leaves the new application resolvable by its client ID.
func TestDeleteApp_KeepsTheOwnerEntryOfANewRecord(t *testing.T) {
	const clientID = "portal-client"
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	createSecretApp(t, storage, "t1", clientID)
	var secret string
	hooked := NewBackendStorage(&keyHookKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID), before: func() {
		secret = createSecretApp(t, storage, "t1", clientID)
	}})
	if err := hooked.DeleteAppByTenant(context.Background(), "t1", clientID); err != nil {
		t.Fatalf("DeleteAppByTenant: %v", err)
	}
	if !validByID(storage, clientID, secret) {
		t.Error("the new application does not authenticate by client ID")
	}
}

// TestDeleteApp_TwoAtOnce proves a delete that another one overtakes at any of
// its steps ends well.
func TestDeleteApp_TwoAtOnce(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for _, key := range []string{appKey("t1", clientID), appTenantKey("t1", clientID), legacyAppKey(clientID)} {
		t.Run(key, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			createSecretApp(t, storage, "t1", clientID)
			hooked := NewBackendStorage(&keyHookKV{guardedStoreKV: guardedStore(t, kv), key: key, before: func() {
				// At the last step the client ID alone names nobody any more.
				if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
					t.Errorf("the overtaking delete: %v", err)
				}
			}})
			if err := hooked.DeleteApp(ctx, clientID); err != nil {
				t.Errorf("the overtaken delete: %v", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
		})
	}
}

// TestAppWrites_OwnerEntryOnly proves no write stores anything but the owner
// under the legacy key.
func TestAppWrites_OwnerEntryOnly(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	m := NewAppManager(storage, nil)
	requireEntry := func(after, clientID string) {
		t.Helper()
		var entry map[string]any
		if err := json.Unmarshal(kv.(*mockKVStore).data[legacyAppKey(clientID)], &entry); err != nil {
			t.Fatalf("after %s: %v", after, err)
		}
		if len(entry) != 3 || entry["tenant_id"] != "t1" || entry["client_id"] != clientID || entry["owner_entry"] != true {
			t.Errorf("after %s the legacy key holds %v, want the owner entry of t1", after, entry)
		}
	}
	// The create replaces the tenant's own full copy.
	putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
	createSecretApp(t, storage, "t1", clientID)
	requireEntry("create", clientID)
	if _, err := m.RotateSecretInTenant(ctx, "t1", clientID); err != nil {
		t.Fatalf("RotateSecretInTenant: %v", err)
	}
	requireEntry("rotation", clientID)
	if _, err := m.GrantScopes(ctx, "t1", clientID, []string{"files:read"}); err != nil {
		t.Fatalf("GrantScopes: %v", err)
	}
	requireEntry("grant", clientID)
	_, digest := newSecret(t)
	next := &Application{ClientID: clientID, TenantID: "t1", ClientSecret: digest}
	if ok, err := storage.ReplaceAppIf(ctx, "t1", clientID, func(*Application) bool { return true }, next); err != nil || !ok {
		t.Fatalf("ReplaceAppIf = %v, %v", ok, err)
	}
	requireEntry("conditional replace", clientID)

	// An owner entry of a tenant without the application is taken over, one of
	// a tenant that has it stays.
	putRaw(t, kv, "t2", legacyAppKey("left"), []byte(`{"tenant_id":"t2","client_id":"left","owner_entry":true}`))
	createSecretApp(t, storage, "t1", "left")
	requireEntry("create over a left entry", "left")
	createSecretApp(t, storage, "t2", clientID)
	requireEntry("create in t2", clientID)
}

// appEdits are the methods of AppManager that read, change and write one
// application.
func appEdits(clientID string) map[string]func(*AppManager) error {
	ctx := context.Background()
	name := "renamed"
	return map[string]func(*AppManager) error{
		"rename": func(m *AppManager) error {
			_, err := m.UpdateAppInTenant(ctx, "t1", clientID, UpdateAppOptions{Name: &name})
			return err
		},
		"rename by client ID": func(m *AppManager) error {
			_, err := m.UpdateApp(ctx, clientID, UpdateAppOptions{Name: &name})
			return err
		},
		"grant": func(m *AppManager) error {
			_, err := m.GrantScopes(ctx, "t1", clientID, []string{"files:read"})
			return err
		},
		"rotate": func(m *AppManager) error {
			_, err := m.RotateSecretInTenant(ctx, "t1", clientID)
			return err
		},
		"enroll again": func(m *AppManager) error {
			_, err := m.rotateAgentCredential(ctx, "t1", clientID, []string{"files:read"}, nil)
			return err
		},
	}
}

// TestAppEdits_KeepARotationMeanwhile proves an edit that read the application
// before a rotation and writes after it keeps both changes.
func TestAppEdits_KeepARotationMeanwhile(t *testing.T) {
	const clientID = "app_t1_edited"
	for _, name := range []string{"rename", "rename by client ID", "grant"} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			old := createSecretApp(t, storage, "t1", clientID)
			var rotated string
			hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID), hook: func() {
				app, err := NewAppManager(storage, nil).RotateSecretInTenant(context.Background(), "t1", clientID)
				if err != nil {
					t.Fatalf("RotateSecretInTenant: %v", err)
				}
				rotated = app.ClientSecret
			}}
			if err := appEdits(clientID)[name](NewAppManager(NewBackendStorage(hooked), nil)); err != nil {
				t.Fatalf("the edit: %v", err)
			}
			if !validInTenant(t, storage, "t1", clientID, rotated) {
				t.Error("the rotated secret does not authenticate")
			}
			if validInTenant(t, storage, "t1", clientID, old) {
				t.Error("the old secret authenticates again")
			}
			app, err := storage.GetAppByTenant(context.Background(), "t1", clientID)
			if err != nil {
				t.Fatalf("GetAppByTenant: %v", err)
			}
			if name == "grant" && len(app.Scopes) != 1 || name != "grant" && app.Name != "renamed" {
				t.Errorf("the edit is lost: %+v", app)
			}
		})
	}
}

// TestAppEdits_RotationKeepsARename proves a rotation, also that of an agent
// that enrolls again, keeps a rename that finished after it read, and shows
// beforeWrite the record it writes in every round.
func TestAppEdits_RotationKeepsARename(t *testing.T) {
	const clientID = "app_t1_edited"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	createSecretApp(t, storage, "t1", clientID)
	name := "renamed"
	hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID), hook: func() {
		if _, err := NewAppManager(storage, nil).UpdateAppInTenant(ctx, "t1", clientID, UpdateAppOptions{Name: &name}); err != nil {
			t.Errorf("UpdateAppInTenant: %v", err)
		}
	}}
	var shown []Application
	app, err := NewAppManager(NewBackendStorage(hooked), nil).rotateAgentCredential(ctx, "t1", clientID, []string{"files:read"},
		func(stored *Application) { shown = append(shown, *stored) })
	if err != nil {
		t.Fatalf("rotateAgentCredential: %v", err)
	}
	stored, err := storage.GetAppByTenant(ctx, "t1", clientID)
	if err != nil {
		t.Fatalf("GetAppByTenant: %v", err)
	}
	if stored.Name != name || app.Name != name {
		t.Errorf("the rename is lost: stored %q, returned %q", stored.Name, app.Name)
	}
	if !validInTenant(t, storage, "t1", clientID, app.ClientSecret) {
		t.Error("the returned secret does not authenticate")
	}
	if len(shown) != 2 {
		t.Fatalf("beforeWrite saw %d records, want one a round", len(shown))
	}
	last := shown[1]
	if last.Name != stored.Name || last.ClientSecret != stored.ClientSecret || !last.Updated.Equal(stored.Updated) {
		t.Errorf("beforeWrite saw %+v, stored is %+v", last, stored)
	}
	if shown[0].ClientSecret != last.ClientSecret {
		t.Error("the secret was generated again")
	}
}

// busyAppKV renames the application after every read of its record.
type busyAppKV struct {
	guardedStoreKV
	key   string
	reads int
}

func (k *busyAppKV) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := k.guardedStoreKV.Get(ctx, key)
	if err != nil || key != k.key {
		return data, err
	}
	k.reads++
	app, err := decodeApp("test", "", data)
	if err != nil {
		return nil, err
	}
	app.ResourcePrefix += "x"
	next, err := json.Marshal(app)
	if err != nil {
		return nil, err
	}
	return data, k.guardedStoreKV.Put(ctx, key, next)
}

// TestAppEdits_LosingEveryRoundIsAConflict proves an edit that never writes
// over the record it read says so and changes nothing.
func TestAppEdits_LosingEveryRoundIsAConflict(t *testing.T) {
	const clientID = "app_t1_edited"
	for name, edit := range appEdits(clientID) {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			secret := createSecretApp(t, storage, "t1", clientID)
			busy := &busyAppKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID)}
			err := edit(NewAppManager(NewBackendStorage(busy), nil))
			var coded *dberrors.QBError
			if !errors.As(err, &coded) || coded.Code != dberrors.ErrConflict {
				t.Errorf("the edit = %v, want a conflict", err)
			}
			if want := 2 * guardedAppRounds; busy.reads != want {
				t.Errorf("%d reads, want %d", busy.reads, want)
			}
			if !validInTenant(t, storage, "t1", clientID, secret) {
				t.Error("the secret does not authenticate any more")
			}
		})
	}
}

// TestAppEdits_GrantorIsAskedEveryRound proves the scopes of an update are
// checked again on the record a later round read.
func TestAppEdits_GrantorIsAskedEveryRound(t *testing.T) {
	const clientID = "app_tenant-1_edited"
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	createSecretApp(t, storage, "tenant-1", clientID)
	rbac := newGrantorRBAC()
	hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: appKey("tenant-1", clientID), hook: func() {
		if _, err := NewAppManager(storage, nil).RotateSecretInTenant(context.Background(), "tenant-1", clientID); err != nil {
			t.Errorf("RotateSecretInTenant: %v", err)
		}
	}}
	// The round that loses its write ends the caller's role.
	revoking := &replaceHookStorage{BackendStorage: NewBackendStorage(hooked), after: func() {
		rbac.permsByRole["reader"] = nil
	}}
	scopes := []string{"x:read"}
	mgr := NewAppManager(revoking, nil, WithGrantorPermissions(&fakePermissionResolver{client: rbac}))
	_, err := mgr.UpdateAppInTenant(grantorContext("reader"), "tenant-1", clientID, UpdateAppOptions{Scopes: &scopes})
	assertForbidden(t, err)
	assertAppUnchanged(t, NewAppManager(storage, nil), clientID, "", nil)
}

// replaceHookStorage runs after behind every conditional replace.
type replaceHookStorage struct {
	*BackendStorage
	after func()
}

func (s *replaceHookStorage) ReplaceAppIf(ctx context.Context, tenantID, clientID string, owned func(*Application) bool, next *Application) (bool, error) {
	won, err := s.BackendStorage.ReplaceAppIf(ctx, tenantID, clientID, owned, next)
	s.after()
	return won, err
}

// TestAppEdits_RecordDeletedMeanwhile proves an edit of an application that is
// deleted after it was read is not found and writes nothing.
func TestAppEdits_RecordDeletedMeanwhile(t *testing.T) {
	const clientID = "app_t1_edited"
	for name, edit := range appEdits(clientID) {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			createSecretApp(t, storage, "t1", clientID)
			hooked := &readHookKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID), hook: func() {
				if err := storage.DeleteAppByTenant(context.Background(), "t1", clientID); err != nil {
					t.Errorf("DeleteAppByTenant: %v", err)
				}
			}}
			if err := edit(NewAppManager(NewBackendStorage(hooked), nil)); !dberrors.IsNotFound(err) {
				t.Errorf("the edit = %v, want not found", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
		})
	}
}

// TestAppEdits_FullCopyOnlyIsNotFound proves an edit of an application that
// exists only as a full copy of an older build is not found and writes nothing:
// there is no record to replace, so no repeat could succeed.
func TestAppEdits_FullCopyOnlyIsNotFound(t *testing.T) {
	const clientID = "app_t1_edited"
	for name, edit := range appEdits(clientID) {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			secret := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
			before := maps.Clone(kv.(*mockKVStore).data)
			err := edit(NewAppManager(storage, nil))
			if !dberrors.IsNotFound(err) {
				t.Errorf("the edit = %v, want not found", err)
			}
			var conflict *AppUpdateConflictError
			if errors.As(err, &conflict) {
				t.Error("the edit asks for a repeat")
			}
			if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
				t.Error("the edit changed the store")
			}
			if !validInTenant(t, storage, "t1", clientID, secret) {
				t.Error("the full copy no longer authenticates")
			}
		})
	}
}
