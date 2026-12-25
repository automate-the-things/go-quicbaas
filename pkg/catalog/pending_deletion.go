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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrPendingDeletionsUnsupported is returned by a PendingDeletionManager
// whose storage cannot record pending deletions.
var ErrPendingDeletionsUnsupported = errors.New("catalog: the storage does not record pending deletions")

// PendingDeletion is a backend object whose catalog entry was removed and
// whose own deletion is not yet confirmed.
type PendingDeletion struct {
	// Key is the catalog key of the entry that referenced the object.
	Key string `json:"key"`
	// Store is the backend that holds the object.
	Store string `json:"store"`
	// ObjectRef is the object's reference in Store.
	ObjectRef string `json:"object_ref"`
}

// recordKey is the KV key of p's record, under PrefixPendingDeletion.
func (p PendingDeletion) recordKey() []byte {
	sum := sha256.Sum256([]byte(p.Store + "\x00" + p.ObjectRef))
	return []byte(PrefixPendingDeletion + hex.EncodeToString(sum[:]))
}

// PendingDeletionManager is the part of a CatalogManager that keeps the
// backend objects of removed entries until their deletion is confirmed.
// The manager NewCatalogManager returns offers it; its methods return
// ErrPendingDeletionsUnsupported when the manager's storage cannot.
type PendingDeletionManager interface {
	// DeleteRecordingBlobs removes the entry stored under key and, in the
	// same transaction, records a PendingDeletion for each of its
	// locations, which it returns. A missing entry removes and records
	// nothing.
	DeleteRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error)
	// DeleteExpiredRecordingBlobs is DeleteRecordingBlobs for an entry whose
	// retention has ended. An entry that is not expired when the removal
	// commits is kept, and nothing is recorded.
	DeleteExpiredRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error)
	// PendingDeletions returns up to limit recorded pending deletions.
	PendingDeletions(ctx context.Context, limit int) ([]PendingDeletion, error)
	// ClearPendingDeletion removes p's record once its object is gone.
	ClearPendingDeletion(ctx context.Context, p PendingDeletion) error
}

// pendingDeletionStorage is the storage side of PendingDeletionManager;
// the KV storage implements it.
type pendingDeletionStorage interface {
	DeleteEntryRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error)
	DeleteExpiredEntryRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error)
	PendingDeletions(ctx context.Context, limit int) ([]PendingDeletion, error)
	ClearPendingDeletion(ctx context.Context, p PendingDeletion) error
}

var _ pendingDeletionStorage = (*kvStorage)(nil)

// DeleteEntryRecordingBlobs is DeleteEntry with a pending-deletion record
// for each location of the removed entry written in the same conditional
// batch, so a removed entry always leaves the references needed to finish
// deleting its objects.
func (s *kvStorage) DeleteEntryRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error) {
	return s.deleteEntryRecordingBlobs(ctx, key, nil)
}

// DeleteExpiredEntryRecordingBlobs is DeleteEntryRecordingBlobs for an entry
// whose retention has ended. An entry that is not expired when the removal
// commits is kept, and nothing is recorded.
func (s *kvStorage) DeleteExpiredEntryRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error) {
	return s.deleteEntryRecordingBlobs(ctx, key, (*CatalogEntry).ShouldDelete)
}

// deleteEntryRecordingBlobs removes the entry stored under key if remove
// accepts it; a nil remove accepts every entry. A kept entry records nothing.
func (s *kvStorage) deleteEntryRecordingBlobs(ctx context.Context, key string, remove func(*CatalogEntry) bool) ([]PendingDeletion, error) {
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

	var pending []PendingDeletion
	err = s.commitConditional(ctx, "delete", func() (*KVBatch, error) {
		pending = nil
		existing, raw, err := s.storedEntry(ctx, objKey, "delete")
		if err != nil || existing == nil {
			return nil, err
		}
		// Checked here because this function runs again after a conflict,
		// on the entry that is stored then.
		if remove != nil && !remove(existing) {
			return nil, nil
		}
		batch := &KVBatch{}
		expectStored(batch, objKey, raw)
		batch.Delete(objKey.CatalogKey())
		if err := s.indexManager.DeleteIndexes(batch, existing); err != nil {
			return nil, err
		}
		for _, loc := range existing.GetAllLocations() {
			p := PendingDeletion{Key: existing.Key, Store: loc.Store, ObjectRef: loc.ObjectRef}
			data, err := json.Marshal(p)
			if err != nil {
				return nil, NewEncodingError(key, err)
			}
			batch.Set(p.recordKey(), data)
			pending = append(pending, p)
		}
		return batch, nil
	})
	if err != nil {
		return nil, err
	}
	return pending, nil
}

