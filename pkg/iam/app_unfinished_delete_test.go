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
	"errors"
	"maps"
	"testing"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// TestDeleteApp_BareIDStaysWithTheUnfinishedDelete proves a client ID that
// names no tenant belongs to the tenant whose delete did not finish: another
// tenant cannot take it until the delete is repeated, so the repeat cannot
// reach the application of that tenant.
func TestDeleteApp_BareIDStaysWithTheUnfinishedDelete(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for step, broken := range map[string]func(guardedStoreKV) interfaces.KVStore{
		"legacy marker written": func(kv guardedStoreKV) interfaces.KVStore {
			return &writeFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
		"record marker removed": func(kv guardedStoreKV) interfaces.KVStore {
			return &deleteFaultKV{guardedStoreKV: kv, key: appKey("t1", clientID)}
		},
		"legacy marker removed": func(kv guardedStoreKV) interfaces.KVStore {
			return &deleteFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
	} {
		t.Run(step, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			old := createSecretApp(t, storage, "t1", clientID)
			log := &captureLogger{}
			err := NewBackendStorage(broken(guardedStore(t, kv)), WithStorageLogger(log)).DeleteApp(ctx, clientID)
			if step != "legacy marker written" {
				// The store may have removed the marker, so nothing asks for a repeat.
				if err != nil || log.find("t1", clientID) == "" {
					t.Fatalf("the broken delete = %v, want success and a log line", err)
				}
			} else if err == nil {
				t.Fatal("the broken delete returned no error")
			}
			requireNoAuth(t, storage, clientID, old)
			if !hasKey(t, kv, "t1", appTenantKey("t1", clientID)) {
				t.Error("the index entry went before the delete finished")
			}

			_, digest := newSecret(t)
			requireCode(t, storage.CreateApp(ctx, &Application{ClientID: clientID, TenantID: "t2", ClientSecret: digest}), dberrors.ErrConflict)
			for _, key := range []string{appKey("t2", clientID), appTenantKey("t2", clientID)} {
				if hasKey(t, kv, "t2", key) {
					t.Errorf("%s is left of the refused create", key)
				}
			}

			if err := storage.DeleteApp(ctx, clientID); err != nil {
				t.Fatalf("the repeated delete: %v", err)
			}
			if left := len(kv.(*mockKVStore).data); left != 0 {
				t.Errorf("%d keys are left, want none", left)
			}
			secret := createSecretApp(t, storage, "t2", clientID)
			if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t2", clientID, secret) {
				t.Error("the application of t2 does not authenticate")
			}
			requireNoAuth(t, storage, clientID, old)
		})
	}
}

// TestDeleteApp_LeftIndexEntryIsLogged proves a delete by client ID alone is
// done when only the index entry stays: it succeeds and tells the operator,
// because a repeat could reach another tenant's application. The delete in the
// tenant reports the fault and its repeat removes the entry.
func TestDeleteApp_LeftIndexEntryIsLogged(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	old := createSecretApp(t, storage, "t1", clientID)
	log := &captureLogger{}
	broken := NewBackendStorage(
		&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: appTenantKey("t1", clientID)}, WithStorageLogger(log))
	if err := broken.DeleteApp(ctx, clientID); err != nil {
		t.Fatalf("DeleteApp: %v", err)
	}
	if log.find("t1", clientID) == "" {
		t.Error("the left index entry is not in the log")
	}

	secret := createSecretApp(t, storage, "t2", clientID)
	if err := broken.DeleteAppByTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
		t.Errorf("DeleteAppByTenant = %v, want the store's fault", err)
	}
	if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
		t.Errorf("the repeated delete: %v", err)
	}
	if hasKey(t, kv, "t1", appTenantKey("t1", clientID)) {
		t.Error("the index entry is still there")
	}
	requireNoAuth(t, storage, clientID, old)
	if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t2", clientID, secret) {
		t.Error("the application of t2 no longer authenticates")
	}
}

// lostAnswerKV commits the first guarded delete of key and fails it, or, when
// answers is set, acknowledges it. Without a cancel it then fails every call on
// key until heal; with one it ends the caller's context at that moment and
// stays healthy. Like a store behind a network, it serves no call whose context
// has ended.
type lostAnswerKV struct {
	guardedStoreKV
	key     string
	cancel  context.CancelFunc
	answers bool
	lost    bool
	healed  bool
}

func (k *lostAnswerKV) heal() { k.healed = true }

func (k *lostAnswerKV) fault(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key == k.key && k.lost && !k.healed && k.cancel == nil {
		return errDeleteFault
	}
	return nil
}

