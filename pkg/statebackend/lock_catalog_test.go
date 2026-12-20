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
	"net/http"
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

// loseGuard clears the write guard of tenant1/s, as another node does once
// it is past its expiry.
func loseGuard(t *testing.T, store LockStore) {
	t.Helper()
	bg := context.Background()
	key := guardKey("tenant1", "s")
	record, err := store.Get(bg, key)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CompareAndDelete(bg, key, record); err != nil || !ok {
		t.Fatalf("clear the guard: %v, %v", ok, err)
	}
}

// TestLock_AcquireAfterGuardLossChangesNothing: a LOCK whose write guard is
// lost before its lock record is stored stores nothing: the guard's record
// is a condition of the lock transition's own transaction (#3734).
func TestLock_AcquireAfterGuardLossChangesNothing(t *testing.T) {
	store, err := NewCatalogLockStore(catalog.NewMemoryKV())
	if err != nil {
		t.Fatal(err)
	}
	l := newLocker(store)
	err = l.serialize(context.Background(), "tenant1", "s", func(ctx context.Context) error {
		loseGuard(t, store)
		return l.acquire(ctx, "tenant1", "s", &LockInfo{ID: "late"})
	})
	if !errors.Is(err, catalog.ErrCommitExpectationFailed) {
		t.Fatalf("LOCK after the guard was lost = %v, want ErrCommitExpectationFailed", err)
	}
	if held, _, err := l.holder(context.Background(), "tenant1", "s"); err != nil || held != nil {
		t.Fatalf("holder after a LOCK whose guard was lost = %+v, %v; want none", held, err)
	}
}

// TestLock_ReleaseAfterGuardLossChangesNothing: an UNLOCK whose write guard
// is lost before its lock record is removed removes nothing (#3734).
func TestLock_ReleaseAfterGuardLossChangesNothing(t *testing.T) {
	store, err := NewCatalogLockStore(catalog.NewMemoryKV())
	if err != nil {
		t.Fatal(err)
	}
	l := newLocker(store)
	if err := l.acquire(context.Background(), "tenant1", "s", &LockInfo{ID: "holder"}); err != nil {
		t.Fatal(err)
	}
	relErr := l.serialize(context.Background(), "tenant1", "s", func(ctx context.Context) error {
		loseGuard(t, store)
		return l.release(ctx, "tenant1", "s", "holder")
	})
	if !errors.Is(relErr, catalog.ErrCommitExpectationFailed) {
		t.Fatalf("UNLOCK after the guard was lost = %v, want ErrCommitExpectationFailed", relErr)
	}
	if got := statusOf(relErr); got != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", got)
	}
	held, _, err := l.holder(context.Background(), "tenant1", "s")
	if err != nil || held == nil || held.ID != "holder" {
		t.Fatalf("holder after an UNLOCK whose guard was lost = %+v, %v; want holder", held, err)
	}
}
