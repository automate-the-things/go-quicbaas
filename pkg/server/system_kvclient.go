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

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// systemKVClient runs every operation of a platform-owned qrdb keyspace (the
// SSH key store's __sys:ssh/ prefix on the platform shard) under the system
// tenant.
//
// The caller's request context still carries the caller's tenant when a
// service reaches such a store, and go-qrdb refuses the node's service
// identity, which lives in the system tenant, an operation that targets
// another tenant. The keyspace belongs to the platform, and the service above
// it applies its own scope and owner checks before it is reached, so the
// client binds the system tenant on each call; it changes no key.
type systemKVClient struct {
	inner transport.KVClient
}

// systemGuardedKVClient is systemKVClient over a client with the guarded
// write verbs, which it forwards under the system tenant as well.
type systemGuardedKVClient struct {
	systemKVClient
	guarded transport.GuardedKVClient
}

// newSystemKVClient wraps inner so each call runs as the system tenant. The
// guarded verbs are forwarded only when inner has them, so a capability check
// on the result answers as it would on inner.
func newSystemKVClient(inner transport.KVClient) transport.KVClient {
	base := systemKVClient{inner: inner}
	if g, ok := inner.(transport.GuardedKVClient); ok {
		return &systemGuardedKVClient{systemKVClient: base, guarded: g}
	}
	return &base
}

// Put stores value at key as the system tenant.
func (c *systemKVClient) Put(ctx context.Context, key string, value []byte, opts ...transport.WriteOption) error {
	return c.inner.Put(tenantctx.WithSystem(ctx), key, value, opts...)
}

// Get reads key as the system tenant.
func (c *systemKVClient) Get(ctx context.Context, key string, opts ...transport.ReadOption) ([]byte, error) {
	return c.inner.Get(tenantctx.WithSystem(ctx), key, opts...)
}

// Delete removes key as the system tenant.
func (c *systemKVClient) Delete(ctx context.Context, key string, opts ...transport.WriteOption) error {
	return c.inner.Delete(tenantctx.WithSystem(ctx), key, opts...)
}

// List returns the keys under prefix as the system tenant.
func (c *systemKVClient) List(ctx context.Context, prefix string, opts ...transport.ReadOption) ([]string, error) {
	return c.inner.List(tenantctx.WithSystem(ctx), prefix, opts...)
}

// Scan returns the pairs under prefix as the system tenant.
func (c *systemKVClient) Scan(ctx context.Context, prefix string, opts ...transport.ReadOption) (map[string][]byte, error) {
	return c.inner.Scan(tenantctx.WithSystem(ctx), prefix, opts...)
}

// Exists reports whether key exists, as the system tenant.
func (c *systemKVClient) Exists(ctx context.Context, key string, opts ...transport.ReadOption) (bool, error) {
	return c.inner.Exists(tenantctx.WithSystem(ctx), key, opts...)
}

// PutIfAbsent forwards the guarded put as the system tenant.
func (c *systemGuardedKVClient) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return c.guarded.PutIfAbsent(tenantctx.WithSystem(ctx), key, value)
}

// CompareAndDelete forwards the guarded delete as the system tenant.
func (c *systemGuardedKVClient) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return c.guarded.CompareAndDelete(tenantctx.WithSystem(ctx), key, expected)
}

// systemTransactionClient runs every transaction of a platform-owned qrdb
// keyspace under the system tenant, for the reason systemKVClient does.
type systemTransactionClient struct {
	inner transport.TransactionClient
}

// newSystemTransactionClient wraps inner so each transaction runs as the
// system tenant.
func newSystemTransactionClient(inner transport.TransactionClient) transport.TransactionClient {
	return &systemTransactionClient{inner: inner}
}

// ExecuteTransaction runs req as the system tenant.
func (c *systemTransactionClient) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	return c.inner.ExecuteTransaction(tenantctx.WithSystem(ctx), req, opts...)
}

// CompareAndSwap forwards the guarded swap as the system tenant.
func (c *systemGuardedKVClient) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return c.guarded.CompareAndSwap(tenantctx.WithSystem(ctx), key, expected, next)
}
