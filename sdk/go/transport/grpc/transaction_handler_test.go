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

package grpc

import (
	"context"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/transaction"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// fakeTransactionServer serves the Transaction RPC from a fixed reply and
// records the request it received.
type fakeTransactionServer struct {
	pb.UnimplementedQuicBaaSServer
	resp     *pb.TransactionResponse
	err      error
	received *pb.TransactionRequest
}

func (f *fakeTransactionServer) Transaction(_ context.Context, req *pb.TransactionRequest) (*pb.TransactionResponse, error) {
	f.received = req
	return f.resp, f.err
}

func newTransactionClient(t *testing.T, srv *fakeTransactionServer) transaction.Client {
	t.Helper()
	hs := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterQuicBaaSServer(s, srv)
	})
	return transaction.NewClient(&Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: hs.dial(t)})
}

// TestTransactionClient_ExecuteOverGRPC drives Execute through the SDK client
// to the Transaction RPC. The server answers in the reverse of the request
// order, so the results prove they are placed by the operation they name.
func TestTransactionClient_ExecuteOverGRPC(t *testing.T) {
	srv := &fakeTransactionServer{resp: &pb.TransactionResponse{
		Succeeded: true,
		Revision:  42,
		Responses: []*pb.TransactionOpResponse{
			{OpType: pb.TransactionOpType_TRANSACTION_OP_TYPE_DELETE, EntityType: "users", Id: 8, Success: true},
			{OpType: pb.TransactionOpType_TRANSACTION_OP_TYPE_PUT, EntityType: "users", Id: 7, Success: true, Version: 3},
		},
	}}
	got, err := newTransactionClient(t, srv).Execute(context.Background(), &transaction.TxnRequest{
		Success: []transaction.TxnOp{
			{Type: transaction.TxnOpPut, EntityType: "users", Key: "7", Value: []byte(`{"n":1}`)},
			{Type: transaction.TxnOpDelete, EntityType: "users", Key: "8"},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	wantReq := &pb.TransactionRequest{Success: []*pb.TransactionOp{
		{OpType: pb.TransactionOpType_TRANSACTION_OP_TYPE_PUT, EntityType: "users", Id: 7, Data: []byte(`{"n":1}`)},
		{OpType: pb.TransactionOpType_TRANSACTION_OP_TYPE_DELETE, EntityType: "users", Id: 8},
	}}
	if !proto.Equal(srv.received, wantReq) {
		t.Errorf("server received %v, want %v", srv.received, wantReq)
	}
	want := &transaction.TxnResponse{
		Succeeded: true,
		Revision:  42,
		Responses: []transaction.TxnOpResponse{
			{Type: transaction.TxnOpPut, Value: []byte{}},
			{Type: transaction.TxnOpDelete, Value: []byte{}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestTransactionClient_CompareRefusedOverGRPC checks a transaction with a
// compare is refused before the RPC: the compare carries no entity type.
func TestTransactionClient_CompareRefusedOverGRPC(t *testing.T) {
	srv := &fakeTransactionServer{resp: &pb.TransactionResponse{}}
	_, err := newTransactionClient(t, srv).Execute(context.Background(), &transaction.TxnRequest{
		Compare: []transaction.Compare{{Key: "7", Target: transaction.CompareVersion}},
		Success: []transaction.TxnOp{{Type: transaction.TxnOpDelete, EntityType: "users", Key: "7"}},
	})
	if !errors.IsInvalidInput(err) {
		t.Errorf("err = %v, want invalid input", err)
	}
	if srv.received != nil {
		t.Errorf("the server received %v, want no request", srv.received)
	}
}

// TestTransactionClient_ServerErrorOverGRPC checks the RPC's error keeps its
// code.
func TestTransactionClient_ServerErrorOverGRPC(t *testing.T) {
	srv := &fakeTransactionServer{err: status.Error(codes.InvalidArgument, "get is not supported in a transaction")}
	_, err := newTransactionClient(t, srv).Execute(context.Background(), &transaction.TxnRequest{
		Success: []transaction.TxnOp{{Type: transaction.TxnOpGet, EntityType: "users", Key: "7"}},
	})
	if !errors.IsInvalidInput(err) {
		t.Errorf("err = %v, want invalid input", err)
	}
	if srv.received == nil {
		t.Error("the get operation did not reach the server")
	}
}
