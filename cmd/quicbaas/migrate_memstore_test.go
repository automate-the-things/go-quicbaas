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

package main

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage/memory"
)

// newMemTestStorage returns an in-memory interfaces.Storage for the
// migration manager's unit tests. The command itself migrates only within
// the embedded node's store; this stand-in exists in tests alone.
func newMemTestStorage() (interfaces.Storage, error) {
	return NewMemoryStorageAdapter(memory.New(log)), nil
}

// MemoryStorageAdapter adapts memory.MemoryStorage to interfaces.Storage.
type MemoryStorageAdapter struct {
	mem *memory.MemoryStorage
}

// NewMemoryStorageAdapter creates a new adapter.
func NewMemoryStorageAdapter(mem *memory.MemoryStorage) *MemoryStorageAdapter {
	return &MemoryStorageAdapter{mem: mem}
}

func (a *MemoryStorageAdapter) Get(key []byte) ([]byte, error) {
	return a.mem.Get(key)
}

func (a *MemoryStorageAdapter) Set(key, value []byte) error {
	return a.mem.Set(key, value)
}

func (a *MemoryStorageAdapter) Delete(key []byte) error {
	return a.mem.Delete(key)
}

func (a *MemoryStorageAdapter) GetWithContext(ctx context.Context, key []byte) ([]byte, error) {
	return a.mem.Get(key)
}

func (a *MemoryStorageAdapter) SetWithContext(ctx context.Context, key, value []byte) error {
	return a.mem.Set(key, value)
}

func (a *MemoryStorageAdapter) Batch() storage.Batch {
	return &memoryBatchAdapter{storage: a.mem}
}

func (a *MemoryStorageAdapter) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	return &memoryIteratorAdapter{storage: a.mem, opts: opts}
}

func (a *MemoryStorageAdapter) Snapshot() (storage.Snapshot, error) {
	return &memorySnapshotAdapter{data: a.mem.Snapshot()}, nil
}

func (a *MemoryStorageAdapter) Compact(start, end []byte) error {
	return nil
}

func (a *MemoryStorageAdapter) Flush() error {
	return nil
}

func (a *MemoryStorageAdapter) Close() error {
	return a.mem.Close()
}

// memoryBatchAdapter is a simple batch over memory storage.
type memoryBatchAdapter struct {
	storage *memory.MemoryStorage
	ops     []func() error
}

func (b *memoryBatchAdapter) Set(key, value []byte) error {
	b.ops = append(b.ops, func() error {
		return b.storage.Set(key, value)
	})
	return nil
}

func (b *memoryBatchAdapter) Delete(key []byte) error {
	b.ops = append(b.ops, func() error {
		return b.storage.Delete(key)
	})
	return nil
}

func (b *memoryBatchAdapter) Commit() error {
	for _, op := range b.ops {
		if err := op(); err != nil {
			return err
		}
	}
	b.ops = nil
	return nil
}

func (b *memoryBatchAdapter) Rollback() error {
	b.ops = nil
	return nil
}

func (b *memoryBatchAdapter) Close() error {
	return b.Rollback()
}

// memoryIteratorAdapter is a simple iterator over memory storage.
type memoryIteratorAdapter struct {
	storage *memory.MemoryStorage
	opts    *storage.IteratorOptions
	results [][2][]byte
	index   int
}

func (it *memoryIteratorAdapter) SeekToFirst() bool {
	var lowerBound, upperBound []byte
	if it.opts != nil {
		lowerBound = it.opts.LowerBound
		upperBound = it.opts.UpperBound
	}
	results, _ := it.storage.Scan(lowerBound, upperBound)
	it.results = results
	it.index = 0
	return len(it.results) > 0
}

func (it *memoryIteratorAdapter) SeekToLast() bool {
	var lowerBound, upperBound []byte
	if it.opts != nil {
		lowerBound = it.opts.LowerBound
		upperBound = it.opts.UpperBound
	}
	results, _ := it.storage.Scan(lowerBound, upperBound)
	it.results = results
	it.index = len(it.results) - 1
	return len(it.results) > 0
}

func (it *memoryIteratorAdapter) Seek(target []byte) bool {
	var upperBound []byte
	if it.opts != nil {
		upperBound = it.opts.UpperBound
	}
	results, _ := it.storage.Scan(target, upperBound)
	it.results = results
	it.index = 0
	return len(it.results) > 0
}

func (it *memoryIteratorAdapter) Next() bool {
	if it.index+1 < len(it.results) {
		it.index++
		return true
	}
	return false
}

func (it *memoryIteratorAdapter) Prev() bool {
	if it.index > 0 {
		it.index--
		return true
	}
	return false
}

func (it *memoryIteratorAdapter) Valid() bool {
	return it.index >= 0 && it.index < len(it.results)
}

func (it *memoryIteratorAdapter) Key() []byte {
	if it.Valid() {
		return it.results[it.index][0]
	}
	return nil
}

func (it *memoryIteratorAdapter) Value() []byte {
	if it.Valid() {
		return it.results[it.index][1]
	}
	return nil
}

func (it *memoryIteratorAdapter) Error() error {
	return nil
}

func (it *memoryIteratorAdapter) Close() error {
	it.results = nil
	return nil
}

// memorySnapshotAdapter is a simple snapshot of memory storage.
type memorySnapshotAdapter struct {
	data map[string][]byte
}

func (s *memorySnapshotAdapter) Get(key []byte) ([]byte, error) {
	if val, ok := s.data[string(key)]; ok {
		result := make([]byte, len(val))
		copy(result, val)
		return result, nil
	}
	return nil, NewKeyNotFoundError("snapshot.Get")
}

func (s *memorySnapshotAdapter) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	return &snapshotIteratorAdapter{data: s.data, opts: opts}
}

func (s *memorySnapshotAdapter) Close() error {
	s.data = nil
	return nil
}

type snapshotIteratorAdapter struct {
	data  map[string][]byte
	opts  *storage.IteratorOptions
	keys  []string
	index int
}

func (it *snapshotIteratorAdapter) SeekToFirst() bool {
	it.keys = make([]string, 0, len(it.data))
	for k := range it.data {
		it.keys = append(it.keys, k)
	}
	it.index = 0
	return len(it.keys) > 0
}

func (it *snapshotIteratorAdapter) SeekToLast() bool {
	it.SeekToFirst()
	it.index = len(it.keys) - 1
	return len(it.keys) > 0
}

func (it *snapshotIteratorAdapter) Seek(target []byte) bool {
	it.SeekToFirst()
	for i, k := range it.keys {
		if k >= string(target) {
			it.index = i
			return true
		}
	}
	return false
}

func (it *snapshotIteratorAdapter) Next() bool {
	if it.index+1 < len(it.keys) {
		it.index++
		return true
	}
	return false
}

func (it *snapshotIteratorAdapter) Prev() bool {
	if it.index > 0 {
		it.index--
		return true
	}
	return false
}

func (it *snapshotIteratorAdapter) Valid() bool {
	return it.index >= 0 && it.index < len(it.keys)
}

func (it *snapshotIteratorAdapter) Key() []byte {
	if it.Valid() {
		return []byte(it.keys[it.index])
	}
	return nil
}

func (it *snapshotIteratorAdapter) Value() []byte {
	if it.Valid() {
		return it.data[it.keys[it.index]]
	}
	return nil
}

func (it *snapshotIteratorAdapter) Error() error {
	return nil
}

func (it *snapshotIteratorAdapter) Close() error {
	it.keys = nil
	return nil
}
