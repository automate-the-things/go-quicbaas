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
)

// boundKVClient runs every call of a KV client on the context bind derives
// from the caller's, the server's own service principal
// (Server.qrdbServiceContext) for the stores the server keeps for itself, such
// as the replicated OIDC signing keys. go-xkms binds its own storage the same
// way (its qrdb storage backend's call context); that option is not part of
// the xkms SDK, so the binding is made on the client the backend is given.
type boundKVClient struct {
	kv   transport.KVClient
	bind qrdbCallContext
}

// boundGuardedKVClient is a boundKVClient over a client that carries the
// guarded write verbs. Only such a client is wrapped as one, so the wrapper
// never offers a guarded surface its transport cannot honour.
type boundGuardedKVClient struct {
	*boundKVClient
	guarded transport.GuardedKVClient
}

// newBoundKVClient wraps kv so each call runs on bind's context, keeping
// kv's guarded-write capability when it has one.
func newBoundKVClient(kv transport.KVClient, bind qrdbCallContext) transport.KVClient {
	b := &boundKVClient{kv: kv, bind: bind}
	if guarded, ok := kv.(transport.GuardedKVClient); ok {
		return &boundGuardedKVClient{boundKVClient: b, guarded: guarded}
	}
	return b
}

// Put implements transport.KVClient.
func (c *boundKVClient) Put(ctx context.Context, key string, value []byte, opts ...transport.WriteOption) error {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return err
	}
	return c.kv.Put(ctx, key, value, opts...)
}

// Get implements transport.KVClient.
func (c *boundKVClient) Get(ctx context.Context, key string, opts ...transport.ReadOption) ([]byte, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.kv.Get(ctx, key, opts...)
}

// Delete implements transport.KVClient.
func (c *boundKVClient) Delete(ctx context.Context, key string, opts ...transport.WriteOption) error {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return err
	}
	return c.kv.Delete(ctx, key, opts...)
}

// List implements transport.KVClient.
func (c *boundKVClient) List(ctx context.Context, prefix string, opts ...transport.ReadOption) ([]string, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.kv.List(ctx, prefix, opts...)
}

// Scan implements transport.KVClient.
func (c *boundKVClient) Scan(ctx context.Context, prefix string, opts ...transport.ReadOption) (map[string][]byte, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.kv.Scan(ctx, prefix, opts...)
}

// Exists implements transport.KVClient.
func (c *boundKVClient) Exists(ctx context.Context, key string, opts ...transport.ReadOption) (bool, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return false, err
	}
	return c.kv.Exists(ctx, key, opts...)
}

// PutIfAbsent implements transport.GuardedKVClient.
func (c *boundGuardedKVClient) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return false, err
	}
	return c.guarded.PutIfAbsent(ctx, key, value)
}

// CompareAndDelete implements transport.GuardedKVClient.
func (c *boundGuardedKVClient) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return false, err
	}
	return c.guarded.CompareAndDelete(ctx, key, expected)
}

// CompareAndSwap implements transport.GuardedKVClient.
func (c *boundGuardedKVClient) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return false, err
	}
	return c.guarded.CompareAndSwap(ctx, key, expected, next)
}

// boundTransactionClient runs every transaction on bind's context.
type boundTransactionClient struct {
	tx   transport.TransactionClient
	bind qrdbCallContext
}

// newBoundTransactionClient wraps tx so each transaction runs on bind's
// context. A nil tx stays nil.
func newBoundTransactionClient(tx transport.TransactionClient, bind qrdbCallContext) transport.TransactionClient {
	if tx == nil {
		return nil
	}
	return &boundTransactionClient{tx: tx, bind: bind}
}

// ExecuteTransaction implements transport.TransactionClient.
func (c *boundTransactionClient) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	ctx, err := bindCallContext(ctx, c.bind)
	if err != nil {
		return nil, err
	}
	return c.tx.ExecuteTransaction(ctx, req, opts...)
}
