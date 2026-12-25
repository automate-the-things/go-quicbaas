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
	"net"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

// admissionServer records the admission requests and answers with fixed ones.
type admissionServer struct {
	pb.UnimplementedAccountServiceServer
	list     *pb.ListOrphanedTurnAdmissionsRequest
	clear    *pb.ClearOrphanedTurnAdmissionRequest
	cleared  *pb.OrphanedTurnAdmission
	clearErr error
}

func (s *admissionServer) ListOrphanedTurnAdmissions(_ context.Context, req *pb.ListOrphanedTurnAdmissionsRequest) (*pb.ListOrphanedTurnAdmissionsResponse, error) {
	s.list = req
	next := int32(3)
	return &pb.ListOrphanedTurnAdmissionsResponse{
		Admissions: []*pb.OrphanedTurnAdmission{sampleAdmissionProto()},
		Total:      4, Limit: 2, Offset: 1, NextOffset: next,
	}, nil
}

func (s *admissionServer) ClearOrphanedTurnAdmission(_ context.Context, req *pb.ClearOrphanedTurnAdmissionRequest) (*pb.ClearOrphanedTurnAdmissionResponse, error) {
	s.clear = req
	if s.clearErr != nil {
		return nil, s.clearErr
	}
	return &pb.ClearOrphanedTurnAdmissionResponse{Admission: s.cleared}, nil
}

func sampleAdmissionProto() *pb.OrphanedTurnAdmission {
	return &pb.OrphanedTurnAdmission{
		TenantId: "t1", AccountId: "acct-1", SessionId: "sess-1", Holder: "node-a/42", Node: "node-a", TurnId: "turn-1",
		AdmittedAtUnix: 1_700_000_000, ExpiresAtUnix: 1_700_000_600, Unrecorded: true, HoldsEntry: true,
	}
}

func admissionConn(t *testing.T, srv *admissionServer) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterAccountServiceServer(server, srv)
	served := make(chan error, 1)
	go func() { served <- server.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		server.Stop()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return conn
}

func TestAccountHandler_OrphanedAdmissionsRoundTrip(t *testing.T) {
	srv := &admissionServer{cleared: sampleAdmissionProto()}
	conn := admissionConn(t, srv)
	ctx := context.Background()
	want := &account.OrphanedAdmission{
		TenantID: "t1", AccountID: "acct-1", SessionID: "sess-1", Holder: "node-a/42", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: time.Unix(1_700_000_000, 0).UTC(), ExpiresAt: time.Unix(1_700_000_600, 0).UTC(), Unrecorded: true, HoldsEntry: true,
	}

	resp, err := handleAccountListOrphanedAdmissions(ctx, conn, &account.ListOrphanedAdmissionsRequest{
		TenantID: "t1", AccountID: "acct-1",
		Params: page.Params{Limit: 2, Offset: 1, Sort: "expires_at:desc", Query: "node-a"},
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	list, ok := resp.(*account.ListOrphanedAdmissionsResponse)
	if !ok || len(list.Admissions) != 1 || !reflect.DeepEqual(list.Admissions[0], want) {
		t.Fatalf("list = %#v, want one %+v", resp, want)
	}
	if list.Total != 4 || list.Limit != 2 || list.Offset != 1 || list.NextOffset != 3 {
		t.Errorf("list lost the page envelope: %+v", list.Envelope)
	}
	if r := srv.list; r.GetTenantId() != "t1" || r.GetAccountId() != "acct-1" || r.GetLimit() != 2 ||
		r.GetOffset() != 1 || r.GetSort() != "expires_at:desc" || r.GetQ() != "node-a" {
		t.Errorf("server was asked %+v", r)
	}

	cleared, err := handleAccountClearOrphanedAdmission(ctx, conn,
		&account.ClearOrphanedAdmissionRequest{TenantID: "t1", AccountID: "acct-1", SessionID: "sess-1"})
	if err != nil || !reflect.DeepEqual(cleared, want) {
		t.Fatalf("clear = (%+v, %v), want %+v", cleared, err, want)
	}
	if r := srv.clear; r.GetTenantId() != "t1" || r.GetAccountId() != "acct-1" || r.GetSessionId() != "sess-1" {
		t.Errorf("server was asked %+v", r)
	}
}

func TestAccountHandler_ClearOrphanedAdmissionRefusals(t *testing.T) {
	srv := &admissionServer{clearErr: status.Error(codes.FailedPrecondition, "the holder is live")}
	conn := admissionConn(t, srv)
	req := &account.ClearOrphanedAdmissionRequest{TenantID: "t1", AccountID: "acct-1", SessionID: "sess-1"}

	if _, err := handleAccountClearOrphanedAdmission(context.Background(), conn, req); err == nil {
		t.Error("a refused clear must be an error")
	}
	srv.clearErr = nil
	if _, err := handleAccountClearOrphanedAdmission(context.Background(), conn, req); err == nil {
		t.Error("an answer with no admission must be an error")
	}
}