func (k *lostAnswerKV) Get(ctx context.Context, key string) ([]byte, error) {
	if err := k.fault(ctx, key); err != nil {
		return nil, err
	}
	return k.guardedStoreKV.Get(ctx, key)
}

func (k *lostAnswerKV) Put(ctx context.Context, key string, value []byte) error {
	if err := k.fault(ctx, key); err != nil {
		return err
	}
	return k.guardedStoreKV.Put(ctx, key, value)
}

func (k *lostAnswerKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := k.fault(ctx, key); err != nil {
		return false, err
	}
	return k.guardedStoreKV.PutIfAbsent(ctx, key, value)
}

func (k *lostAnswerKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := k.fault(ctx, key); err != nil {
		return false, err
	}
	return k.guardedStoreKV.CompareAndSwap(ctx, key, expected, next)
}

func (k *lostAnswerKV) Delete(ctx context.Context, key string) error {
	if err := k.fault(ctx, key); err != nil {
		return err
	}
	return k.guardedStoreKV.Delete(ctx, key)
}

func (k *lostAnswerKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if err := k.fault(ctx, key); err != nil {
		return false, err
	}
	won, err := k.guardedStoreKV.CompareAndDelete(ctx, key, expected)
	if err != nil || key != k.key || k.lost {
		return won, err
	}
	k.lost = true
	if k.cancel != nil {
		k.cancel()
		return false, ctx.Err()
	}
	if k.answers {
		return won, nil
	}
	return false, errDeleteFault
}

// TestDeleteApp_LostAnswerDoesNotAskForARepeat proves a delete by client ID
// alone succeeds when the store removed the marker under the legacy key but
// its answer was lost: another tenant can hold the client ID by then, so a
// repeat would delete the application of that tenant.
func TestDeleteApp_LostAnswerDoesNotAskForARepeat(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()

	t.Run("the store fails", func(t *testing.T) {
		kv := newMockKVStore()
		storage := NewBackendStorage(kv)
		old := createSecretApp(t, storage, "t1", clientID)
		log := &captureLogger{}
		faulty := &lostAnswerKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)}
		broken := NewBackendStorage(faulty, WithStorageLogger(log))
		if err := broken.DeleteApp(ctx, clientID); err != nil {
			t.Fatalf("DeleteApp: %v", err)
		}
		if !faulty.lost || hasKey(t, kv, "t1", legacyAppKey(clientID)) {
			t.Fatal("the store did not remove the marker, so this proves nothing")
		}
		if log.find("t1", clientID) == "" {
			t.Error("the left entry is not in the log")
		}

		secret := createSecretApp(t, storage, "t2", clientID)
		requireT2 := func() {
			t.Helper()
			if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t2", clientID, secret) {
				t.Error("the application of t2 does not authenticate")
			}
			requireNoAuth(t, storage, clientID, old)
		}
		requireT2()
		if err := broken.DeleteAppByTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
			t.Errorf("DeleteAppByTenant = %v, want the store's fault", err)
		}
		faulty.heal()
		if err := broken.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
			t.Errorf("the repeated delete: %v", err)
		}
		if hasKey(t, kv, "t1", appTenantKey("t1", clientID)) {
			t.Error("the index entry of t1 is still there")
		}
		requireT2()
	})

	t.Run("the caller leaves", func(t *testing.T) {
		kv := newMockKVStore()
		createSecretApp(t, NewBackendStorage(kv), "t1", clientID)
		callCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		leaving := &lostAnswerKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID), cancel: cancel}
		if err := NewBackendStorage(leaving).DeleteApp(callCtx, clientID); err != nil {
			t.Errorf("DeleteApp: %v", err)
		}
		if callCtx.Err() == nil {
			t.Fatal("the caller did not leave, so this proves nothing")
		}
		if left := len(kv.(*mockKVStore).data); left != 0 {
			t.Errorf("%d keys are left, want none", left)
		}
	})
}

