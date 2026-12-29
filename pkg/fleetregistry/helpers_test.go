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

package fleetregistry

import (
	"context"
	"errors"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// barrierWait bounds how long a concurrency test waits for its peers.
const barrierWait = 30 * time.Second

// forwardPutIfAbsent delegates a guarded create to the wrapped store.
//
// EMBEDDING interfaces.KVStore DOES NOT CARRY THIS VERB. Embedding an interface
// promotes exactly that interface's method set, and the guarded verbs are a
// separate capability discovered by type assertion — so a wrapper is silently
// NOT a guardedCreator however atomic the store inside it is, and every create
// through it would be refused. Each wrapper below therefore forwards
// explicitly. This is the cost of capability-by-assertion, and it is worth
// naming: the alternative is a wrapper that quietly loses a guarantee its
// inner store provides.
func forwardPutIfAbsent(ctx context.Context, inner interfaces.KVStore, key string, value []byte) (bool, error) {
	creator, ok := inner.(guardedCreator)
	if !ok {
		return false, errors.New("test wrapper: inner store cannot guard a create")
	}
	return creator.PutIfAbsent(ctx, key, value)
}
