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

package txnconv

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/transaction"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const testOp = "test.transaction.Execute"

func TestRequest(t *testing.T) {
	got, err := Request(testOp, &transaction.TxnRequest{
		Success: []transaction.TxnOp{
			{Type: transaction.TxnOpPut, EntityType: "users", Key: "18446744073709551615", Value: []byte("v")},
			{Type: transaction.TxnOpGet, EntityType: "users", Key: "7"},
			{Type: transaction.TxnOpDelete, EntityType: "users", Key: "7"},
		},
		// The same operation may appear once in each branch: one branch runs.
		Failure: []transaction.TxnOp{{Type: transaction.TxnOpDelete, EntityType: "users", Key: "7"}},
	})
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	want := &service.TransactionRequest{
		Success: []*service.TransactionOp{
			{OpType: service.TransactionOpTypePut, EntityType: "users", ID: 18446744073709551615, Data: []byte("v")},
			{OpType: service.TransactionOpTypeGet, EntityType: "users", ID: 7},
			{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 7},
		},
		Failure: []*service.TransactionOp{{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 7}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Request = %+v, want %+v", got, want)
	}
}

func TestRequest_Refused(t *testing.T) {
	success := func(ops ...transaction.TxnOp) *transaction.TxnRequest {
		return &transaction.TxnRequest{Success: ops}
	}
	put := transaction.TxnOp{Type: transaction.TxnOpPut, EntityType: "users", Key: "7", Value: []byte("v")}
	tests := []struct {
		name string
		req  interface{}
		want string
	}{
		{"nil", nil, "invalid request type"},
		{"wrong type", transaction.TxnRequest{Success: []transaction.TxnOp{put}}, "invalid request type"},
		{"nil pointer", (*transaction.TxnRequest)(nil), "invalid request type"},
		{"compare", &transaction.TxnRequest{
			Compare: []transaction.Compare{{Key: "7"}},
			Success: []transaction.TxnOp{put},
		}, "a compare carries no entity type"},
		{"no operation", success(), "at least one success or failure operation"},
		{"unknown operation type", success(transaction.TxnOp{Type: 99, EntityType: "users", Key: "7"}), "success operation 0 has an unknown type"},
		{"no entity type", success(put, transaction.TxnOp{Type: transaction.TxnOpDelete, Key: "7"}), "success operation 1 has no entity type"},
		{"key is not a number", success(transaction.TxnOp{EntityType: "users", Key: "alice"}), `key "alice" is not a decimal entity ID`},
		{"key is above uint64", success(transaction.TxnOp{EntityType: "users", Key: "18446744073709551616"}), "is not a decimal entity ID"},
		{"key is zero", success(transaction.TxnOp{EntityType: "users", Key: "0"}), `key "0" is not a decimal entity ID above 0`},
		{"repeated operation", success(put, put), "success operation 1 repeats operation 0"},
		{"repeated operation in failure", &transaction.TxnRequest{Failure: []transaction.TxnOp{put, put}}, "failure operation 1 repeats operation 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Request(testOp, tt.req)
			if !errors.IsInvalidInput(err) {
				t.Fatalf("Request = %+v, %v, want invalid input", got, err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

// Results of a two-operation branch, a put and a delete of users 7.
var (
	testRequest = &service.TransactionRequest{
		Success: []*service.TransactionOp{
			{OpType: service.TransactionOpTypePut, EntityType: "users", ID: 7, Data: []byte("v")},
			{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 7},
		},
		Failure: []*service.TransactionOp{{OpType: service.TransactionOpTypeGet, EntityType: "users", ID: 9}},
	}
	putResult    = &service.TransactionOpResponse{OpType: service.TransactionOpTypePut, EntityType: "users", ID: 7, Success: true}
	deleteResult = &service.TransactionOpResponse{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 7, Success: true}
	getResult    = &service.TransactionOpResponse{OpType: service.TransactionOpTypeGet, EntityType: "users", ID: 9, Data: []byte("found"), Success: true}
)

func TestResponse(t *testing.T) {
	putAndDelete := []transaction.TxnOpResponse{{Type: transaction.TxnOpPut}, {Type: transaction.TxnOpDelete}}
	tests := []struct {
		name string
		resp *service.TransactionResponse
		want *transaction.TxnResponse
	}{
		{
			"results in request order",
			&service.TransactionResponse{Succeeded: true, Revision: 42, Responses: []*service.TransactionOpResponse{putResult, deleteResult}},
			&transaction.TxnResponse{Succeeded: true, Revision: 42, Responses: putAndDelete},
		},
		{
			"results in reverse of the request order",
			&service.TransactionResponse{Succeeded: true, Revision: 42, Responses: []*service.TransactionOpResponse{deleteResult, putResult}},
			&transaction.TxnResponse{Succeeded: true, Revision: 42, Responses: putAndDelete},
		},
		{
			"failure branch",
			&service.TransactionResponse{Revision: 43, Responses: []*service.TransactionOpResponse{getResult}},
			&transaction.TxnResponse{Revision: 43, Responses: []transaction.TxnOpResponse{{Type: transaction.TxnOpGet, Value: []byte("found")}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Response(testOp, testRequest, tt.resp)
			if err != nil {
				t.Fatalf("Response: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Response = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResponse_Refused(t *testing.T) {
	succeeded := func(results ...*service.TransactionOpResponse) *service.TransactionResponse {
		return &service.TransactionResponse{Succeeded: true, Responses: results}
	}
	failed := &service.TransactionOpResponse{OpType: service.TransactionOpTypeDelete, EntityType: "users", ID: 7, Error: "lease lost"}
	tests := []struct {
		name string
		resp *service.TransactionResponse
		code errors.ErrorCode
		want string
	}{
		{"nil response", nil, errors.CodeInternal, "no transaction response"},
		{"nil result", succeeded(putResult, nil), errors.CodeInternal, "result 1 is empty"},
		{"result of the other branch", succeeded(putResult, getResult), errors.CodeInternal, "result 1 names no requested operation"},
		{"repeated result", succeeded(putResult, putResult), errors.CodeInternal, "result 1 repeats operation 0"},
		{"missing result", succeeded(putResult), errors.CodeInternal, "operation 1 has no result"},
		{"failed operation", succeeded(failed, putResult), errors.CodePreconditionFailed, "operation 1 failed: lease lost"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Response(testOp, testRequest, tt.resp)
			if errors.Code(err) != tt.code {
				t.Fatalf("Response = %+v, %v, want code %v", got, err, tt.code)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}
