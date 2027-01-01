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

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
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
