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

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/cas"
)

// catalogBatchTransactor commits the object catalog's batches through the
// qrdb batch plane.
//
// A standalone qrdb node may serve no transaction plane, but its batch plane
// applies a list of ops all together or not at all. cas.LocalTransactor
// writes op by op, so a failed batch through it can leave a catalog entry
// committed without its index keys. The catalog sends only unconditional
// SuccessOps, so an atomic batch is all it needs; any request that carries a
// compare or a failure branch is refused rather than applied without its
// guard.
type catalogBatchTransactor struct {
	batch transport.BatchClient
}

var _ cas.Transactor = (*catalogBatchTransactor)(nil)

// ExecuteTransaction applies req.SuccessOps as one atomic batch.
func (c *catalogBatchTransactor) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	if req == nil {
		return nil, errors.New("object catalog: batch: nil transaction request")
	}
	if len(req.Compares) > 0 || len(req.FailureOps) > 0 {
		return nil, errors.New("object catalog: batch: conditional transactions are not supported without the qrdb transaction plane")
	}
	if len(req.SuccessOps) == 0 {
		return &transport.TransactionResponse{Succeeded: true}, nil
	}
	if _, err := c.batch.ExecuteBatch(ctx, req.SuccessOps, opts...); err != nil {
		return nil, fmt.Errorf("object catalog: batch: %w", err)
	}
	return &transport.TransactionResponse{Succeeded: true}, nil
}
