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
	"errors"
	"fmt"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// admissionFixture is one orphaned admission with every field set.
func admissionFixture() service.OrphanedTurnAdmission {
	admitted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return service.OrphanedTurnAdmission{
		TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1",
		Holder: "node-a#1f/turn-1", Node: "node-a", TurnID: "turn-1",
		AdmittedAt: admitted, ExpiresAt: admitted.Add(time.Minute),
		Unrecorded: true, HoldsEntry: true,
	}
}

// operatorBoundAdmissions answers both verbs only to an authenticated subject
// in the context, as the orchestration service does, and records what it was
// asked and by whom.
type operatorBoundAdmissions struct {
	list     *service.ListOrphanedTurnAdmissionsRequest
	clear    *service.ClearOrphanedTurnAdmissionRequest
	operator string
}

func (o *operatorBoundAdmissions) authorize(ctx context.Context) error {
	subject, ok := auth.SubjectFromContext(ctx)
	if !ok || !subject.Authenticated {
		return orchestration.ErrTurnAdmissionOperatorRequired
	}
	o.operator = subject.ID
	return nil
}

func (o *operatorBoundAdmissions) service() *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(ctx context.Context, req *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.list = req
			page, err := orchestration.ApplyPage([]orchestration.OrphanedTurnAdmission{orchestration.OrphanedTurnAdmission(admissionFixture())},
				req.Page, orchestration.OrphanedTurnAdmissionPageSpec())
			if err != nil {
				return nil, err
			}
			return &service.ListOrphanedTurnAdmissionsResponse{
				Admissions: []service.OrphanedTurnAdmission{service.OrphanedTurnAdmission(page.Items[0])},
				Total:      page.Total, Limit: page.Limit, Timestamp: admissionFixture().ExpiresAt,
			}, nil
		},
		ClearOrphanedTurnAdmissionFunc: func(ctx context.Context, req *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			if err := o.authorize(ctx); err != nil {
				return nil, err
			}
			o.clear = req
			return &service.ClearOrphanedTurnAdmissionResponse{Admission: admissionFixture(), Timestamp: admissionFixture().ExpiresAt}, nil
		},
	}
}

// refusingAdmissions answers both verbs with refusal.
func refusingAdmissions(refusal error) *mocks.MockAccountService {
	return &mocks.MockAccountService{
		ListOrphanedTurnAdmissionsFunc: func(context.Context, *service.ListOrphanedTurnAdmissionsRequest) (*service.ListOrphanedTurnAdmissionsResponse, error) {
			return nil, refusal
		},
		ClearOrphanedTurnAdmissionFunc: func(context.Context, *service.ClearOrphanedTurnAdmissionRequest) (*service.ClearOrphanedTurnAdmissionResponse, error) {
			return nil, refusal
		},
	}
}

func TestAccountServer_OrphanedAdmissionsListAndClear(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	server := newAccountServer(admissions.service())
	ctx := daemonCtx("tenant-1")
	fixture := admissionFixture()
	want := &pb.OrphanedTurnAdmission{
		TenantId: "tenant-1", AccountId: "acct-1", SessionId: "sess-1",
		Holder: "node-a#1f/turn-1", Node: "node-a", TurnId: "turn-1",
		AdmittedAtUnix: fixture.AdmittedAt.Unix(), ExpiresAtUnix: fixture.ExpiresAt.Unix(),
		Unrecorded: true, HoldsEntry: true,
	}

	list, err := server.ListOrphanedTurnAdmissions(ctx, &pb.ListOrphanedTurnAdmissionsRequest{TenantId: "tenant-1", AccountId: "acct-1"})
	if err != nil {
		t.Fatalf("ListOrphanedTurnAdmissions: %v", err)
	}
	if len(list.GetAdmissions()) != 1 || !proto.Equal(list.GetAdmissions()[0], want) || list.GetTotal() != 1 {
		t.Errorf("list = %v, want one admission %v", list, want)
	}
	if admissions.list.TenantID != "tenant-1" || admissions.list.AccountID != "acct-1" {
		t.Errorf("service asked %+v, want the named tenant and account", admissions.list)
	}

	cleared, err := server.ClearOrphanedTurnAdmission(ctx, &pb.ClearOrphanedTurnAdmissionRequest{
		TenantId: "tenant-1", AccountId: "acct-1", SessionId: "sess-1",
	})
	if err != nil {
		t.Fatalf("ClearOrphanedTurnAdmission: %v", err)
	}
	if !proto.Equal(cleared.GetAdmission(), want) || cleared.GetTimestamp() != fixture.ExpiresAt.Unix() {
		t.Errorf("clear = %v, want %v", cleared, want)
	}
	if got := *admissions.clear; got != (service.ClearOrphanedTurnAdmissionRequest{TenantID: "tenant-1", AccountID: "acct-1", SessionID: "sess-1"}) {
		t.Errorf("service asked %+v", got)
	}
	if admissions.operator != "agent-tenant-1" {
		t.Errorf("operator = %q, want the authenticated subject", admissions.operator)
	}
}

