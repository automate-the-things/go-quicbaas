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

// servicePrincipalKVClient runs every call of one platform store's key-value
// client as the service principal. A store the platform alone owns -- the
// cluster CA's serial numbers, the OIDC signing keys and their versions --
// is driven by go-xkms with contexts quicbaas does not build, so the store
// binds the principal where it is built (servicePrincipalKV), naming its
// task there. No other client binds it: a call made through the node's
// client with no identity is refused (refuseAnonymousCall).
type servicePrincipalKVClient struct {
	inner transport.KVClient
	bind  serviceContextFunc
}

// servicePrincipalGuardedKVClient is servicePrincipalKVClient over a client
// that carries the guarded verbs. The split is made at construction so a
// wrapper never promotes a capability its transport lacks.
type servicePrincipalGuardedKVClient struct {
	servicePrincipalKVClient
	guarded transport.GuardedKVClient
}

var (
	_ transport.KVClient        = (*servicePrincipalKVClient)(nil)
	_ transport.GuardedKVClient = (*servicePrincipalGuardedKVClient)(nil)
)

// servicePrincipalKV returns kv with every call bound to the service
// principal by bind. A nil bind (no embedded node: a remote client carries
// its own credential) returns kv unchanged.
func servicePrincipalKV(kv transport.KVClient, bind serviceContextFunc) transport.KVClient {
	if bind == nil || kv == nil {
		return kv
	}
	base := servicePrincipalKVClient{inner: kv, bind: bind}
	if g, ok := kv.(transport.GuardedKVClient); ok {
		return &servicePrincipalGuardedKVClient{servicePrincipalKVClient: base, guarded: g}
	}
	return &base
}

// Put implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) Put(ctx context.Context, key string, value []byte, opts ...transport.WriteOption) error {
	bound, err := c.bind(ctx)
	if err != nil {
		return err
	}
	return c.inner.Put(bound, key, value, opts...)
}

// Get implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) Get(ctx context.Context, key string, opts ...transport.ReadOption) ([]byte, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.Get(bound, key, opts...)
}

// Delete implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) Delete(ctx context.Context, key string, opts ...transport.WriteOption) error {
	bound, err := c.bind(ctx)
	if err != nil {
		return err
	}
	return c.inner.Delete(bound, key, opts...)
}

// List implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) List(ctx context.Context, prefix string, opts ...transport.ReadOption) ([]string, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.List(bound, prefix, opts...)
}

// Scan implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) Scan(ctx context.Context, prefix string, opts ...transport.ReadOption) (map[string][]byte, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.Scan(bound, prefix, opts...)
}

// Exists implements transport.KVClient as the service principal.
func (c *servicePrincipalKVClient) Exists(ctx context.Context, key string, opts ...transport.ReadOption) (bool, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return false, err
	}
	return c.inner.Exists(bound, key, opts...)
}

// PutIfAbsent implements transport.GuardedKVClient as the service principal.
func (c *servicePrincipalGuardedKVClient) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return false, err
	}
	return c.guarded.PutIfAbsent(bound, key, value)
}

// CompareAndDelete implements transport.GuardedKVClient as the service
// principal.
func (c *servicePrincipalGuardedKVClient) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return false, err
	}
	return c.guarded.CompareAndDelete(bound, key, expected)
}

// CompareAndSwap implements transport.GuardedKVClient as the service
// principal.
func (c *servicePrincipalGuardedKVClient) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return false, err
	}
	return c.guarded.CompareAndSwap(bound, key, expected, next)
}

// servicePrincipalTransactionClient runs every transaction of one platform
// store as the service principal, beside servicePrincipalKV.
type servicePrincipalTransactionClient struct {
	inner transport.TransactionClient
	bind  serviceContextFunc
}

// servicePrincipalTransaction returns tx with every transaction bound to the
// service principal by bind; a nil bind returns tx unchanged.
func servicePrincipalTransaction(tx transport.TransactionClient, bind serviceContextFunc) transport.TransactionClient {
	if bind == nil || tx == nil {
		return tx
	}
	return &servicePrincipalTransactionClient{inner: tx, bind: bind}
}

// ExecuteTransaction implements transport.TransactionClient as the service
// principal.
func (c *servicePrincipalTransactionClient) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	bound, err := c.bind(ctx)
	if err != nil {
		return nil, err
	}
	return c.inner.ExecuteTransaction(bound, req, opts...)
}
