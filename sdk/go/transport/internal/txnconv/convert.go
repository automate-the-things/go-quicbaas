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

// Package txnconv converts the transaction client's request and response to
// and from the service's, for the transports that send a transaction over the
// network.
package txnconv

import (
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/transaction"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// opTypesToService maps the client's operation types to the service's.
var opTypesToService = map[transaction.TxnOpType]service.TransactionOpType{
	transaction.TxnOpPut:    service.TransactionOpTypePut,
	transaction.TxnOpGet:    service.TransactionOpTypeGet,
	transaction.TxnOpDelete: service.TransactionOpTypeDelete,
}

// opTypesFromService maps the service's operation types to the client's.
var opTypesFromService = map[service.TransactionOpType]transaction.TxnOpType{
	service.TransactionOpTypePut:    transaction.TxnOpPut,
	service.TransactionOpTypeGet:    transaction.TxnOpGet,
	service.TransactionOpTypeDelete: transaction.TxnOpDelete,
}

// opKey identifies the operation a result belongs to: the service echoes an
// operation's type, entity type and ID on its result, not its position.
type opKey struct {
	opType     service.TransactionOpType
	entityType string
	id         uint64
}

// Request converts a transaction client request to the service's. It refuses,
// as invalid input, every request the server could not run as the client meant
// it, so that nothing is sent.
func Request(op string, req interface{}) (*service.TransactionRequest, error) {
	r, ok := req.(*transaction.TxnRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type, expected *transaction.TxnRequest")
	}
	if len(r.Compare) > 0 {
		return nil, errors.NewInvalidInput(op,
			"a compare carries no entity type, so the server cannot evaluate it")
	}
	if len(r.Success) == 0 && len(r.Failure) == 0 {
		return nil, errors.NewInvalidInput(op, "at least one success or failure operation is required")
	}
	success, err := branchToService(op, "success", r.Success)
	if err != nil {
		return nil, err
	}
	failure, err := branchToService(op, "failure", r.Failure)
	if err != nil {
		return nil, err
	}
	return &service.TransactionRequest{Success: success, Failure: failure}, nil
}

// branchToService converts the operations of one branch.
func branchToService(op, branch string, ops []transaction.TxnOp) ([]*service.TransactionOp, error) {
	out := make([]*service.TransactionOp, len(ops))
	seen := make(map[opKey]int, len(ops))
	for i, o := range ops {
		name := branch + " operation " + strconv.Itoa(i)
		opType, ok := opTypesToService[o.Type]
		if !ok {
			return nil, errors.NewInvalidInput(op, name+" has an unknown type")
		}
		if o.EntityType == "" {
			return nil, errors.NewInvalidInput(op, name+" has no entity type")
		}
		id, err := strconv.ParseUint(o.Key, 10, 64)
		if err != nil || id == 0 {
			return nil, errors.NewInvalidInput(op,
				name+" key "+strconv.Quote(o.Key)+" is not a decimal entity ID above 0")
		}
		key := opKey{opType: opType, entityType: o.EntityType, id: id}
		if first, repeated := seen[key]; repeated {
			return nil, errors.NewInvalidInput(op, name+" repeats operation "+strconv.Itoa(first)+
				", so their results could not be told apart")
		}
		seen[key] = i
		out[i] = &service.TransactionOp{OpType: opType, EntityType: o.EntityType, ID: id, Data: o.Value}
	}
	return out, nil
}

// Response converts the service's reply to req to the client's response. The
// service may return results in another order than the operations, so each is
// placed by the operation it names.
func Response(op string, req *service.TransactionRequest, resp *service.TransactionResponse) (*transaction.TxnResponse, error) {
	if resp == nil {
		return nil, errors.NewInternal(op, "the server returned no transaction response")
	}
	ops := req.Failure
	if resp.Succeeded {
		ops = req.Success
	}
	positions := make(map[opKey]int, len(ops))
	for i, o := range ops {
		positions[opKey{opType: o.OpType, entityType: o.EntityType, id: o.ID}] = i
	}

	results := make([]*service.TransactionOpResponse, len(ops))
	for i, r := range resp.Responses {
		if r == nil {
			return nil, errors.NewInternal(op, "result "+strconv.Itoa(i)+" is empty")
		}
		pos, ok := positions[opKey{opType: r.OpType, entityType: r.EntityType, id: r.ID}]
		if !ok {
			return nil, errors.NewInternal(op, "result "+strconv.Itoa(i)+" names no requested operation")
		}
		if results[pos] != nil {
			return nil, errors.NewInternal(op, "result "+strconv.Itoa(i)+" repeats operation "+strconv.Itoa(pos))
		}
		results[pos] = r
	}

	out := &transaction.TxnResponse{
		Succeeded: resp.Succeeded,
		Revision:  resp.Revision,
		Responses: make([]transaction.TxnOpResponse, len(results)),
	}
	for i, r := range results {
		if r == nil {
			return nil, errors.NewInternal(op, "operation "+strconv.Itoa(i)+" has no result")
		}
		if !r.Success {
			return nil, errors.New(errors.CodePreconditionFailed, op,
				"operation "+strconv.Itoa(i)+" failed: "+r.Error)
		}
		out.Responses[i] = transaction.TxnOpResponse{Type: opTypesFromService[r.OpType], Value: r.Data}
	}
	return out, nil
}
