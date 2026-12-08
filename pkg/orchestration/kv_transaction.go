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

package orchestration

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// guardedTransactor is a store's multi-key conditional write: every guard key
// must hold exactly its value, and then every put applies, in ONE atomic step.
// When any guard fails nothing is written and committed is false.
//
// It is the lower layer's own primitive (go-qrdb's transaction), never one
// assembled here out of single-key writes: a rename commits its record and its
// name under a compare on its name hold, so a rename whose hold expired and was
// taken cannot land half of itself.
type guardedTransactor interface {
	CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (committed bool, err error)
}

// ErrNoTransaction is returned when the store behind a project rename has no
// guarded transaction. The rename is refused; it is never served another way.
var ErrNoTransaction = errors.New("this store has no guarded transaction; a project rename needs one")

// CommitIfCurrent runs guards and puts as one go-qrdb transaction: each guard
// is a value-equal compare, each put an OpPut, and the failure branch is
// empty, so a failed compare writes nothing.
func CommitIfCurrent(ctx context.Context, client transport.TransactionClient, guards, puts map[string][]byte) (bool, error) {
	if client == nil {
		return false, ErrNoTransaction
	}
	req := &transport.TransactionRequest{}
	for _, key := range slices.Sorted(maps.Keys(guards)) {
		req.Compares = append(req.Compares, transport.Compare{
			Key:    []byte(key),
			Target: transport.CompareValue,
			Result: transport.CompareEqual,
			Value:  guards[key],
		})
	}
	for _, key := range slices.Sorted(maps.Keys(puts)) {
		req.SuccessOps = append(req.SuccessOps, transport.Op{
			Type:  transport.OpPut,
			Key:   []byte(key),
			Value: puts[key],
		})
	}
	resp, err := client.ExecuteTransaction(ctx, req)
	if err != nil {
		return false, err
	}
	if resp == nil {
		return false, errors.New("the transaction returned no response")
	}
	return resp.Succeeded, nil
}

// TransactionResolver returns the go-qrdb transaction client that serves ctx's
// keys, or ErrNoTransaction when that store has none.
type TransactionResolver func(ctx context.Context) (transport.TransactionClient, error)

// transactingKV adds the guarded transaction to a KV store whose other guarded
// writes it forwards unchanged. A forwarded verb the inner store lacks fails
// rather than being emulated.
type transactingKV struct {
	interfaces.KVStore
	resolve TransactionResolver
}

// WithTransactions returns kv with CommitIfCurrent served by resolve's go-qrdb
// transaction client. It is how the server hands the project store the
// transaction of the qrdb store behind kv.
func WithTransactions(kv interfaces.KVStore, resolve TransactionResolver) interfaces.KVStore {
	if kv == nil || resolve == nil {
		return kv
	}
	return &transactingKV{KVStore: kv, resolve: resolve}
}

func (k *transactingKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	if inner, ok := k.KVStore.(guardedTransactor); ok {
		return inner.CommitIfCurrent(ctx, guards, puts)
	}
	client, err := k.resolve(ctx)
	if err != nil {
		return false, err
	}
	return CommitIfCurrent(ctx, client, guards, puts)
}

func (k *transactingKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	creator, ok := k.KVStore.(guardedCreator)
	if !ok {
		return false, errors.New("this store cannot guard a create")
	}
	return creator.PutIfAbsent(ctx, key, value)
}

func (k *transactingKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	deleter, ok := k.KVStore.(guardedDeleter)
	if !ok {
		return false, errors.New("this store cannot guard a delete")
	}
	return deleter.CompareAndDelete(ctx, key, expected)
}

func (k *transactingKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	swapper, ok := k.KVStore.(guardedSwapper)
	if !ok {
		return false, errors.New("this store cannot guard a swap")
	}
	return swapper.CompareAndSwap(ctx, key, expected, next)
}

// memoryTaskKV is the package's in-process store: go-qrdb's memory KV with
// its writes and CommitIfCurrent serialized under one mutex, so a transaction
// is atomic against every other write. Single-process only, like the store it
// wraps.
type memoryTaskKV struct {
	*qrdbsdk.MemoryKVStore
	mu sync.Mutex
}

func (m *memoryTaskKV) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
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
		if !slices.Equal(got, want) {
			return false, nil
		}
	}
	for _, key := range slices.Sorted(maps.Keys(puts)) {
		if err := m.MemoryKVStore.Put(ctx, key, puts[key]); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (m *memoryTaskKV) Put(ctx context.Context, key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.Put(ctx, key, value)
}

func (m *memoryTaskKV) Delete(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.Delete(ctx, key)
}

func (m *memoryTaskKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.PutIfAbsent(ctx, key, value)
}

func (m *memoryTaskKV) PutIfAllAbsent(ctx context.Context, key string, value []byte, fences ...string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.PutIfAllAbsent(ctx, key, value, fences...)
}

func (m *memoryTaskKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.CompareAndDelete(ctx, key, expected)
}

func (m *memoryTaskKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.MemoryKVStore.CompareAndSwap(ctx, key, expected, next)
}