// TestDeleteApp_LostAnswerLeavesTheOtherTenant proves a delete by client ID
// alone asks for no repeat once the marker of the record may be gone: two
// tenants hold the client ID, the legacy key names the other one, and a repeat
// would find that application.
func TestDeleteApp_LostAnswerLeavesTheOtherTenant(t *testing.T) {
	for name, tt := range map[string]struct {
		ctx                      context.Context
		clientID, deleted, other string
		answers                  bool
	}{
		"tenant of the client ID":               {context.Background(), "app_t1_shared", "t1", "t2", false},
		"tenant of the context":                 {appTenantContext(context.Background(), "t2"), "portal-client", "t2", "t1", false},
		"tenant of the client ID/the next read": {context.Background(), "app_t1_shared", "t1", "t2", true},
		"tenant of the context/the next read":   {appTenantContext(context.Background(), "t2"), "portal-client", "t2", "t1", true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			kept := createSecretApp(t, storage, tt.other, tt.clientID)
			old := createSecretApp(t, storage, tt.deleted, tt.clientID)
			if got := legacyOwner(t, kv, tt.other, tt.clientID); got != tt.other {
				t.Fatalf("the legacy key names %q, want %q", got, tt.other)
			}
			requireOnlyTheOther := func() {
				t.Helper()
				if !validInTenant(t, storage, tt.other, tt.clientID, kept) {
					t.Errorf("the application of %s no longer authenticates", tt.other)
				}
				if validInTenant(t, storage, tt.deleted, tt.clientID, old) || validByID(storage, tt.clientID, old) {
					t.Errorf("the application of %s still authenticates", tt.deleted)
				}
			}

			log := &captureLogger{}
			faulty := &lostAnswerKV{guardedStoreKV: guardedStore(t, kv), key: appKey(tt.deleted, tt.clientID), answers: tt.answers}
			broken := NewBackendStorage(faulty, WithStorageLogger(log))
			if err := broken.DeleteApp(tt.ctx, tt.clientID); err != nil {
				t.Errorf("DeleteApp: %v", err)
			}
			if !faulty.lost || hasKey(t, kv, tt.deleted, faulty.key) {
				t.Fatal("the store did not remove the marker, so this proves nothing")
			}
			if log.find(tt.deleted, tt.clientID) == "" {
				t.Error("the left entry is not in the log")
			}
			requireOnlyTheOther()

			if err := broken.DeleteAppByTenant(ctx, tt.deleted, tt.clientID); !errors.Is(err, errDeleteFault) {
				t.Errorf("DeleteAppByTenant = %v, want the store's fault", err)
			}
			faulty.heal()
			if err := broken.DeleteAppByTenant(ctx, tt.deleted, tt.clientID); err != nil {
				t.Errorf("the repeated delete: %v", err)
			}
			if hasKey(t, kv, tt.deleted, appTenantKey(tt.deleted, tt.clientID)) {
				t.Errorf("the index entry of %s is still there", tt.deleted)
			}
			requireOnlyTheOther()
		})
	}
}

// TestDeleteApp_OwnerEntryFaultIsLogged proves a delete by client ID alone
// succeeds when an equal application was created meanwhile and its owner entry
// cannot be written: a repeat would delete the new application.
func TestDeleteApp_OwnerEntryFaultIsLogged(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for name, del := range map[string]func(*BackendStorage) error{
		"by client ID":  func(s *BackendStorage) error { return s.DeleteApp(ctx, clientID) },
		"in the tenant": func(s *BackendStorage) error { return s.DeleteAppByTenant(ctx, "t1", clientID) },
	} {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			old := createSecretApp(t, storage, "t1", clientID)
			var secret string
			faulty := &lostAnswerKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)}
			hooked := &keyHookKV{guardedStoreKV: faulty, key: appKey("t1", clientID)}
			// The first write of the record's key puts the marker there, the
			// second one removes it.
			hooked.after = func() {
				hooked.after = func() {
					secret = createSecretApp(t, storage, "t1", clientID)
					faulty.lost = true
				}
			}
			log := &captureLogger{}
			err := del(NewBackendStorage(hooked, WithStorageLogger(log)))
			if secret == "" {
				t.Fatal("the create did not run, so this proves nothing")
			}
			if name == "in the tenant" {
				if !errors.Is(err, errDeleteFault) {
					t.Errorf("the delete = %v, want the store's fault", err)
				}
			} else if err != nil || log.find("t1", clientID) == "" {
				t.Errorf("the delete = %v, want success and a log line", err)
			}
			if !validInTenant(t, storage, "t1", clientID, secret) {
				t.Error("the new application does not authenticate")
			}
			requireNoAuth(t, storage, clientID, old)
		})
	}
}

