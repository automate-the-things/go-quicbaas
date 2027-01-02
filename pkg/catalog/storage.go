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
	"bytes"
	"context"
	"time"
)

// Storage provides low-level catalog storage operations: entries, their
// secondary indexes and iteration, over a KV. Every write commits an entry
// together with its index keys in one atomic KV batch.
type Storage interface {
	// Entry operations
	GetEntry(ctx context.Context, key string) (*CatalogEntry, error)
	PutEntry(ctx context.Context, entry *CatalogEntry) error
	DeleteEntry(ctx context.Context, key string) error

	// Batch operations
	GetEntries(ctx context.Context, keys []string) ([]*CatalogEntry, error)
	PutEntries(ctx context.Context, entries []*CatalogEntry) error
	DeleteEntries(ctx context.Context, keys []string) error

	// Iteration
	Iterate(ctx context.Context, prefix string, fn func(*CatalogEntry) bool) error
	IterateKeys(ctx context.Context, prefix string, fn func(string) bool) error

	// Index operations
	Indexes() IndexManager

	// Lifecycle
	Close() error
	Sync() error
}

// storageInputError describes an argument the storage layer refuses.
type storageInputError struct {
	field string
	msg   string
}

func (e *storageInputError) Error() string {
	return e.field + ": " + e.msg
}

// kvStorage implements Storage over a KV.
type kvStorage struct {
	kv           KV
	indexManager IndexManager

	// gate keeps the KV open for the operations running against it and makes
	// Close wait for them, so no call is ever issued on a closed KV.
	gate *storeGate
}

// NewKVStorage returns a Storage over kv. The storage owns kv: Close closes it.
func NewKVStorage(kv KV) (Storage, error) {
	if kv == nil {
		return nil, NewInvalidEntryError("kv", "KV store is required")
	}
	// The index manager shares the storage's gate so that index reads observe
	// the close of the store exactly as entry reads do.
	// kv and gate are both set here, so the index manager is built directly
	// rather than through newGatedIndexManager's nil checks.
	gate := newStoreGate()
	indexMgr := &indexManager{kv: kv, gate: gate}
	return &kvStorage{kv: kv, indexManager: indexMgr, gate: gate}, nil
}

func (s *kvStorage) GetEntry(ctx context.Context, key string) (*CatalogEntry, error) {
	if err := s.gate.enter(); err != nil {
		return nil, err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return nil, NewStorageError("get", err)
	}

	objKey, err := ParseKey(key)
	if err != nil {
		return nil, err
	}

	data, err := s.kv.Get(ctx, objKey.CatalogKey())
	if err != nil {
		if isKVKeyNotFound(err) {
			return nil, NewEntryNotFoundError(key)
		}
		return nil, NewStorageError("get", err)
	}

	entry, err := DecodeCatalogEntry(data)
	if err != nil {
		return nil, NewDecodingError(key, err)
	}
	return entry, nil
}

func (s *kvStorage) PutEntry(ctx context.Context, entry *CatalogEntry) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("put", err)
	}
	if entry == nil {
		return NewStorageError("put", &storageInputError{field: "entry", msg: "entry cannot be nil"})
	}
	if entry.Key == "" {
		return NewKeyEmptyError()
	}

	objKey, err := ParseKey(entry.Key)
	if err != nil {
		return err
	}

	data, err := entry.Encode()
	if err != nil {
		return NewEncodingError(entry.Key, err)
	}

	return s.commitConditional(ctx, "put", func() (*KVBatch, error) {
		existing, raw, err := s.storedEntry(ctx, objKey, "put")
		if err != nil {
			return nil, err
		}
		batch := &KVBatch{}
		if existing != nil && isCreateOnly(ctx) {
			// An entry that holds exactly these bytes is this write, committed
			// by an attempt whose answer was lost.
			if bytes.Equal(raw, data) {
				return batch, nil
			}
			return nil, NewEntryExistsError(entry.Key)
		}
		expectStored(batch, objKey, raw)
		batch.Set(objKey.CatalogKey(), data)
		if err := s.writeEntryIndexes(batch, existing, entry); err != nil {
			return nil, err
		}
		return batch, nil
	})
}

// maxCommitAttempts bounds how often a write re-reads and rebuilds its batch
// after a concurrent writer changed an entry it read.
const maxCommitAttempts = 32

