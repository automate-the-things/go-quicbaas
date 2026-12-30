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
	stderrors "errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// ListOrphanedTurnAdmissions handles the ListOrphanedTurnAdmissions RPC.
func (s *AccountServer) ListOrphanedTurnAdmissions(ctx context.Context, req *pb.ListOrphanedTurnAdmissionsRequest) (*pb.ListOrphanedTurnAdmissionsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	s.logger.WithField("tenant_id", req.TenantId).Debug("Processing ListOrphanedTurnAdmissions request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}

	page, err := pageFromRPC(req.GetLimit(), req.GetOffset(), req.GetSort(), req.GetQ())
	if err != nil {
		return nil, err
	}

	resp, err := s.accountSvc.ListOrphanedTurnAdmissions(ctx, &service.ListOrphanedTurnAdmissionsRequest{
		TenantID:  req.TenantId,
		AccountID: req.AccountId,
		Page:      page,
	})
	if err != nil {
		return nil, convertListError(err, convertAccountError)
	}

	admissions := make([]*pb.OrphanedTurnAdmission, 0, len(resp.Admissions))
	for _, a := range resp.Admissions {
		admissions = append(admissions, orphanedTurnAdmissionToProto(a))
	}

	return &pb.ListOrphanedTurnAdmissionsResponse{
		Admissions: admissions,
		Total:      pageInt32(resp.Total),
		Timestamp:  resp.Timestamp.Unix(),
		Limit:      pageInt32(resp.Limit),
		Offset:     pageInt32(resp.Offset),
		NextOffset: pageInt32(resp.NextOffset),
	}, nil
}

// ClearOrphanedTurnAdmission handles the ClearOrphanedTurnAdmission RPC. The
// operator the clear is audited under is the authenticated caller in ctx.
func (s *AccountServer) ClearOrphanedTurnAdmission(ctx context.Context, req *pb.ClearOrphanedTurnAdmissionRequest) (*pb.ClearOrphanedTurnAdmissionResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	s.logger.WithField("account_id", req.AccountId).Debug("Processing ClearOrphanedTurnAdmission request")

	if req.TenantId == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant_id is required")
	}
	if req.AccountId == "" {
		return nil, status.Error(codes.InvalidArgument, "account_id is required")
	}
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session_id is required")
	}

	resp, err := s.accountSvc.ClearOrphanedTurnAdmission(ctx, &service.ClearOrphanedTurnAdmissionRequest{
		TenantID:  req.TenantId,
		AccountID: req.AccountId,
		SessionID: req.SessionId,
	})
	if err != nil {
		if stderrors.Is(err, orchestration.ErrTurnAdmissionAuditUnavailable) {
			s.logger.WithFields(map[string]interface{}{
				"account_id": req.AccountId,
				"session_id": req.SessionId,
				"error":      err.Error(),
			}).Warn("turn admission clear refused: audit write failed")
		}
		return nil, convertAccountError(err)
	}

	return &pb.ClearOrphanedTurnAdmissionResponse{
		Admission: orphanedTurnAdmissionToProto(resp.Admission),
		Timestamp: resp.Timestamp.Unix(),
	}, nil
}

// orphanedTurnAdmissionToProto converts an orphaned admission to its proto
// form.
func orphanedTurnAdmissionToProto(a service.OrphanedTurnAdmission) *pb.OrphanedTurnAdmission {
	return &pb.OrphanedTurnAdmission{
		TenantId:       a.TenantID,
		AccountId:      a.AccountID,
		SessionId:      a.SessionID,
		Holder:         a.Holder,
		Node:           a.Node,
		TurnId:         a.TurnID,
		AdmittedAtUnix: unixOrZero(a.AdmittedAt),
		ExpiresAtUnix:  unixOrZero(a.ExpiresAt),
		Unrecorded:     a.Unrecorded,
		HoldsEntry:     a.HoldsEntry,
	}
}
