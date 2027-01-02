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

// transaction_handler.go adapts the Transaction client's Execute verb to
// POST /api/v1/transaction. The route carries a put value as raw JSON, so a
// value that is not JSON is refused here.

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/txnconv"
)

const (
	transactionServiceName = "quicbaas.Transaction"
	transactionExecuteOp   = "rest.Transaction.Execute"
)

// transactionOpNames are the route's names of the operation types.
var transactionOpNames = map[service.TransactionOpType]string{
	service.TransactionOpTypePut:    "put",
	service.TransactionOpTypeGet:    "get",
	service.TransactionOpTypeDelete: "delete",
}

// transactionWireOp is one operation of the route's request body.
type transactionWireOp struct {
	Type       string          `json:"type"`
	EntityType string          `json:"entity_type"`
	ID         uint64          `json:"id"`
	Data       json.RawMessage `json:"data,omitempty"`
}

// transactionWireRequest is the route's request body.
type transactionWireRequest struct {
	Success []transactionWireOp `json:"success,omitempty"`
	Failure []transactionWireOp `json:"failure,omitempty"`
}

// transactionWireResult is one operation result of the route's reply.
type transactionWireResult struct {
	Type       string          `json:"type"`
	EntityType string          `json:"entity_type"`
	ID         uint64          `json:"id"`
	Data       json.RawMessage `json:"data"`
	Success    bool            `json:"success"`
	Version    uint64          `json:"version"`
	Error      string          `json:"error"`
}

// transactionWireResponse is the route's reply.
type transactionWireResponse struct {
	Succeeded bool                    `json:"succeeded"`
	Revision  uint64                  `json:"revision"`
	Responses []transactionWireResult `json:"responses"`
}

// executeTransaction sends a Transaction client request to the served route.
func (t *Transport) executeTransaction(ctx context.Context, req interface{}) (interface{}, error) {
	txn, err := txnconv.Request(transactionExecuteOp, req)
	if err != nil {
		return nil, err
	}
	var body transactionWireRequest
	if body.Success, err = transactionWireOps(txn.Success); err != nil {
		return nil, err
	}
	if body.Failure, err = transactionWireOps(txn.Failure); err != nil {
		return nil, err
	}
	var reply transactionWireResponse
	if err := t.doJSONRequestWithHeaders(ctx, http.MethodPost, "/api/v1/transaction", body, &reply, namedTenantHeaders(ctx)); err != nil {
		return nil, err
	}
	resp, err := reply.toService()
	if err != nil {
		return nil, err
	}
	return txnconv.Response(transactionExecuteOp, txn, resp)
}

// transactionWireOps converts one branch, refusing a put value the route
// cannot carry.
func transactionWireOps(ops []*service.TransactionOp) ([]transactionWireOp, error) {
	wire := make([]transactionWireOp, 0, len(ops))
	for _, op := range ops {
		w := transactionWireOp{Type: transactionOpNames[op.OpType], EntityType: op.EntityType, ID: op.ID}
		if op.OpType == service.TransactionOpTypePut {
			if !json.Valid(op.Data) {
				return nil, errors.NewInvalidInput(transactionExecuteOp,
					fmt.Sprintf("the value of put %s/%d is not valid JSON, which the REST route requires", op.EntityType, op.ID))
			}
			w.Data = op.Data
		}
		wire = append(wire, w)
	}
	return wire, nil
}

// toService converts the route's reply to the service response.
func (r *transactionWireResponse) toService() (*service.TransactionResponse, error) {
	resp := &service.TransactionResponse{
		Succeeded: r.Succeeded,
		Revision:  r.Revision,
		Responses: make([]*service.TransactionOpResponse, 0, len(r.Responses)),
	}
	for _, res := range r.Responses {
		opType, ok := transactionOpTypeOf(res.Type)
		if !ok {
			return nil, errors.New(errors.CodeInternal, transactionExecuteOp,
				fmt.Sprintf("the server answered with an unknown operation type %q", res.Type))
		}
		resp.Responses = append(resp.Responses, &service.TransactionOpResponse{
			OpType:     opType,
			EntityType: res.EntityType,
			ID:         res.ID,
			Data:       res.Data,
			Success:    res.Success,
			Version:    res.Version,
			Error:      res.Error,
		})
	}
	return resp, nil
}

// transactionOpTypeOf returns the operation type the route names name.
func transactionOpTypeOf(name string) (service.TransactionOpType, bool) {
	for opType, opName := range transactionOpNames {
		if opName == name {
			return opType, true
		}
	}
	return 0, false
}
