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
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// NewClientStore presents a go-qrdb client as the KVStore a GenericDAO reads
// and writes. The store carries the conditional writes only when the client's
// transport does; without them the DAO refuses a guarded write itself.
func NewClientStore(client *qrdbsdk.Client) qrdbsdk.KVStore {
	base := client.KVStore()
	if guarded, ok := client.KV().(transport.GuardedKVClient); ok {
		return &guardedClientStore{KVStore: base, guarded: guarded}
	}
	return base
}

// guardedClientStore forwards the conditional writes to the transport, which
// decides them in go-qrdb's state machine.
type guardedClientStore struct {
	qrdbsdk.KVStore
	guarded transport.GuardedKVClient
}

// PutIfAbsent stores value only when key is absent.
func (s *guardedClientStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.guarded.PutIfAbsent(ctx, key, value)
}

// CompareAndDelete removes key only while it still holds expected.
func (s *guardedClientStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return s.guarded.CompareAndDelete(ctx, key, expected)
}

// CompareAndSwap replaces key's value only while it still holds expected.
func (s *guardedClientStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return s.guarded.CompareAndSwap(ctx, key, expected, next)
}
