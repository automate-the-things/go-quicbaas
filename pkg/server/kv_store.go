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

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// GetKVStore returns a KVStore for the given shard backed by the qrdb SDK.
// The SDK is the sole storage path for all server modes. All operations
// are routed through the ShardedClient which handles embedded or network
// transport selection internally.
//
// Panics if the qrdb SDK client has not been initialized. This is a
// programming error: the SDK must be set up during server startup before
// any component calls GetKVStore.
func (s *Server) GetKVStore(shardID uint64) interfaces.KVStore {
	if s.qrdbClient == nil {
		panic(&QRDBClientNotInitializedError{})
	}
	client, err := s.qrdbClient.ForShard(shardID)
	if err != nil {
		panic(&ShardClientError{ShardID: shardID, Cause: err})
	}
	return newSDKKVStore(client, shardID, s.qrdbServiceContext)
}

// sdkKVStore implements interfaces.KVStore by delegating through the qrdb SDK.
// It provides a clean abstraction layer between quicbaas internal components
// and the underlying storage, routing operations through the SDK client
// rather than making direct storage calls.
//
// An in-memory KVStore for tests and embedded use is NOT defined here: qrdb
// owns storage engines and re-exports them through its SDK, so pkg/kvstore
// adapts qrdbstorage.NewMemoryStorage() into the same interfaces.KVStore contract.
// Use kvstore.NewMemory() rather than adding a second implementation.
//
// The store is the server's own persistence, so every call runs on the
// context bind derives from the caller's: the server passes the hosted node's
// service principal (qrdb_service_principal.go). A bind error fails the call
// before it reaches the client.
type sdkKVStore struct {
	client  *qrdbsdk.Client
	shardID uint64
	bind    qrdbCallContext
}

func newSDKKVStore(client *qrdbsdk.Client, shardID uint64, bind qrdbCallContext) interfaces.KVStore {
	base := sdkKVStore{
		client:  client,
		shardID: shardID,
		bind:    bind,
	}
	if g, ok := client.KV().(transport.GuardedKVClient); ok {
		return &guardedSDKKVStore{sdkKVStore: base, guarded: g, tx: client.Transaction()}
	}
	return &base
}

// Put stores a key-value pair through the SDK client.
func (s *sdkKVStore) Put(ctx context.Context, key string, value []byte) error {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return err
	}
	return s.client.KV().Put(ctx, key, value)
}

// ExecuteBatch applies ops as one atomic qrdb batch on this store's shard.
func (s *sdkKVStore) ExecuteBatch(ctx context.Context, ops []transport.Op) error {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return err
	}
	_, err = s.client.Batch().ExecuteBatch(ctx, ops)
	return err
}

// guardedSDKKVStore carries the guarded verbs as EXPLICIT FORWARDS
// (go-quicbaas#120): qrdb evaluates their condition inside the storage
// engine — across every process sharing the store — which is exactly the
// arbitration capability consumers (the secrets backend among them)
// discover by type assertion. The split at construction is deliberate: a
// wrapper must never PROMOTE a capability its transport does not truly
// carry, and must never emulate one over the base verbs — so the methods
// exist only on the type returned when the transport really has them.
//
// The capability is qrdb's own transport.GuardedKVClient, which carries all
// three verbs. A narrower local interface once matched only the create and
// delete guards, so CompareAndSwap was never forwarded and every guarded edit
// against this store had nothing to call (go-quicbaas#837).
type guardedSDKKVStore struct {
	sdkKVStore
	guarded transport.GuardedKVClient
	tx      transport.TransactionClient
}

// CompareAndSwap replaces key's value with next only while it still holds
// expected, arbitrated in the store. An absent key is left absent.
func (s *guardedSDKKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return false, err
	}
	return s.guarded.CompareAndSwap(ctx, key, expected, next)
}

// CommitIfCurrent commits puts in one go-qrdb transaction that applies only
// while every guard key still holds its value. committed=false means a guard
// no longer matched and nothing was written.
func (s *guardedSDKKVStore) CommitIfCurrent(ctx context.Context, guards, puts map[string][]byte) (bool, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return false, err
	}
	return commitIfCurrent(ctx, s.tx, guards, puts)
}

// commitIfCurrent runs guards and puts as one go-qrdb transaction: each guard
// is a value-equal compare, each put an OpPut, and the failure branch is
// empty, so a failed compare writes nothing. A store with no transaction
// client refuses with kvstore.ErrNoTransaction.
func commitIfCurrent(ctx context.Context, client transport.TransactionClient, guards, puts map[string][]byte) (bool, error) {
	if client == nil {
		return false, kvstore.ErrNoTransaction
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
		return false, fmt.Errorf("guarded commit of %d keys: %w", len(puts), err)
	}
	if resp == nil {
		return false, errors.New("guarded commit: the transaction returned no response")
	}
	return resp.Succeeded, nil
}

// PutIfAbsent stores value only when key is absent, arbitrated in the store.
func (s *guardedSDKKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return false, err
	}
	return s.guarded.PutIfAbsent(ctx, key, value)
}

// CompareAndDelete removes key only while it still holds expected,
// arbitrated in the store.
func (s *guardedSDKKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return false, err
	}
	return s.guarded.CompareAndDelete(ctx, key, expected)
}

// Get retrieves a value by key through the SDK client. The SDK returns
// KeyNotFoundError when the key does not exist, which is translated to
// the quicbaas QBError with ErrNotFound code.
func (s *sdkKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return nil, err
	}
	data, err := s.client.KV().Get(ctx, key)
	if err != nil {
		var knf *transport.KeyNotFoundError
		if errors.As(err, &knf) {
			return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "kv.get"}
		}
		return nil, err
	}
	return data, nil
}

// Delete removes a key through the SDK client.
func (s *sdkKVStore) Delete(ctx context.Context, key string) error {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return err
	}
	return s.client.KV().Delete(ctx, key)
}

// Scan iterates over key-value pairs matching the given prefix through the
// SDK client. The SDK returns pairs as a map, which is sorted by key for
// deterministic iteration order before invoking the callback.
func (s *sdkKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return err
	}
	pairs, err := s.client.KV().Scan(ctx, prefix)
	if err != nil {
		return err
	}
	if len(pairs) == 0 {
		return nil
	}

	// Sort keys for deterministic iteration order.
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if err := fn(k, pairs[k]); err != nil {
			return err
		}
	}
	return nil
}

// List returns all keys matching the given prefix through the SDK client.
func (s *sdkKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return nil, err
	}
	return s.client.KV().List(ctx, prefix)
}

// Exists checks whether a key exists through the SDK client.
func (s *sdkKVStore) Exists(ctx context.Context, key string) (bool, error) {
	ctx, err := bindCallContext(ctx, s.bind)
	if err != nil {
		return false, err
	}
	return s.client.KV().Exists(ctx, key)
}

var _ interfaces.KVStore = (*sdkKVStore)(nil)
