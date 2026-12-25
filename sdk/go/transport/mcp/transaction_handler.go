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

// transaction_handler.go adapts the Transaction client's Execute verb to the
// quicbaas_transaction MCP tool. The tool carries a put value as text and
// answers with rounded numbers, so a value that is not text and an ID the
// reply cannot name exactly are refused here.

package mcp

import (
	"context"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/txnconv"
)

const (
	transactionTool      = "quicbaas_transaction"
	transactionExecuteOp = "mcp.transaction.Execute"

	// maxExactID is the largest ID up to which every ID survives a tool
	// reply, whose numbers are 64-bit floating point.
	maxExactID = uint64(1) << 53
)

// transactionOpNames are the tool's names of the operation types.
var transactionOpNames = map[service.TransactionOpType]string{
	service.TransactionOpTypePut:    "put",
	service.TransactionOpTypeGet:    "get",
	service.TransactionOpTypeDelete: "delete",
}

// isMCPTransactionService reports whether the service name targets
// Transaction.
func isMCPTransactionService(service string) bool {
	return trimServiceName(service) == "Transaction"
}

// executeTransaction sends a Transaction client request to the served tool.
func (t *Transport) executeTransaction(ctx context.Context, req interface{}) (interface{}, error) {
	txn, err := txnconv.Request(transactionExecuteOp, req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{}
	if len(txn.Success) > 0 {
		if args["success"], err = transactionToolOps(txn.Success); err != nil {
			return nil, err
		}
	}
	if len(txn.Failure) > 0 {
		if args["failure"], err = transactionToolOps(txn.Failure); err != nil {
			return nil, err
		}
	}
	result, err := t.callTool(ctx, transactionTool, args)
	if err != nil {
		return nil, err
	}
	var resp service.TransactionResponse
	if err := decodeToolResult(transactionExecuteOp, result, &resp); err != nil {
		return nil, err
	}
	return txnconv.Response(transactionExecuteOp, txn, &resp)
}

// transactionToolOps converts one branch, refusing what the tool cannot carry.
func transactionToolOps(ops []*service.TransactionOp) ([]interface{}, error) {
	operations := make([]interface{}, 0, len(ops))
	for _, op := range ops {
		if op.ID > maxExactID {
			return nil, errors.NewInvalidInput(transactionExecuteOp,
				fmt.Sprintf("the ID of %s/%d is above %d and the MCP tool's reply would round it", op.EntityType, op.ID, maxExactID))
		}
		operation := map[string]interface{}{
			"op_type":     transactionOpNames[op.OpType],
			"entity_type": op.EntityType,
			"id":          strconv.FormatUint(op.ID, 10),
		}
		if op.OpType == service.TransactionOpTypePut {
			if !utf8.Valid(op.Data) {
				return nil, errors.NewInvalidInput(transactionExecuteOp,
					fmt.Sprintf("the value of put %s/%d is not valid UTF-8, which the MCP tool requires", op.EntityType, op.ID))
			}
			operation["data"] = string(op.Data)
		}
		operations = append(operations, operation)
	}
	return operations, nil
}
