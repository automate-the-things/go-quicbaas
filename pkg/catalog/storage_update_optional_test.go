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

package catalog

import (
	"context"
	"crypto/sha256"
	"testing"
)

// storageWithoutUpdate has only the methods of the Storage interface, as an
// implementation written before the KV storage's conditional update has.
type storageWithoutUpdate struct {
	Storage
}

var _ Storage = storageWithoutUpdate{}

// TestManagerUpdate_StorageWithoutConditionalUpdate: a Storage without
// UpdateEntry still satisfies the interface and passes ManagerConfig, and
// the manager's Update applies its updater through it (#3734).
func TestManagerUpdate_StorageWithoutConditionalUpdate(t *testing.T) {
	kv, err := NewKVStorage(NewMemoryKV())
	if err != nil {
		t.Fatal(err)
	}
	st := storageWithoutUpdate{Storage: kv}
	if _, ok := Storage(st).(entryUpdater); ok {
		t.Fatal("the test storage offers UpdateEntry")
	}
	mgr, err := NewCatalogManager(&ManagerConfig{Storage: st})
	if err != nil {
		t.Fatalf("NewCatalogManager() error = %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	ctx := context.Background()
	key := "tenant/tenant1/docs:a"
	sum := sha256.Sum256([]byte(key))
	entry := NewCatalogEntry(key, 1, sum[:])
	entry.PrimaryStore = StoreLocation{Store: "local", ObjectRef: "/data/a", Status: LocationStatusActive}
	entry.TenantID = "tenant1"
	if err := mgr.Put(ctx, entry); err != nil {
		t.Fatal(err)
	}
	before, err := mgr.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}

	if err := mgr.Update(ctx, key, func(e *CatalogEntry) error {
		e.PrimaryStore.ObjectRef = "/data/b"
		return nil
	}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	got, err := mgr.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.PrimaryStore.ObjectRef != "/data/b" || got.Version != before.Version+1 {
		t.Fatalf("after Update() = %q version %d; want /data/b version %d", got.PrimaryStore.ObjectRef, got.Version, before.Version+1)
	}
}

// TestManagerRemove: the manager returns the entry it removed and nil for a
// missing key, over the KV storage and over a Storage without RemoveEntry.
func TestManagerRemove(t *testing.T) {
	for _, name := range []string{"kv", "without-remove"} {
		t.Run(name, func(t *testing.T) {
			st, err := NewKVStorage(NewMemoryKV())
			if err != nil {
				t.Fatal(err)
			}
			if name == "without-remove" {
				st = storageWithoutUpdate{Storage: st}
			}
			if _, ok := st.(entryRemover); ok != (name == "kv") {
				t.Fatalf("storage offers RemoveEntry = %v", ok)
			}
			mgr, err := NewCatalogManager(&ManagerConfig{Storage: st})
			if err != nil {
				t.Fatalf("NewCatalogManager() error = %v", err)
			}
			remover := mgr.(EntryRemover)

			ctx := context.Background()
			key := "tenant/tenant1/docs:a"
			sum := sha256.Sum256([]byte(key))
			entry := NewCatalogEntry(key, 1, sum[:])
			entry.PrimaryStore = StoreLocation{Store: "local", ObjectRef: "/data/a", Status: LocationStatusActive}
			entry.TenantID = "tenant1"
			if err := mgr.Put(ctx, entry); err != nil {
				t.Fatal(err)
			}
			removed, err := remover.Remove(ctx, key)
			if err != nil || removed == nil || removed.PrimaryStore.ObjectRef != "/data/a" {
				t.Fatalf("Remove() = %+v, %v, want the stored entry", removed, err)
			}
			if _, err := mgr.Get(ctx, key); !IsNotFound(err) {
				t.Fatalf("Get() after Remove() error = %v, want not found", err)
			}
			if removed, err = remover.Remove(ctx, key); err != nil || removed != nil {
				t.Fatalf("Remove(missing) = %+v, %v, want nil, nil", removed, err)
			}
			if _, err := remover.Remove(ctx, ""); err == nil {
				t.Fatal("Remove() accepted an empty key")
			}
			if err := mgr.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := remover.Remove(ctx, key); err == nil {
				t.Fatal("Remove() on a closed manager succeeded")
			}
		})
	}
}
