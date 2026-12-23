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
	"testing"
)

// newRecordStore returns a record store and a catalog storage over one
// memory KV.
func newRecordStore(t *testing.T) (*KVRecordStore, Storage) {
	t.Helper()
	kv := NewMemoryKV()
	records, err := NewKVRecordStore(kv)
	if err != nil {
		t.Fatalf("NewKVRecordStore: %v", err)
	}
	storage, err := NewKVStorage(kv)
	if err != nil {
		t.Fatalf("NewKVStorage: %v", err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	return records, storage
}

func TestNewKVRecordStore_RefusesANilKV(t *testing.T) {
	records, err := NewKVRecordStore(nil)
	if records != nil {
		t.Fatalf("NewKVRecordStore(nil) returned a store")
	}
	requireCatalogCode(t, err, ErrCodeInvalidEntry)
}

func TestKVRecordStore_RefusesTheCatalogsKeys(t *testing.T) {
	records, _ := newRecordStore(t)
	ctx := context.Background()

	_, err := records.Get(ctx, "")
	requireCatalogCode(t, err, ErrCodeKeyEmpty)
	_, err = records.PutIfAbsent(ctx, "", []byte("v"))
	requireCatalogCode(t, err, ErrCodeKeyEmpty)
	_, err = records.CompareAndDelete(ctx, "", []byte("v"))
	requireCatalogCode(t, err, ErrCodeKeyEmpty)

	for _, prefix := range []string{PrefixCatalog, PrefixIndex, PrefixPendingDeletion} {
		key := prefix + "owned"
		if _, err := records.Get(ctx, key); err == nil {
			t.Fatalf("Get(%q) was not refused", key)
		} else {
			requireCatalogCode(t, err, ErrCodeKeyInvalid)
		}
		stored, err := records.PutIfAbsent(ctx, key, []byte("v"))
		if stored {
			t.Fatalf("PutIfAbsent(%q) stored a record in the catalog's namespace", key)
		}
		requireCatalogCode(t, err, ErrCodeKeyInvalid)
		deleted, err := records.CompareAndDelete(ctx, key, []byte("v"))
		if deleted {
			t.Fatalf("CompareAndDelete(%q) deleted in the catalog's namespace", key)
		}
		requireCatalogCode(t, err, ErrCodeKeyInvalid)
	}
}

func TestKVRecordStore_GetOfAMissingRecord(t *testing.T) {
	records, _ := newRecordStore(t)
	_, err := records.Get(context.Background(), "lease/missing")
	var notFound *KVKeyNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("Get of a missing record = %v, want a *KVKeyNotFoundError", err)
	}
}

func TestKVRecordStore_PutIfAbsentStoresOnce(t *testing.T) {
	records, _ := newRecordStore(t)
	ctx := context.Background()

	stored, err := records.PutIfAbsent(ctx, "lease/a", []byte("one"))
	if err != nil || !stored {
		t.Fatalf("first PutIfAbsent = (%v, %v), want (true, nil)", stored, err)
	}
	stored, err = records.PutIfAbsent(ctx, "lease/a", []byte("two"))
	if err != nil || stored {
		t.Fatalf("second PutIfAbsent = (%v, %v), want (false, nil)", stored, err)
	}
	got, err := records.Get(ctx, "lease/a")
	if err != nil || string(got) != "one" {
		t.Fatalf("Get = (%q, %v), want the first value", got, err)
	}
}

func TestKVRecordStore_CompareAndDelete(t *testing.T) {
	records, _ := newRecordStore(t)
	ctx := context.Background()
	if _, err := records.PutIfAbsent(ctx, "lease/b", []byte("one")); err != nil {
		t.Fatalf("PutIfAbsent: %v", err)
	}

	deleted, err := records.CompareAndDelete(ctx, "lease/b", []byte("other"))
	if err != nil || deleted {
		t.Fatalf("CompareAndDelete of another value = (%v, %v), want (false, nil)", deleted, err)
	}
	if got, err := records.Get(ctx, "lease/b"); err != nil || string(got) != "one" {
		t.Fatalf("record after a refused delete = (%q, %v), want one", got, err)
	}

	deleted, err = records.CompareAndDelete(ctx, "lease/b", []byte("one"))
	if err != nil || !deleted {
		t.Fatalf("CompareAndDelete of the held value = (%v, %v), want (true, nil)", deleted, err)
	}
	var notFound *KVKeyNotFoundError
	if _, err := records.Get(ctx, "lease/b"); !errors.As(err, &notFound) {
		t.Fatalf("record after the delete = %v, want not found", err)
	}

	deleted, err = records.CompareAndDelete(ctx, "lease/b", []byte("one"))
	if err != nil || deleted {
		t.Fatalf("CompareAndDelete of a removed record = (%v, %v), want (false, nil)", deleted, err)
	}
}

func TestKVRecordStore_WritesHonourCommitExpectations(t *testing.T) {
	records, _ := newRecordStore(t)
	ctx := context.Background()
	if _, err := records.PutIfAbsent(ctx, "fence", []byte("epoch-1")); err != nil {
		t.Fatalf("seed the fence: %v", err)
	}
	if _, err := records.PutIfAbsent(ctx, "lease/c", []byte("one")); err != nil {
		t.Fatalf("seed lease/c: %v", err)
	}
	stale := WithCommitExpectation(ctx, "fence", []byte("epoch-0"))

	stored, err := records.PutIfAbsent(stale, "lease/d", []byte("v"))
	if stored || !errors.Is(err, ErrCommitExpectationFailed) {
		t.Fatalf("PutIfAbsent under a stale expectation = (%v, %v), want ErrCommitExpectationFailed", stored, err)
	}
	var notFound *KVKeyNotFoundError
	if _, err := records.Get(ctx, "lease/d"); !errors.As(err, &notFound) {
		t.Fatalf("lease/d after a failed expectation = %v, want not found", err)
	}

	deleted, err := records.CompareAndDelete(stale, "lease/c", []byte("one"))
	if deleted || !errors.Is(err, ErrCommitExpectationFailed) {
		t.Fatalf("CompareAndDelete under a stale expectation = (%v, %v), want ErrCommitExpectationFailed", deleted, err)
	}
	if got, err := records.Get(ctx, "lease/c"); err != nil || string(got) != "one" {
		t.Fatalf("lease/c after a failed expectation = (%q, %v), want one", got, err)
	}

	current := WithCommitExpectation(ctx, "fence", []byte("epoch-1"))
	stored, err = records.PutIfAbsent(current, "lease/d", []byte("v"))
	if err != nil || !stored {
		t.Fatalf("PutIfAbsent under a current expectation = (%v, %v), want (true, nil)", stored, err)
	}
}

// A catalog write made under a commit expectation commits while the record
// holds its value, and commits nothing once the record changed or is gone.
func TestCatalogWrite_CommitExpectation(t *testing.T) {
	records, storage := newRecordStore(t)
	ctx := context.Background()
	if _, err := records.PutIfAbsent(ctx, "owner", []byte("node-a")); err != nil {
		t.Fatalf("seed the owner record: %v", err)
	}
	owned := WithCommitExpectation(ctx, "owner", []byte("node-a"))

	const held = "ns1:expect/held.bin"
	if err := storage.PutEntry(owned, createTestEntry(held)); err != nil {
		t.Fatalf("PutEntry while the record holds: %v", err)
	}
	if _, err := storage.GetEntry(ctx, held); err != nil {
		t.Fatalf("GetEntry of the committed write: %v", err)
	}

	if deleted, err := records.CompareAndDelete(ctx, "owner", []byte("node-a")); err != nil || !deleted {
		t.Fatalf("hand the record over: (%v, %v)", deleted, err)
	}
	if stored, err := records.PutIfAbsent(ctx, "owner", []byte("node-b")); err != nil || !stored {
		t.Fatalf("hand the record over: (%v, %v)", stored, err)
	}
	const changed = "ns1:expect/changed.bin"
	if err := storage.PutEntry(owned, createTestEntry(changed)); !errors.Is(err, ErrCommitExpectationFailed) {
		t.Fatalf("PutEntry after the record changed = %v, want ErrCommitExpectationFailed", err)
	}
	if _, err := storage.GetEntry(ctx, changed); !IsNotFound(err) {
		t.Fatalf("GetEntry after a failed expectation = %v, want not found", err)
	}

	if deleted, err := records.CompareAndDelete(ctx, "owner", []byte("node-b")); err != nil || !deleted {
		t.Fatalf("remove the record: (%v, %v)", deleted, err)
	}
	const removed = "ns1:expect/removed.bin"
	if err := storage.PutEntry(owned, createTestEntry(removed)); !errors.Is(err, ErrCommitExpectationFailed) {
		t.Fatalf("PutEntry after the record was removed = %v, want ErrCommitExpectationFailed", err)
	}
	if _, err := storage.GetEntry(ctx, removed); !IsNotFound(err) {
		t.Fatalf("GetEntry after a failed expectation = %v, want not found", err)
	}
}