// PendingDeletions returns up to limit pending-deletion records. A record
// that cannot be decoded is an error, never skipped.
func (s *kvStorage) PendingDeletions(ctx context.Context, limit int) ([]PendingDeletion, error) {
	if err := s.gate.enter(); err != nil {
		return nil, err
	}
	defer s.gate.leave()
	if limit <= 0 {
		return nil, NewInvalidEntryError("limit", "must be positive")
	}
	var out []PendingDeletion
	var decodeErr error
	err := s.kv.Scan(ctx, []byte(PrefixPendingDeletion), func(key, value []byte) bool {
		var p PendingDeletion
		if err := json.Unmarshal(value, &p); err != nil {
			decodeErr = NewDecodingError(string(key), err)
			return false
		}
		out = append(out, p)
		return len(out) < limit
	})
	if err != nil {
		return nil, NewStorageError("pending_deletions", err)
	}
	if decodeErr != nil {
		return nil, decodeErr
	}
	return out, nil
}

// ClearPendingDeletion removes p's record; a record already gone is no
// error.
func (s *kvStorage) ClearPendingDeletion(ctx context.Context, p PendingDeletion) error {
	if err := s.gate.enter(); err != nil {
		return err
	}
	defer s.gate.leave()
	batch := &KVBatch{}
	batch.Delete(p.recordKey())
	if err := s.kv.Apply(ctx, batch); err != nil {
		return NewStorageError("clear_pending_deletion", fmt.Errorf("%s in %s: %w", p.ObjectRef, p.Store, err))
	}
	return nil
}

var _ PendingDeletionManager = (*manager)(nil)

// DeleteRecordingBlobs implements PendingDeletionManager. Like Delete, it
// is serialized with Update.
func (m *manager) DeleteRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error) {
	if err := m.checkClosed(); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, NewKeyEmptyError()
	}
	st, ok := m.storage.(pendingDeletionStorage)
	if !ok {
		return nil, ErrPendingDeletionsUnsupported
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return st.DeleteEntryRecordingBlobs(ctx, key)
}

// DeleteExpiredRecordingBlobs implements PendingDeletionManager. An entry
// that is not expired when the removal commits is kept, and nothing is
// recorded. Like Delete, it is serialized with Update.
func (m *manager) DeleteExpiredRecordingBlobs(ctx context.Context, key string) ([]PendingDeletion, error) {
	if err := m.checkClosed(); err != nil {
		return nil, err
	}
	if key == "" {
		return nil, NewKeyEmptyError()
	}
	st, ok := m.storage.(pendingDeletionStorage)
	if !ok {
		return nil, ErrPendingDeletionsUnsupported
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return st.DeleteExpiredEntryRecordingBlobs(ctx, key)
}

// PendingDeletions implements PendingDeletionManager.
func (m *manager) PendingDeletions(ctx context.Context, limit int) ([]PendingDeletion, error) {
	if err := m.checkClosed(); err != nil {
		return nil, err
	}
	st, ok := m.storage.(pendingDeletionStorage)
	if !ok {
		return nil, ErrPendingDeletionsUnsupported
	}
	return st.PendingDeletions(ctx, limit)
}

// ClearPendingDeletion implements PendingDeletionManager.
func (m *manager) ClearPendingDeletion(ctx context.Context, p PendingDeletion) error {
	if err := m.checkClosed(); err != nil {
		return err
	}
	st, ok := m.storage.(pendingDeletionStorage)
	if !ok {
		return ErrPendingDeletionsUnsupported
	}
	return st.ClearPendingDeletion(ctx, p)
}
