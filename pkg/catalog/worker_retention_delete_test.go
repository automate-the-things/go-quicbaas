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
	"errors"
	"fmt"
	"testing"
)

// retentionDeleteStore is the store createTestEntry places its object on.
const retentionDeleteStore = "s3-primary"

// newRetentionDeleteManager returns a catalog manager over kv.
func newRetentionDeleteManager(t *testing.T, kv KV) CatalogManager {
	t.Helper()
	storage, err := NewKVStorage(kv)
	if err != nil {
		t.Fatalf("NewKVStorage: %v", err)
	}
	m, err := NewCatalogManager(&ManagerConfig{Storage: storage, Logger: &mockLogger{}})
	if err != nil {
		t.Fatalf("NewCatalogManager: %v", err)
	}
	return m
}

// newScanTestWorker returns a retention worker that is running without any
// goroutine, so that a scan runs only when the test calls it.
func newScanTestWorker(t *testing.T, cat CatalogManager, backends BackendManager) *RetentionWorker {
	t.Helper()
	w, err := NewRetentionWorker(cat, backends, retentionTestWorkerConfig(), &mockLogger{})
	if err != nil {
		t.Fatalf("NewRetentionWorker: %v", err)
	}
	if err := w.StartBase(context.Background()); err != nil {
		t.Fatalf("StartBase: %v", err)
	}
	t.Cleanup(func() {
		if err := w.Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return w
}

// putExpiredEntry stores an entry under key whose retention has ended.
func putExpiredEntry(t *testing.T, cat CatalogManager, key string) *CatalogEntry {
	t.Helper()
	entry := createTestEntry(key)
	entry.RetentionPolicy = &RetentionPolicy{Enabled: true, DeleteAfter: 1}
	if err := cat.Put(context.Background(), entry); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
	return entry
}

// requirePendingDeletions returns the recorded pending deletions, of which
// there must be want.
func requirePendingDeletions(t *testing.T, cat CatalogManager, want int) []PendingDeletion {
	t.Helper()
	pdm, ok := cat.(PendingDeletionManager)
	if !ok {
		t.Fatal("the catalog manager is not a PendingDeletionManager")
	}
	pending, err := pdm.PendingDeletions(context.Background(), 2000)
	if err != nil {
		t.Fatalf("PendingDeletions: %v", err)
	}
	if len(pending) != want {
		t.Fatalf("%d pending deletions are recorded, want %d", len(pending), want)
	}
	return pending
}

// requireEntryGone fails the test when an entry is stored under key.
func requireEntryGone(t *testing.T, cat CatalogManager, key string) {
	t.Helper()
	if _, err := cat.Get(context.Background(), key); !IsNotFound(err) {
		t.Fatalf("Get %s = %v, want not found: the expired entry is still stored", key, err)
	}
}

// requireBlob fails the test unless store holds ref exactly when want is set.
func requireBlob(t *testing.T, store *mockStorage, ref string, want bool) {
	t.Helper()
	got, err := store.Exists(context.Background(), ref)
	if err != nil {
		t.Fatalf("Exists %s: %v", ref, err)
	}
	if got != want {
		t.Fatalf("blob %s exists = %v, want %v", ref, got, want)
	}
}

// TestRetentionWorker_OverwriteDuringDeletionIsKept: another node replaces an
// expired object just before its removal commits. The replacement has no
// retention policy, so it and its data are kept, and nothing is recorded for
// deletion (#4196).
func TestRetentionWorker_OverwriteDuringDeletionIsKept(t *testing.T) {
	ctx := context.Background()
	base := NewMemoryKV()
	hooked := &applyHookKV{KV: base}
	nodeA, nodeB := newRetentionDeleteManager(t, hooked), newRetentionDeleteManager(t, base)

	const key = "ns1:retention/overwritten"
	store := newMockStorage()
	backends := newMockBackendManager()
	backends.addBackend(retentionDeleteStore, store)
	expired := putExpiredEntry(t, nodeA, key)
	store.putRaw(expired.PrimaryStore.ObjectRef, []byte("v1"))

	replacement := createTestEntry(key)
	replacement.PrimaryStore.ObjectRef = "bucket/path/replacement"
	hooked.hook = func() {
		store.putRaw(replacement.PrimaryStore.ObjectRef, []byte("v2"))
		if err := nodeB.Put(ctx, replacement); err != nil {
			t.Errorf("overwrite on the other manager: %v", err)
		}
	}
	newScanTestWorker(t, nodeA, backends).scanForExpiredEntries()

	if hooked.hook != nil {
		t.Fatal("the scan committed nothing: the overwrite did not run")
	}
	cur, err := nodeB.Get(ctx, key)
	if err != nil {
		t.Fatalf("the replacement was deleted: %v", err)
	}
	if cur.PrimaryStore.ObjectRef != replacement.PrimaryStore.ObjectRef {
		t.Fatalf("object reference = %q, want %q", cur.PrimaryStore.ObjectRef, replacement.PrimaryStore.ObjectRef)
	}
	requireBlob(t, store, replacement.PrimaryStore.ObjectRef, true)
	requirePendingDeletions(t, nodeB, 0)
}

// TestRetentionWorker_FailedBlobDeletionIsFinishedLater: the store refuses the
// deletion. The object is removed from the catalog, its data stays on record,
// and the next scan deletes it (#4196).
func TestRetentionWorker_FailedBlobDeletionIsFinishedLater(t *testing.T) {
	cat := newRetentionDeleteManager(t, NewMemoryKV())
	store := newMockStorageWithError()
	store.deleteErr = errors.New("delete refused")
	backends := newMockBackendManager()
	backends.addBackend(retentionDeleteStore, store)
	entry := putExpiredEntry(t, cat, "ns1:retention/refused")
	ref := entry.PrimaryStore.ObjectRef
	store.putRaw(ref, []byte("data"))
	w := newScanTestWorker(t, cat, backends)

	w.scanForExpiredEntries()
	requireEntryGone(t, cat, entry.Key)
	requireBlob(t, store.mockStorage, ref, true)
	pending := requirePendingDeletions(t, cat, 1)
	if want := (PendingDeletion{Key: entry.Key, Store: retentionDeleteStore, ObjectRef: ref}); pending[0] != want {
		t.Fatalf("pending deletion = %+v, want %+v", pending[0], want)
	}

	store.deleteErr = nil
	w.scanForExpiredEntries()
	requireBlob(t, store.mockStorage, ref, false)
	requirePendingDeletions(t, cat, 0)
}

// TestRetentionWorker_BlobWaitsForItsBackend: the object's backend is not
// registered during the first scan. Its data is deleted by the first scan
// after the backend is back (#4196).
func TestRetentionWorker_BlobWaitsForItsBackend(t *testing.T) {
	cat := newRetentionDeleteManager(t, NewMemoryKV())
	backends := newMockBackendManager()
	entry := putExpiredEntry(t, cat, "ns1:retention/no-backend")
	ref := entry.PrimaryStore.ObjectRef
	w := newScanTestWorker(t, cat, backends)

	w.scanForExpiredEntries()
	requireEntryGone(t, cat, entry.Key)
	requirePendingDeletions(t, cat, 1)

	store := newMockStorage()
	store.putRaw(ref, []byte("data"))
	backends.addBackend(retentionDeleteStore, store)
	w.scanForExpiredEntries()
	requireBlob(t, store, ref, false)
	requirePendingDeletions(t, cat, 0)
}

// TestRetentionWorker_BlobAlreadyGoneIsCleared: a store that reports an error
// for an object it does not hold leaves no record behind.
func TestRetentionWorker_BlobAlreadyGoneIsCleared(t *testing.T) {
	cat := newRetentionDeleteManager(t, NewMemoryKV())
	store := newMockStorageWithError()
	store.deleteErr = errors.New("no such object")
	backends := newMockBackendManager()
	backends.addBackend(retentionDeleteStore, store)
	entry := putExpiredEntry(t, cat, "ns1:retention/already-gone")

	newScanTestWorker(t, cat, backends).scanForExpiredEntries()
	requireEntryGone(t, cat, entry.Key)
	requirePendingDeletions(t, cat, 0)
}

// TestRetentionWorker_ScanReadsEveryPage: one scan deletes every expired
// object of a catalog larger than a page, and only those (#4196).
func TestRetentionWorker_ScanReadsEveryPage(t *testing.T) {
	ctx := context.Background()
	cat := newRetentionDeleteManager(t, NewMemoryKV())
	backends := newMockBackendManager()
	backends.addBackend(retentionDeleteStore, newMockStorage())
	for i := 0; i < 1001; i++ {
		putExpiredEntry(t, cat, fmt.Sprintf("ns1:retention/object-%04d", i))
	}
	const kept = "ns1:retention/no-policy"
	if err := cat.Put(ctx, createTestEntry(kept)); err != nil {
		t.Fatalf("Put: %v", err)
	}

	newScanTestWorker(t, cat, backends).scanForExpiredEntries()
	left, err := cat.ListByStatus(ctx, StatusActive, &ListOptions{Limit: 2000})
	if err != nil {
		t.Fatalf("ListByStatus: %v", err)
	}
	if len(left.Keys) != 1 || left.Keys[0] != kept {
		t.Fatalf("%d entries are left after one scan, want only %s", len(left.Keys), kept)
	}
}

// TestRetentionWorker_StuckRecordsDoNotHideOthers: more records than one read
// returns wait for their backend. One scan after it is back finishes them all
// (#4196).
func TestRetentionWorker_StuckRecordsDoNotHideOthers(t *testing.T) {
	cat := newRetentionDeleteManager(t, NewMemoryKV())
	backends := newMockBackendManager()
	for i := 0; i < 1001; i++ {
		putExpiredEntry(t, cat, fmt.Sprintf("ns1:retention/object-%04d", i))
	}
	w := newScanTestWorker(t, cat, backends)

	w.scanForExpiredEntries()
	requirePendingDeletions(t, cat, 1001)

	backends.addBackend(retentionDeleteStore, newMockStorage())
	w.scanForExpiredEntries()
	requirePendingDeletions(t, cat, 0)
}
