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

package catalog

import (
	"context"
	"errors"
	"sort"
	"testing"
)

// requireCatalogCode fails unless err is a *CatalogError with code.
func requireCatalogCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	var ce *CatalogError
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("error = %v, want a catalog error %s", err, code)
	}
}

// newPendingDeletionStorage returns a KV storage over a memory KV, as the
// pending-deletion storage, with that KV.
func newPendingDeletionStorage(t *testing.T) (pendingDeletionStorage, Storage, KV) {
	t.Helper()
	kv := NewMemoryKV()
	storage, err := NewKVStorage(kv)
	if err != nil {
		t.Fatalf("NewKVStorage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	st, ok := storage.(pendingDeletionStorage)
	if !ok {
		t.Fatalf("the KV storage %T does not record pending deletions", storage)
	}
	return st, storage, kv
}

// twoLocationEntry is a test entry held on a primary store and one replica.
func twoLocationEntry(key string) *CatalogEntry {
	entry := createTestEntry(key)
	entry.Replicas = []StoreLocation{{Store: "gcs-west", ObjectRef: "west/" + key, Status: LocationStatusActive}}
	return entry
}

// sortPending orders pending deletions by store, for comparison.
func sortPending(p []PendingDeletion) []PendingDeletion {
	out := append([]PendingDeletion(nil), p...)
	sort.Slice(out, func(i, j int) bool { return out[i].Store < out[j].Store })
	return out
}

func wantPending(key string) []PendingDeletion {
	return []PendingDeletion{
		{Key: key, Store: "gcs-west", ObjectRef: "west/" + key},
		{Key: key, Store: "s3-primary", ObjectRef: "bucket/path/" + key},
	}
}

func equalPending(a, b []PendingDeletion) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = sortPending(a), sortPending(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestKVStorage_DeleteEntryRecordingBlobs_RecordsEveryLocation(t *testing.T) {
	st, storage, _ := newPendingDeletionStorage(t)
	ctx := context.Background()
	const key = "ns1:pending/two-locations.bin"
	if err := storage.PutEntry(ctx, twoLocationEntry(key)); err != nil {
		t.Fatalf("PutEntry: %v", err)
	}

	pending, err := st.DeleteEntryRecordingBlobs(ctx, key)
	if err != nil {
		t.Fatalf("DeleteEntryRecordingBlobs: %v", err)
	}
	if !equalPending(pending, wantPending(key)) {
		t.Fatalf("returned = %+v, want %+v", pending, wantPending(key))
	}
	if _, err := storage.GetEntry(ctx, key); !IsNotFound(err) {
		t.Fatalf("GetEntry after the delete = %v, want not found", err)
	}
	recorded, err := st.PendingDeletions(ctx, 10)
	if err != nil {
		t.Fatalf("PendingDeletions: %v", err)
	}
	if !equalPending(recorded, wantPending(key)) {
		t.Fatalf("recorded = %+v, want %+v", recorded, wantPending(key))
	}
}

func TestKVStorage_DeleteEntryRecordingBlobs_MissingEntryRecordsNothing(t *testing.T) {
	st, _, _ := newPendingDeletionStorage(t)
	ctx := context.Background()

	pending, err := st.DeleteEntryRecordingBlobs(ctx, "ns1:pending/missing.bin")
	if err != nil || len(pending) != 0 {
		t.Fatalf("delete of a missing entry = (%+v, %v), want nothing", pending, err)
	}
	recorded, err := st.PendingDeletions(ctx, 10)
	if err != nil || len(recorded) != 0 {
		t.Fatalf("recorded = (%+v, %v), want nothing", recorded, err)
	}
}

func TestKVStorage_DeleteEntryRecordingBlobs_RefusesBadInput(t *testing.T) {
	st, _, _ := newPendingDeletionStorage(t)

	_, err := st.DeleteEntryRecordingBlobs(context.Background(), "")
	requireCatalogCode(t, err, ErrCodeKeyEmpty)
	_, err = st.DeleteEntryRecordingBlobs(context.Background(), "no-separator")
	requireCatalogCode(t, err, ErrCodeKeyInvalid)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = st.DeleteEntryRecordingBlobs(ctx, "ns1:pending/cancelled.bin")
	requireCatalogCode(t, err, ErrCodeStorageFailed)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled delete = %v, want it to carry context.Canceled", err)
	}
}

func TestKVStorage_PendingDeletions_Limits(t *testing.T) {
	st, storage, _ := newPendingDeletionStorage(t)
	ctx := context.Background()
	const key = "ns1:pending/limit.bin"
	if err := storage.PutEntry(ctx, twoLocationEntry(key)); err != nil {
		t.Fatalf("PutEntry: %v", err)
	}
	if _, err := st.DeleteEntryRecordingBlobs(ctx, key); err != nil {
		t.Fatalf("DeleteEntryRecordingBlobs: %v", err)
	}

	_, err := st.PendingDeletions(ctx, 0)
	requireCatalogCode(t, err, ErrCodeInvalidEntry)

	one, err := st.PendingDeletions(ctx, 1)
	if err != nil || len(one) != 1 {
		t.Fatalf("PendingDeletions(1) = (%+v, %v), want one record", one, err)
	}
}

func TestKVStorage_PendingDeletions_UndecodableRecordIsAnError(t *testing.T) {
	st, _, kv := newPendingDeletionStorage(t)
	ctx := context.Background()
	batch := &KVBatch{}
	batch.Set([]byte(PrefixPendingDeletion+"garbage"), []byte("{not json"))
	if err := kv.Apply(ctx, batch); err != nil {
		t.Fatalf("seed an undecodable record: %v", err)
	}

	got, err := st.PendingDeletions(ctx, 10)
	requireCatalogCode(t, err, ErrCodeDecodingFailed)
	if got != nil {
		t.Fatalf("records = %+v, want none with the error", got)
	}
}

func TestKVStorage_ClearPendingDeletion_Twice(t *testing.T) {
	st, storage, _ := newPendingDeletionStorage(t)
	ctx := context.Background()
	const key = "ns1:pending/clear.bin"
	if err := storage.PutEntry(ctx, twoLocationEntry(key)); err != nil {
		t.Fatalf("PutEntry: %v", err)
	}
	pending, err := st.DeleteEntryRecordingBlobs(ctx, key)
	if err != nil || len(pending) != 2 {
		t.Fatalf("DeleteEntryRecordingBlobs = (%+v, %v), want two records", pending, err)
	}

	for i := 0; i < 2; i++ {
		if err := st.ClearPendingDeletion(ctx, pending[0]); err != nil {
			t.Fatalf("ClearPendingDeletion #%d: %v", i+1, err)
		}
	}
	left, err := st.PendingDeletions(ctx, 10)
	if err != nil || len(left) != 1 || left[0] != pending[1] {
		t.Fatalf("records left = (%+v, %v), want only %+v", left, err, pending[1])
	}
}

// Closed storage refuses every pending-deletion verb.
func TestKVStorage_PendingDeletions_AfterClose(t *testing.T) {
	st, storage, _ := newPendingDeletionStorage(t)
	if err := storage.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ctx := context.Background()

	if _, err := st.DeleteEntryRecordingBlobs(ctx, "ns1:pending/closed.bin"); err == nil {
		t.Fatal("DeleteEntryRecordingBlobs on closed storage succeeded")
	}
	if _, err := st.PendingDeletions(ctx, 10); err == nil {
		t.Fatal("PendingDeletions on closed storage succeeded")
	}
	if err := st.ClearPendingDeletion(ctx, PendingDeletion{Key: "ns1:x", Store: "s", ObjectRef: "o"}); err == nil {
		t.Fatal("ClearPendingDeletion on closed storage succeeded")
	}
}

func TestManager_PendingDeletions_RoundTrip(t *testing.T) {
	cm, cleanup := setupTestManager(t)
	defer cleanup()
	m, ok := cm.(PendingDeletionManager)
	if !ok {
		t.Fatalf("the catalog manager %T does not offer pending deletions", cm)
	}
	ctx := context.Background()
	const key = "ns1:pending/manager.bin"
	if err := cm.Put(ctx, twoLocationEntry(key)); err != nil {
		t.Fatalf("Put: %v", err)
	}

	_, err := m.DeleteRecordingBlobs(ctx, "")
	requireCatalogCode(t, err, ErrCodeKeyEmpty)

	pending, err := m.DeleteRecordingBlobs(ctx, key)
	if err != nil || !equalPending(pending, wantPending(key)) {
		t.Fatalf("DeleteRecordingBlobs = (%+v, %v), want %+v", pending, err, wantPending(key))
	}
	recorded, err := m.PendingDeletions(ctx, 10)
	if err != nil || !equalPending(recorded, wantPending(key)) {
		t.Fatalf("PendingDeletions = (%+v, %v), want %+v", recorded, err, wantPending(key))
	}
	for _, p := range pending {
		if err := m.ClearPendingDeletion(ctx, p); err != nil {
			t.Fatalf("ClearPendingDeletion: %v", err)
		}
	}
	recorded, err = m.PendingDeletions(ctx, 10)
	if err != nil || len(recorded) != 0 {
		t.Fatalf("PendingDeletions after clearing = (%+v, %v), want none", recorded, err)
	}
}

func TestManager_PendingDeletions_AfterClose(t *testing.T) {
	cm, _ := setupTestManager(t)
	m := cm.(PendingDeletionManager)
	if err := cm.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ctx := context.Background()

	_, err := m.DeleteRecordingBlobs(ctx, "ns1:pending/closed.bin")
	requireCatalogCode(t, err, ErrCodeCatalogClosed)
	_, err = m.PendingDeletions(ctx, 10)
	requireCatalogCode(t, err, ErrCodeCatalogClosed)
	err = m.ClearPendingDeletion(ctx, PendingDeletion{Key: "ns1:x", Store: "s", ObjectRef: "o"})
	requireCatalogCode(t, err, ErrCodeCatalogClosed)
}

// plainStorage hides every method but Storage's, so it cannot record
// pending deletions.
type plainStorage struct{ Storage }

func TestManager_PendingDeletions_UnsupportedStorage(t *testing.T) {
	storage, err := NewKVStorage(NewMemoryKV())
	if err != nil {
		t.Fatalf("NewKVStorage: %v", err)
	}
	cm, err := NewCatalogManager(&ManagerConfig{Storage: plainStorage{storage}})
	if err != nil {
		t.Fatalf("NewCatalogManager: %v", err)
	}
	t.Cleanup(func() { _ = cm.Close() })
	m := cm.(PendingDeletionManager)
	ctx := context.Background()

	if _, err := m.DeleteRecordingBlobs(ctx, "ns1:pending/unsupported.bin"); !errors.Is(err, ErrPendingDeletionsUnsupported) {
		t.Fatalf("DeleteRecordingBlobs = %v, want ErrPendingDeletionsUnsupported", err)
	}
	if _, err := m.PendingDeletions(ctx, 10); !errors.Is(err, ErrPendingDeletionsUnsupported) {
		t.Fatalf("PendingDeletions = %v, want ErrPendingDeletionsUnsupported", err)
	}
	if err := m.ClearPendingDeletion(ctx, PendingDeletion{Key: "ns1:x", Store: "s", ObjectRef: "o"}); !errors.Is(err, ErrPendingDeletionsUnsupported) {
		t.Fatalf("ClearPendingDeletion = %v, want ErrPendingDeletionsUnsupported", err)
	}
}