// TestDeleteAppIf_FinishesAnUnfinishedDelete proves the conditional delete
// finishes a delete of which only the marker under the legacy key is left, in
// its own tenant only.
func TestDeleteAppIf_FinishesAnUnfinishedDelete(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	createSecretApp(t, storage, "t1", clientID)
	broken := NewBackendStorage(&deleteFaultKV{guardedStoreKV: guardedStore(t, kv), key: legacyAppKey(clientID)})
	if err := broken.DeleteAppByTenant(ctx, "t1", clientID); !errors.Is(err, errDeleteFault) {
		t.Fatalf("DeleteAppByTenant = %v, want the store's fault", err)
	}
	owned := func(*Application) bool { return true }
	if won, err := storage.DeleteAppIf(ctx, "t2", clientID, owned); won || err != nil {
		t.Errorf("DeleteAppIf in t2 = %v, %v, want nothing deleted", won, err)
	}
	if !hasKey(t, kv, "t1", legacyAppKey(clientID)) {
		t.Error("the marker of t1 went with a delete in t2")
	}
	if won, err := storage.DeleteAppIf(ctx, "t1", clientID, owned); !won || err != nil {
		t.Errorf("DeleteAppIf in t1 = %v, %v, want the delete finished", won, err)
	}
	if left := len(kv.(*mockKVStore).data); left != 0 {
		t.Errorf("%d keys are left, want none", left)
	}
}

// TestDeleteTenant_FinishesAnUnfinishedAppDelete proves the deletion of a
// tenant still finds an application whose own delete failed at the value under
// the legacy key.
func TestDeleteTenant_FinishesAnUnfinishedAppDelete(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for step, broken := range map[string]func(guardedStoreKV) interfaces.KVStore{
		"marker written": func(kv guardedStoreKV) interfaces.KVStore {
			return &writeFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
		"marker removed": func(kv guardedStoreKV) interfaces.KVStore {
			return &deleteFaultKV{guardedStoreKV: kv, key: legacyAppKey(clientID)}
		},
	} {
		for _, copied := range []bool{false, true} {
			t.Run(step+map[bool]string{true: "/full copy"}[copied], func(t *testing.T) {
				kv := newMockKVStore()
				storage := NewBackendStorage(kv)
				createTenants(t, storage, "t1")
				createSecretApp(t, storage, "t1", clientID)
				if copied {
					putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
				}
				if err := NewBackendStorage(broken(guardedStore(t, kv))).DeleteAppByTenant(ctx, "t1", clientID); err == nil {
					t.Fatal("the broken delete returned no error")
				}
				if err := storage.DeleteTenant(ctx, "t1"); err != nil {
					t.Fatalf("DeleteTenant: %v", err)
				}
				if left := len(kv.(*mockKVStore).data); left != 0 {
					t.Errorf("%d keys are left, want none", left)
				}
			})
		}
	}
}

// TestDeleteTenant_OlderNodeWritesTheCopyBack proves a full copy that a node
// of an older build writes back at any point of the deletion of its tenant
// does not authenticate, and does not keep the client ID from another tenant.
func TestDeleteTenant_OlderNodeWritesTheCopyBack(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for name, key := range map[string]string{
		"legacy value": legacyAppKey(clientID),
		"record":       appKey("t1", clientID),
		"index entry":  appTenantKey("t1", clientID),
	} {
		t.Run("after the "+name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			createTenants(t, storage, "t1")
			createSecretApp(t, storage, "t1", clientID)
			rotated, digest := newSecret(t)
			hooked := &keyHookKV{guardedStoreKV: guardedStore(t, kv), key: key, after: func() {
				putApp(t, kv, "t1", legacyAppKey(clientID), &Application{ClientID: clientID, TenantID: "t1", ClientSecret: digest})
			}}
			if err := NewBackendStorage(hooked).DeleteTenant(ctx, "t1"); err != nil {
				t.Fatalf("DeleteTenant: %v", err)
			}
			if !hasKey(t, kv, "t1", legacyAppKey(clientID)) {
				t.Fatal("the copy of the older node is not there, so this proves nothing")
			}
			requireNoAuth(t, storage, clientID, rotated)
			if app, err := storage.GetApp(ctx, clientID); !dberrors.IsNotFound(err) {
				t.Errorf("GetApp = %+v, %v, want not found", app, err)
			}

			secret := createSecretApp(t, storage, "t2", clientID)
			if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t2", clientID, secret) {
				t.Error("the application of t2 does not authenticate")
			}
			requireNoAuth(t, storage, clientID, rotated)
		})
	}
}