// commitConditional builds a batch with build and applies it. Every batch is
// conditional on the stored entries build read, so a concurrent writer that
// changed one of them between the read and the commit makes Apply commit
// nothing; the batch is then rebuilt from a fresh read and applied again, so
// the index rows deleted are always those of the entry actually replaced.
// The batch is also conditional on ctx's commit expectations
// (WithCommitExpectation); one that fails ends the write.
// The caller holds the storage gate.
func (s *kvStorage) commitConditional(ctx context.Context, op string, build func() (*KVBatch, error)) error {
	var lastConflict error
	for attempt := 0; attempt < maxCommitAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return NewStorageError(op, err)
		}
		batch, err := build()
		if err != nil {
			return err
		}
		if batch.empty() {
			return nil
		}
		addCommitExpectations(ctx, batch)
		err = s.kv.Apply(ctx, batch)
		if err == nil {
			return nil
		}
		if !isKVConflict(err) {
			return NewStorageError(op, err)
		}
		// A commit expectation that no longer holds ends the write: no
		// rebuild can make it hold again.
		if expErr := s.failedCommitExpectation(ctx); expErr != nil {
			return expErr
		}
		lastConflict = err
	}
	return NewStorageError(op, lastConflict)
}

// expectStored makes batch conditional on the catalog key of objKey still
// holding raw, the stored bytes a read returned, or still being absent when
// raw is nil.
func expectStored(batch *KVBatch, objKey *ObjectKey, raw []byte) {
	if raw == nil {
		batch.expectAbsent(objKey.CatalogKey())
		return
	}
	batch.expectValue(objKey.CatalogKey(), raw)
}

// storedEntry returns the entry stored under objKey, or nil when there is
// none. The caller holds the storage gate.
// storedEntry returns the entry stored under objKey and its stored bytes, or
// nil and nil when there is none. A read error other than not found is
// returned, never taken for absence. The caller holds the storage gate.
func (s *kvStorage) storedEntry(ctx context.Context, objKey *ObjectKey, op string) (*CatalogEntry, []byte, error) {
	data, err := s.kv.Get(ctx, objKey.CatalogKey())
	if err != nil {
		if isKVKeyNotFound(err) {
			return nil, nil, nil
		}
		return nil, nil, NewStorageError(op, err)
	}
	if data == nil {
		data = []byte{}
	}
	entry, err := DecodeCatalogEntry(data)
	if err != nil {
		return nil, nil, NewDecodingError(objKey.String(), err)
	}
	return entry, data, nil
}

// writeEntryIndexes adds entry's index rows to batch. When existing is not
// nil, its index rows are deleted first in the same batch, so the indexes
// match the entry that the batch stores.
func (s *kvStorage) writeEntryIndexes(batch *KVBatch, existing, entry *CatalogEntry) error {
	if existing == nil {
		return s.indexManager.WriteIndexes(batch, entry)
	}
	return s.indexManager.UpdateIndexes(batch, existing, entry)
}

func (s *kvStorage) DeleteEntry(ctx context.Context, key string) error {
	_, err := s.RemoveEntry(ctx, key)
	return err
}

// entryRemover is the removal a Storage may offer beyond the interface; the
// KV storage does. The manager's Remove uses it when the storage has it.
type entryRemover interface {
	// RemoveEntry removes the entry stored under key with its indexes and
	// returns it, or nil when there is none.
	RemoveEntry(ctx context.Context, key string) (*CatalogEntry, error)
}

var _ entryRemover = (*kvStorage)(nil)

