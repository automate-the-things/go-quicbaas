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

package kvstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbstorage "github.com/jeremyhahn/go-qrdb/sdk/go/storage"
)

// FileDAO is a GenericDAO over go-qrdb's file storage engine: one file per
// record, mode 0600, under a directory of mode 0700, each written to a
// temporary file and renamed into place. Close releases the engine.
type FileDAO[E qrdbsdk.Entity] struct {
	qrdbsdk.GenericDAO[E]
	engine qrdbstorage.Storage
}

// OpenFileDAO opens the records of entityType kept under dir, creating dir
// when it is absent. The entity must declare no indexes.
func OpenFileDAO[E qrdbsdk.Entity](dir, entityType string, newEntity func() E) (*FileDAO[E], error) {
	engine, err := qrdbstorage.NewFileStorage(dir)
	if err != nil {
		return nil, &OpError{Op: "open", Key: dir, Cause: err}
	}
	d, err := qrdbsdk.NewDAO(NewEntityStore(engine), entityType, newEntity)
	if err != nil {
		return nil, errors.Join(&OpError{Op: "open-dao", Key: entityType, Cause: err}, engine.Close())
	}
	return &FileDAO[E]{GenericDAO: d, engine: engine}, nil
}

// Close releases the storage engine.
func (d *FileDAO[E]) Close() error { return d.engine.Close() }

// EntityStore presents a go-qrdb storage engine as the KVStore a GenericDAO
// reads and writes. It keeps no secondary indexes, so it serves entities that
// declare none, and its conditional writes are atomic within the process: a
// caller that shares the engine's directory with another process must not rely
// on them across the two.
type EntityStore struct {
	mu  sync.Mutex
	stg qrdbstorage.Storage
	// scanReadErr is the first value the last Scan could not read, wrapped
	// with its key; nil when that scan read every value.
	scanReadErr error
}

// LastScanReadErr returns the first value the last Scan could not read.
func (k *EntityStore) LastScanReadErr() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.scanReadErr
}

// NewEntityStore wraps an open storage engine. The caller keeps ownership of
// the engine and closes it.
func NewEntityStore(stg qrdbstorage.Storage) *EntityStore {
	return &EntityStore{stg: stg}
}

// Put stores value under key, replacing what is there.
func (k *EntityStore) Put(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Set([]byte(key), value)
}

// Get returns the value under key as the engine reports it.
func (k *EntityStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Get([]byte(key))
}

// Delete removes key.
func (k *EntityStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Delete([]byte(key))
}

// Exists reports whether key is stored.
func (k *EntityStore) Exists(ctx context.Context, key string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stg.Exists([]byte(key))
}

// List returns the keys under prefix in ascending order.
func (k *EntityStore) List(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.listLocked(prefix)
}

func (k *EntityStore) listLocked(prefix string) ([]string, error) {
	raw, err := k.stg.List([]byte(prefix))
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(raw))
	for _, key := range raw {
		if s := string(key); strings.HasPrefix(s, prefix) {
			keys = append(keys, s)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// Scan calls fn for each pair under prefix in ascending key order. The pairs
// are read under the lock and fn runs after it is released, so fn may call
// back into the store. A value that cannot be read is passed as nil and the
// first such error is kept (LastScanReadErr): the DAO counts that record and
// cannot decode it, so the caller sees it as unreadable beside the readable
// ones instead of losing every record to one bad file.
func (k *EntityStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	type pair struct {
		key   string
		value []byte
	}
	k.mu.Lock()
	k.scanReadErr = nil
	keys, err := k.listLocked(prefix)
	if err != nil {
		k.mu.Unlock()
		return err
	}
	pairs := make([]pair, 0, len(keys))
	for _, key := range keys {
		value, getErr := k.stg.Get([]byte(key))
		if getErr != nil {
			if k.scanReadErr == nil {
				k.scanReadErr = fmt.Errorf("read %q: %w", key, getErr)
			}
			pairs = append(pairs, pair{key: key})
			continue
		}
		if value != nil {
			pairs = append(pairs, pair{key: key, value: value})
		}
	}
	k.mu.Unlock()
	for _, p := range pairs {
		if err := fn(p.key, p.value); err != nil {
			return err
		}
	}
	return nil
}

// PutIfAbsent stores value only when key is not stored yet and reports
// whether it did.
func (k *EntityStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	exists, err := k.stg.Exists([]byte(key))
	if err != nil || exists {
		return false, err
	}
	if err := k.stg.Set([]byte(key), value); err != nil {
		return false, err
	}
	return true, nil
}

// CompareAndSwap replaces the value under key only while it still equals
// expected and reports whether it did.
func (k *EntityStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	current, err := k.stg.Get([]byte(key))
	if err != nil || current == nil || !bytes.Equal(current, expected) {
		return false, err
	}
	if err := k.stg.Set([]byte(key), next); err != nil {
		return false, err
	}
	return true, nil
}

// CompareAndDelete removes key only while its value still equals expected and
// reports whether it did.
func (k *EntityStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	current, err := k.stg.Get([]byte(key))
	if err != nil || current == nil || !bytes.Equal(current, expected) {
		return false, err
	}
	if err := k.stg.Delete([]byte(key)); err != nil {
		return false, err
	}
	return true, nil
}

// RegisterEntityIndexes accepts an entity with no indexes and refuses one
// with any: this store keeps none, and silently accepting a declaration it
// will not maintain would make every index query return nothing.
func (k *EntityStore) RegisterEntityIndexes(entityType string, indexes []qrdbsdk.EntityIndex) error {
	if len(indexes) == 0 {
		return nil
	}
	return fmt.Errorf("register indexes for %q: %w", entityType, qrdbsdk.ErrKVIndexUnsupported)
}

// QueryIndex refuses: the store keeps no indexes.
func (k *EntityStore) QueryIndex(context.Context, string, []byte) ([][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

// ScanIndex refuses: the store keeps no indexes.
func (k *EntityStore) ScanIndex(context.Context, string, []byte, []byte) (map[string][][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

// QueryCompoundIndex refuses: the store keeps no indexes.
func (k *EntityStore) QueryCompoundIndex(context.Context, string, [][]byte) ([][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

// ScanCompoundIndex refuses: the store keeps no indexes.
func (k *EntityStore) ScanCompoundIndex(context.Context, string, [][]byte, []byte, []byte) (map[string][][]byte, error) {
	return nil, qrdbsdk.ErrKVIndexUnsupported
}

var (
	_ qrdbsdk.KVStore       = (*EntityStore)(nil)
	_ qrdbsdk.AtomicKVStore = (*EntityStore)(nil)
)
