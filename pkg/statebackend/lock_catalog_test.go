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

package statebackend

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestLock_GuardRecordConditionsTheCatalogCommit: with the lock store kept
// in the catalog's KV, a catalog write made under the write guard commits
// while the guard stands, and commits nothing once the guard's record is
// gone, though no fence runs in between: the record is a condition of the
// write's own transaction (#3766).
func TestLock_GuardRecordConditionsTheCatalogCommit(t *testing.T) {
	kv := catalog.NewMemoryKV()
	store, err := NewCatalogLockStore(kv)
	if err != nil {
		t.Fatal(err)
	}
	st, err := catalog.NewKVStorage(kv)
	if err != nil {
		t.Fatal(err)
	}
	entry := func(ref string) *catalog.CatalogEntry {
		sum := sha256.Sum256([]byte(ref))
		e := catalog.NewCatalogEntry("ns:state", 1, sum[:])
		e.PrimaryStore = catalog.StoreLocation{Store: "local", ObjectRef: ref, Status: catalog.LocationStatusActive}
		return e
	}

	l := newLocker(store)
	err = l.serialize(context.Background(), "tenant1", "s", func(ctx context.Context) error {
		if err := st.PutEntry(ctx, entry("held")); err != nil {
			t.Fatalf("write under a standing guard: %v", err)
		}
		key := guardKey("tenant1", "s")
		record, err := store.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := store.CompareAndDelete(ctx, key, record); err != nil || !ok {
			t.Fatalf("clear the guard: %v, %v", ok, err)
		}
		if _, err := store.Get(ctx, key); !service.IsNotFound(err) {
			t.Fatalf("Get of a cleared guard = %v, want not found", err)
		}
		return st.PutEntry(ctx, entry("lost"))
	})
	if !errors.Is(err, catalog.ErrCommitExpectationFailed) {
		t.Fatalf("write after the guard was lost = %v, want ErrCommitExpectationFailed", err)
	}
	got, err := st.GetEntry(context.Background(), "ns:state")
	if err != nil {
		t.Fatal(err)
	}
	if got.PrimaryStore.ObjectRef != "held" {
		t.Fatalf("stored object = %q, want the write made under the guard", got.PrimaryStore.ObjectRef)
	}
}

// TestCatalogLockStore_RefusesCatalogKeys: the lock store cannot touch the
// catalog's own records.
func TestCatalogLockStore_RefusesCatalogKeys(t *testing.T) {
	store, err := NewCatalogLockStore(catalog.NewMemoryKV())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{catalog.PrefixCatalog + "ns:a", catalog.PrefixIndex + "x", catalog.PrefixPendingDeletion + "y"} {
		if _, err := store.PutIfAbsent(context.Background(), key, []byte("v")); err == nil {
			t.Fatalf("PutIfAbsent(%q) succeeded on a catalog key", key)
		}
	}
}