// RemoveEntry removes the entry stored under key and all its indexes, and
// returns the entry the committed transaction deleted: when another writer
// changes the entry first, the removal runs again on the changed one and
// returns that. It returns nil when nothing was stored.
func (s *kvStorage) RemoveEntry(ctx context.Context, key string) (*CatalogEntry, error) {
	if err := s.gate.enter(); err != nil {
		return nil, err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return nil, NewStorageError("delete", err)
	}

	objKey, err := ParseKey(key)
	if err != nil {
		return nil, err
	}

	var removed *CatalogEntry
	err = s.commitConditional(ctx, "delete", func() (*KVBatch, error) {
		existing, raw, err := s.storedEntry(ctx, objKey, "delete")
		removed = existing
		if err != nil || existing == nil {
			return nil, err
		}
		batch := &KVBatch{}
		expectStored(batch, objKey, raw)
		batch.Delete(objKey.CatalogKey())
		if err := s.indexManager.DeleteIndexes(batch, existing); err != nil {
			return nil, err
		}
		return batch, nil
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// entryUpdater is the conditional update a Storage may offer beyond the
// interface; the KV storage does. The manager's Update uses it when the
// storage has it, so Storage implementations without it still satisfy the
// interface.
type entryUpdater interface {
	// UpdateEntry applies fn to the entry stored under key and stores the
	// result, conditional on the stored entry being the one fn saw; on a
	// conflict fn runs again on the entry that is now stored.
	UpdateEntry(ctx context.Context, key string, fn func(*CatalogEntry) error) error
}

var _ entryUpdater = (*kvStorage)(nil)

// UpdateEntry applies fn to a fresh copy of the entry stored under key and
// stores the result with its version incremented. The write is conditional
// on the stored bytes fn's copy was decoded from, on any node sharing the
// KV: when another writer changed the entry in between, nothing is written,
// the entry is read again and fn runs again on it, so every check fn makes
// holds against the entry the write replaces. An error from fn is returned
// as is and nothing is written. A missing entry is a not-found error.
func (s *kvStorage) UpdateEntry(ctx context.Context, key string, fn func(*CatalogEntry) error) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("update", err)
	}
	if fn == nil {
		return ErrUpdaterNil
	}
	objKey, err := ParseKey(key)
	if err != nil {
		return err
	}

	return s.commitConditional(ctx, "update", func() (*KVBatch, error) {
		existing, raw, err := s.storedEntry(ctx, objKey, "update")
		if err != nil {
			return nil, err
		}
		if existing == nil {
			return nil, NewEntryNotFoundError(key)
		}
		updated, err := DecodeCatalogEntry(raw)
		if err != nil {
			return nil, NewDecodingError(key, err)
		}
		if err := fn(updated); err != nil {
			return nil, err
		}
		if updated.Key != existing.Key {
			return nil, NewInvalidEntryError("key", "an update cannot change the entry's key")
		}
		if err := updated.Validate(); err != nil {
			return nil, err
		}
		updated.Version = existing.Version + 1
		updated.ModifiedAt = time.Now().UnixNano()
		data, err := updated.Encode()
		if err != nil {
			return nil, NewEncodingError(key, err)
		}
		batch := &KVBatch{}
		expectStored(batch, objKey, raw)
		batch.Set(objKey.CatalogKey(), data)
		if err := s.writeEntryIndexes(batch, existing, updated); err != nil {
			return nil, err
		}
		return batch, nil
	})
}

func (s *kvStorage) GetEntries(ctx context.Context, keys []string) ([]*CatalogEntry, error) {
	if err := s.gate.enter(); err != nil {
		return nil, err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return nil, NewStorageError("get_entries", err)
	}

	entries := make([]*CatalogEntry, 0, len(keys))
	for _, key := range keys {
		entry, err := s.GetEntry(ctx, key)
		if err != nil {
			if IsNotFound(err) {
				continue
			}
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (s *kvStorage) PutEntries(ctx context.Context, entries []*CatalogEntry) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("put_entries", err)
	}
	if len(entries) == 0 {
		return nil
	}

	type encoded struct {
		entry  *CatalogEntry
		objKey *ObjectKey
		data   []byte
	}
	items := make([]encoded, 0, len(entries))
	for _, entry := range entries {
		if entry == nil {
			continue
		}
		if entry.Key == "" {
			return NewKeyEmptyError()
		}
		objKey, err := ParseKey(entry.Key)
		if err != nil {
			return err
		}
		data, err := entry.Encode()
		if err != nil {
			return NewEncodingError(entry.Key, err)
		}
		items = append(items, encoded{entry: entry, objKey: objKey, data: data})
	}

	return s.commitConditional(ctx, "put_entries", func() (*KVBatch, error) {
		batch := &KVBatch{}
		// written holds the entry this batch last wrote for each catalog
		// key, so a later entry with the same key replaces that entry's
		// index rows; the batch is conditional on what was stored before
		// its first write of the key.
		written := make(map[string]*CatalogEntry, len(items))
		for _, it := range items {
			catalogKey := string(it.objKey.CatalogKey())
			existing, inBatch := written[catalogKey]
			if !inBatch {
				var raw []byte
				var err error
				existing, raw, err = s.storedEntry(ctx, it.objKey, "put_entries")
				if err != nil {
					return nil, err
				}
				expectStored(batch, it.objKey, raw)
			}
			batch.Set(it.objKey.CatalogKey(), it.data)
			if err := s.writeEntryIndexes(batch, existing, it.entry); err != nil {
				return nil, err
			}
			written[catalogKey] = it.entry
		}
		return batch, nil
	})
}

func (s *kvStorage) DeleteEntries(ctx context.Context, keys []string) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("delete_entries", err)
	}
	if len(keys) == 0 {
		return nil
	}

	objKeys := make([]*ObjectKey, 0, len(keys))
	for _, key := range keys {
		objKey, err := ParseKey(key)
		if err != nil {
			return err
		}
		objKeys = append(objKeys, objKey)
	}

	return s.commitConditional(ctx, "delete_entries", func() (*KVBatch, error) {
		batch := &KVBatch{}
		seen := make(map[string]bool, len(objKeys))
		for _, objKey := range objKeys {
			catalogKey := string(objKey.CatalogKey())
			if seen[catalogKey] {
				continue
			}
			seen[catalogKey] = true
			existing, raw, err := s.storedEntry(ctx, objKey, "delete_entries")
			if err != nil {
				return nil, err
			}
			// A key read as absent still guards the batch: a writer that
			// creates it before the commit makes the whole delete re-read.
			expectStored(batch, objKey, raw)
			if existing == nil {
				continue
			}
			batch.Delete(objKey.CatalogKey())
			if err := s.indexManager.DeleteIndexes(batch, existing); err != nil {
				return nil, err
			}
		}
		return batch, nil
	})
}

