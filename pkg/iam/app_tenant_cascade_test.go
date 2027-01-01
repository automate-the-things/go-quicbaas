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
