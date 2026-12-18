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

	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// secretsGuardedStore is the guarded-write capability the secrets KV backend
// discovers on its store (pkg/secrets guardedKVStore).
type secretsGuardedStore interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// systemSecretsKVStore runs every operation of the secrets backend's
// platform-shard store under the system tenant.
//
// The secrets keyspace (_qb/secrets/ on the platform shard) belongs to the
// platform: the secrets service confines each caller to its own tenant by the
// tenant/<id>/ prefix it derives from the authenticated tenant before the
// backend is reached. The request context still carries the caller's tenant,
// and go-qrdb refuses the node's service identity, which lives in the system
// tenant, any operation that targets another tenant. The store therefore binds
// the system tenant, the owner of the keyspace, on each call; it changes no
// key and no tenant check of the service above it.
type systemSecretsKVStore struct {
	inner secrets.KVStoreWriter
}

// systemSecretsGuardedKVStore is systemSecretsKVStore over a store with the
// guarded verbs, which it forwards under the system tenant as well.
type systemSecretsGuardedKVStore struct {
	systemSecretsKVStore
	guarded secretsGuardedStore
}

// newSystemSecretsKVStore wraps inner so each call runs as the system tenant.
// The guarded verbs are forwarded only when inner has them, so the backend's
// capability discovery sees the same store it would see unwrapped.
func newSystemSecretsKVStore(inner secrets.KVStoreWriter) secrets.KVStoreWriter {
	base := systemSecretsKVStore{inner: inner}
	if g, ok := inner.(secretsGuardedStore); ok {
		return &systemSecretsGuardedKVStore{systemSecretsKVStore: base, guarded: g}
	}
	return &base
}

// Put stores value at key as the system tenant.
func (s *systemSecretsKVStore) Put(ctx context.Context, key string, value []byte) error {
	return s.inner.Put(tenantctx.WithSystem(ctx), key, value)
}

// Get reads key as the system tenant.
func (s *systemSecretsKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	return s.inner.Get(tenantctx.WithSystem(ctx), key)
}

// Delete removes key as the system tenant.
func (s *systemSecretsKVStore) Delete(ctx context.Context, key string) error {
	return s.inner.Delete(tenantctx.WithSystem(ctx), key)
}

// Scan iterates the pairs under prefix as the system tenant.
func (s *systemSecretsKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	return s.inner.Scan(tenantctx.WithSystem(ctx), prefix, fn)
}

// List returns the keys under prefix as the system tenant.
func (s *systemSecretsKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	return s.inner.List(tenantctx.WithSystem(ctx), prefix)
}

// PutIfAbsent forwards the guarded put as the system tenant.
func (s *systemSecretsGuardedKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.guarded.PutIfAbsent(tenantctx.WithSystem(ctx), key, value)
}

// CompareAndDelete forwards the guarded delete as the system tenant.
func (s *systemSecretsGuardedKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return s.guarded.CompareAndDelete(tenantctx.WithSystem(ctx), key, expected)
}

// CompareAndSwap forwards the guarded swap as the system tenant.
func (s *systemSecretsGuardedKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return s.guarded.CompareAndSwap(tenantctx.WithSystem(ctx), key, expected, next)
}