func (s *kvStorage) Iterate(ctx context.Context, prefix string, fn func(*CatalogEntry) bool) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("iterate", err)
	}

	var scanErr error
	err := s.kv.Scan(ctx, []byte(PrefixCatalog+prefix), func(_, value []byte) bool {
		if err := ctx.Err(); err != nil {
			scanErr = err
			return false
		}
		entry, err := DecodeCatalogEntry(cloneBytes(value))
		if err != nil {
			return true
		}
		return fn(entry)
	})
	if scanErr != nil {
		return NewStorageError("iterate", scanErr)
	}
	if err != nil {
		return NewStorageError("iterate", err)
	}
	return nil
}

func (s *kvStorage) IterateKeys(ctx context.Context, prefix string, fn func(string) bool) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if err := ctx.Err(); err != nil {
		return NewStorageError("iterate_keys", err)
	}

	var scanErr error
	err := s.kv.Scan(ctx, []byte(PrefixCatalog+prefix), func(key, _ []byte) bool {
		if err := ctx.Err(); err != nil {
			scanErr = err
			return false
		}
		objKey, err := ParseCatalogKey(key)
		if err != nil {
			return true
		}
		return fn(objKey.String())
	})
	if scanErr != nil {
		return NewStorageError("iterate_keys", scanErr)
	}
	if err != nil {
		return NewStorageError("iterate_keys", err)
	}
	return nil
}

func (s *kvStorage) Indexes() IndexManager { return s.indexManager }

// Close shuts the store down. It waits for the reads and writes already in
// flight to finish before closing the KV, so a background scan can never be
// left running over a closed store. Operations that arrive after Close
// receive a catalog-closed error.
func (s *kvStorage) Close() error {
	return s.gate.close(func() error {
		if err := s.kv.Close(); err != nil {
			return NewStorageError("close", err)
		}
		return nil
	})
}

// kvFlusher is implemented by a KV that buffers writes in memory and can
// flush them to durable storage on request.
type kvFlusher interface {
	Flush() error
}

// Sync flushes buffered writes when the KV buffers them; a KV whose writes
// are durable once Apply returns has nothing to flush.
func (s *kvStorage) Sync() error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	if f, ok := s.kv.(kvFlusher); ok {
		if err := f.Flush(); err != nil {
			return NewStorageError("sync", err)
		}
	}
	return nil
}