// TestGetApp_FullCopyDeletedMeanwhile proves a check by client ID alone does
// not accept a secret from a copy it read before a delete completed.
func TestGetApp_FullCopyDeletedMeanwhile(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	for name, key := range map[string]string{
		"copy":        legacyAppKey(clientID),
		"record":      appKey("t1", clientID),
		"index entry": appTenantKey("t1", clientID),
	} {
		t.Run("after the read of the "+name, func(t *testing.T) {
			for _, check := range []struct {
				name string
				run  func(*testing.T, *BackendStorage, string)
			}{
				{"lookup", func(t *testing.T, s *BackendStorage, _ string) {
					if app, err := s.GetApp(ctx, clientID); !dberrors.IsNotFound(err) {
						t.Errorf("GetApp = %+v, %v, want not found", app, err)
					}
				}},
				{"secret", func(t *testing.T, s *BackendStorage, secret string) {
					if validByID(s, clientID, secret) {
						t.Error("the secret of the deleted application authenticates")
					}
				}},
			} {
				t.Run(check.name, func(t *testing.T) {
					kv := newMockKVStore()
					storage := NewBackendStorage(kv)
					secret := putSecretApp(t, kv, "t1", legacyAppKey(clientID), clientID)
					hooked := &anyReadHookKV{guardedStoreKV: guardedStore(t, kv), key: key, hook: func() {
						if err := storage.DeleteAppByTenant(ctx, "t1", clientID); err != nil {
							t.Errorf("DeleteAppByTenant: %v", err)
						}
					}}
					check.run(t, NewBackendStorage(hooked), secret)
					if hooked.hook != nil {
						t.Error("the delete did not run, so this proves nothing")
					}
				})
			}
		})
	}
}

// anyReadHookKV runs hook once, right after the first Get or Exists of key
// returned.
type anyReadHookKV struct {
	guardedStoreKV
	key  string
	hook func()
}

func (k *anyReadHookKV) ran(key string) {
	if key != k.key || k.hook == nil {
		return
	}
	hook := k.hook
	k.hook = nil
	hook()
}

func (k *anyReadHookKV) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := k.guardedStoreKV.Get(ctx, key)
	k.ran(key)
	return data, err
}

func (k *anyReadHookKV) Exists(ctx context.Context, key string) (bool, error) {
	there, err := k.guardedStoreKV.Exists(ctx, key)
	k.ran(key)
	return there, err
}

// TestCreateApp_OwnerReadFaultIsAnError proves a create that could not read
// whose the client ID is fails and leaves nothing, and a repeat makes an
// application that the client ID alone finds.
func TestCreateApp_OwnerReadFaultIsAnError(t *testing.T) {
	const clientID = "portal-client"
	ctx := context.Background()
	kv := newMockKVStore()
	storage := NewBackendStorage(kv)
	entry := []byte(`{"tenant_id":"t1","client_id":"portal-client","owner_entry":true}`)
	putRaw(t, kv, "t1", legacyAppKey(clientID), entry)

	broken := NewBackendStorage(&scopedFaultKV{guardedStoreKV: guardedStore(t, kv), key: appKey("t1", clientID)})
	_, digest := newSecret(t)
	err := broken.CreateApp(ctx, &Application{ClientID: clientID, TenantID: "t2", ClientSecret: digest})
	requireCode(t, err, dberrors.ErrInternal)
	for _, key := range []string{appKey("t2", clientID), appTenantKey("t2", clientID)} {
		if hasKey(t, kv, "t2", key) {
			t.Errorf("%s is left of the failed create", key)
		}
	}

	secret := createSecretApp(t, storage, "t2", clientID)
	if !validByID(storage, clientID, secret) || !validInTenant(t, storage, "t2", clientID, secret) {
		t.Error("the application of the repeated create does not authenticate")
	}
}

// TestAppEdits_RefuseAStorageWithoutConditionalWrites proves an edit is
// refused, and the record stays, on a storage that cannot make the write
// depend on what was read: a plain write could bring back a rotated secret.
func TestAppEdits_RefuseAStorageWithoutConditionalWrites(t *testing.T) {
	const clientID = "portal-client"
	edits := appEdits(clientID)
	edits["rotate"] = func(m *AppManager) error {
		_, err := m.RotateSecretInTenant(context.Background(), "t1", clientID)
		return err
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			kv := newMockKVStore()
			storage := NewBackendStorage(kv)
			secret := createSecretApp(t, storage, "t1", clientID)
			before := maps.Clone(kv.(*mockKVStore).data)
			var refusal *guardedDeleteUnsupportedError
			if err := edit(NewAppManager(struct{ AppStorage }{storage}, nil)); !errors.As(err, &refusal) {
				t.Errorf("the edit = %v, want a refusal", err)
			}
			if !maps.EqualFunc(before, kv.(*mockKVStore).data, bytes.Equal) {
				t.Error("the refused edit changed the store")
			}
			if !validInTenant(t, storage, "t1", clientID, secret) {
				t.Error("the secret no longer authenticates")
			}
		})
	}
}