func TestAccountServer_OrphanedAdmissionsNeedASubject(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	server := newAccountServer(admissions.service())

	if _, err := server.ListOrphanedTurnAdmissions(context.Background(), &pb.ListOrphanedTurnAdmissionsRequest{TenantId: "tenant-1"}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("list: code = %v, want Unauthenticated", status.Code(err))
	}
	if _, err := server.ClearOrphanedTurnAdmission(context.Background(), &pb.ClearOrphanedTurnAdmissionRequest{
		TenantId: "tenant-1", AccountId: "acct-1", SessionId: "sess-1",
	}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("clear: code = %v, want Unauthenticated", status.Code(err))
	}
	if admissions.list != nil || admissions.clear != nil {
		t.Error("a call without a subject was served")
	}
}

func TestAccountServer_OrphanedAdmissionRefusalsMapToTheirCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{&orchestration.TurnAdmissionHolderLiveError{SessionID: "s", Node: "n"}, codes.FailedPrecondition},
		{&orchestration.TurnAdmissionNotFoundError{SessionID: "s"}, codes.NotFound},
		{fmt.Errorf("list: %w", orchestration.ErrTurnAdmissionOperatorRequired), codes.Unauthenticated},
		{fmt.Errorf("clear: %w", orchestration.ErrTurnAdmissionAuditUnavailable), codes.Unavailable},
		{fmt.Errorf("list: %w", orchestration.ErrTurnAdmissionsUnsupported), codes.Unavailable},
		{&service.AccountTurnAdmissionsNotConfiguredError{}, codes.Unavailable},
		{errors.New("store failed"), codes.Internal},
	} {
		server := newAccountServer(refusingAdmissions(tc.err))
		if _, err := server.ListOrphanedTurnAdmissions(daemonCtx("t"), &pb.ListOrphanedTurnAdmissionsRequest{TenantId: "t"}); status.Code(err) != tc.code {
			t.Errorf("list, %v: code = %v, want %v", tc.err, status.Code(err), tc.code)
		}
		if _, err := server.ClearOrphanedTurnAdmission(daemonCtx("t"), &pb.ClearOrphanedTurnAdmissionRequest{
			TenantId: "t", AccountId: "a", SessionId: "s",
		}); status.Code(err) != tc.code {
			t.Errorf("clear, %v: code = %v, want %v", tc.err, status.Code(err), tc.code)
		}
	}
}

func TestAccountServer_OrphanedAdmissionAuditRefusalHidesTheSinkError(t *testing.T) {
	writeFailed := fmt.Errorf("%w: %w", orchestration.ErrTurnAdmissionAuditUnavailable,
		errors.New("write /made/up/audit/sink.log: no space left on device"))
	server := newAccountServer(refusingAdmissions(writeFailed))

	_, err := server.ClearOrphanedTurnAdmission(daemonCtx("t"), &pb.ClearOrphanedTurnAdmissionRequest{
		TenantId: "t", AccountId: "a", SessionId: "s",
	})
	if status.Code(err) != codes.Unavailable {
		t.Errorf("code = %v, want Unavailable", status.Code(err))
	}
	if msg := status.Convert(err).Message(); msg != orchestration.ErrTurnAdmissionAuditUnavailable.Error() {
		t.Errorf("message = %q, want the refusal's text alone", msg)
	}
}

func TestAccountServer_OrphanedAdmissionsRejectBadInput(t *testing.T) {
	admissions := &operatorBoundAdmissions{}
	server := newAccountServer(admissions.service())
	ctx := daemonCtx("t")
	list := func(req *pb.ListOrphanedTurnAdmissionsRequest) error {
		_, err := server.ListOrphanedTurnAdmissions(ctx, req)
		return err
	}
	clearOne := func(req *pb.ClearOrphanedTurnAdmissionRequest) error {
		_, err := server.ClearOrphanedTurnAdmission(ctx, req)
		return err
	}
	for name, err := range map[string]error{
		"list nil":         list(nil),
		"list no tenant":   list(&pb.ListOrphanedTurnAdmissionsRequest{}),
		"list bad sort":    list(&pb.ListOrphanedTurnAdmissionsRequest{TenantId: "t", Sort: "no_such_field"}),
		"list bad limit":   list(&pb.ListOrphanedTurnAdmissionsRequest{TenantId: "t", Limit: -1}),
		"clear nil":        clearOne(nil),
		"clear no tenant":  clearOne(&pb.ClearOrphanedTurnAdmissionRequest{AccountId: "a", SessionId: "s"}),
		"clear no account": clearOne(&pb.ClearOrphanedTurnAdmissionRequest{TenantId: "t", SessionId: "s"}),
		"clear no session": clearOne(&pb.ClearOrphanedTurnAdmissionRequest{TenantId: "t", AccountId: "a"}),
	} {
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: code = %v, want InvalidArgument", name, status.Code(err))
		}
	}
	if admissions.clear != nil {
		t.Error("a clear without its names reached the service")
	}
}
