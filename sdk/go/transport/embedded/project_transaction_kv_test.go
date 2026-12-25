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

package embedded

import (
	"context"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// projectTransactionKV is a TEST DOUBLE standing in for go-qrdb's
// transaction: go-qrdb's memory KV with every write and CommitIfCurrent
// serialized under one mutex, so a commit is atomic against every other
// write in the test. A project store built over it has the guarded create,
// delete and swap and the multi-key transaction a rename needs. Production
// code never builds a transaction; it uses go-qrdb's.
type projectTransactionKV struct {
	*qrdbsdk.MemoryKVStore
	mu sync.Mutex
}

func newProjectTransactionKV() *projectTransactionKV {
	return &projectTransactionKV{MemoryKVStore: qrdbsdk.NewMemoryKVStore()}
}

// CommitIfCurrent writes every put only when every guard key still holds its
// guard value; a missing guard key is a failed guard.
func (m *projectTransactionKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, want := range guards {
		got, err := m.MemoryKVStore.Get(ctx, key)
		if err != nil {
			if qerrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		if got == nil || string(got) != string(want) {
			return false, nil
		}
	}
	for key, value := range puts {
		if err := m.MemoryKVStore.Put(ctx, key, value); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *projectTransactionKV) Put(ctx context.Context, key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.Put(ctx, key, value)
}

func (m *projectTransactionKV) Delete(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.Delete(ctx, key)
}

func (m *projectTransactionKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.PutIfAbsent(ctx, key, value)
}

func (m *projectTransactionKV) PutIfAllAbsent(ctx context.Context, key string, value []byte, fences ...string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.PutIfAllAbsent(ctx, key, value, fences...)
}

func (m *projectTransactionKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.CompareAndDelete(ctx, key, expected)
}

func (m *projectTransactionKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.CompareAndSwap(ctx, key, expected, next)
}
