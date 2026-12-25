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

package mcp

import (
	"context"
	"reflect"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/transaction"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// TestTransactionMCP_Execute drives Execute through the SDK client to the
// quicbaas_transaction tool. The tool answers in the reverse of the request
// order, so the results prove they are placed by the operation they name.
func TestTransactionMCP_Execute(t *testing.T) {
	calls := 0
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_transaction",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			calls++
			want := map[string]interface{}{"success": []interface{}{
				map[string]interface{}{"op_type": "put", "entity_type": "users", "id": "9007199254740992", "data": "value"},
				map[string]interface{}{"op_type": "delete", "entity_type": "users", "id": "8"},
			}}
			if !reflect.DeepEqual(args, want) {
				t.Errorf("tool arguments = %v, want %v", args, want)
			}
		},
		// The tool answers with the service's own response type.
		rawText: string(mustMarshalJSON(&service.TransactionResponse{
			Succeeded: true,
			Revision:  42,
			Timestamp: 1700000000000000000,
			Responses: []*service.TransactionOpResponse{
				{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 8, Success: true},
				{OpType: service.TransactionOpTypePut, EntityType: "users", ID: 1 << 53, Success: true, Version: 3},
			},
		})),
	})
	defer cleanup()

	got, err := transaction.NewClient(tr).Execute(context.Background(), &transaction.TxnRequest{
		Success: []transaction.TxnOp{
			{Type: transaction.TxnOpPut, EntityType: "users", Key: "9007199254740992", Value: []byte("value")},
			{Type: transaction.TxnOpDelete, EntityType: "users", Key: "8", Value: []byte("ignored")},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := &transaction.TxnResponse{
		Succeeded: true,
		Revision:  42,
		Responses: []transaction.TxnOpResponse{{Type: transaction.TxnOpPut}, {Type: transaction.TxnOpDelete}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
	if calls != 1 {
		t.Errorf("tool calls = %d, want 1", calls)
	}
}

// TestTransactionMCP_FailureBranch checks the failure branch is sent under its
// own name and its result is read back.
func TestTransactionMCP_FailureBranch(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_transaction",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			want := map[string]interface{}{"failure": []interface{}{
				map[string]interface{}{"op_type": "get", "entity_type": "users", "id": "9"},
			}}
			if !reflect.DeepEqual(args, want) {
				t.Errorf("tool arguments = %v, want %v", args, want)
			}
		},
		rawText: string(mustMarshalJSON(&service.TransactionResponse{
			Revision: 43,
			Responses: []*service.TransactionOpResponse{
				{OpType: service.TransactionOpTypeGet, EntityType: "users", ID: 9, Data: []byte("found"), Success: true},
			},
		})),
	})
	defer cleanup()

	got, err := transaction.NewClient(tr).Execute(context.Background(), &transaction.TxnRequest{
		Failure: []transaction.TxnOp{{Type: transaction.TxnOpGet, EntityType: "users", Key: "9"}},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := &transaction.TxnResponse{
		Revision:  43,
		Responses: []transaction.TxnOpResponse{{Type: transaction.TxnOpGet, Value: []byte("found")}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestTransactionMCP_RefusedBeforeAnyCall checks what the tool cannot carry is
// refused before the tool is called.
func TestTransactionMCP_RefusedBeforeAnyCall(t *testing.T) {
	put := func(key, value string) []transaction.TxnOp {
		return []transaction.TxnOp{{Type: transaction.TxnOpPut, EntityType: "users", Key: key, Value: []byte(value)}}
	}
	tests := []struct {
		name string
		req  *transaction.TxnRequest
	}{
		{"compare", &transaction.TxnRequest{Compare: []transaction.Compare{{Key: "7"}}, Success: put("7", "v")}},
		{"id above 2^53", &transaction.TxnRequest{Success: put("9007199254740993", "v")}},
		{"put value is not UTF-8", &transaction.TxnRequest{Success: put("7", "\xff\xfe")}},
		{"put value is not UTF-8 in failure", &transaction.TxnRequest{Success: put("7", "v"), Failure: put("7", "\xff")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_transaction",
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					t.Errorf("a refused transaction reached the tool: %v", args)
				},
			})
			defer cleanup()
			_, err := transaction.NewClient(tr).Execute(context.Background(), tt.req)
			if !errors.IsInvalidInput(err) {
				t.Errorf("err = %v, want invalid input", err)
			}
		})
	}
}

// TestTransactionMCP_NoResult checks an empty tool reply is an error, not a
// transaction reported as committed.
func TestTransactionMCP_NoResult(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: "quicbaas_transaction", rawText: "null"})
	defer cleanup()
	_, err := transaction.NewClient(tr).Execute(context.Background(), &transaction.TxnRequest{
		Success: []transaction.TxnOp{{Type: transaction.TxnOpDelete, EntityType: "users", Key: "7"}},
	})
	if errors.Code(err) != errors.CodeInternal {
		t.Errorf("err = %v, want an internal error", err)
	}
}
