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

package fleet

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
)

// unitVerbTimeout bounds a unit verb, which does not end with its caller.
const unitVerbTimeout = 5 * time.Minute

// StartUnit starts one unit of this node and answers once it is ready.
func (s *GRPCSpawnServer) StartUnit(ctx context.Context, req *proto.UnitRequest) (*proto.UnitResponse, error) {
	return s.actOnUnit(ctx, "start_unit", req, true, UnitSupervisor.Start)
}

// StopUnit stops one unit of this node and answers once nothing of it runs.
func (s *GRPCSpawnServer) StopUnit(ctx context.Context, req *proto.UnitRequest) (*proto.UnitResponse, error) {
	return s.actOnUnit(ctx, "stop_unit", req, false, UnitSupervisor.Stop)
}

// RestartUnit stops one unit of this node and starts it again. No other unit
// is touched.
func (s *GRPCSpawnServer) RestartUnit(ctx context.Context, req *proto.UnitRequest) (*proto.UnitResponse, error) {
	return s.actOnUnit(ctx, "restart_unit", req, true, UnitSupervisor.Restart)
}

// ListUnits answers the report of every unit of this node, sorted by name;
// a node that supervises none answers an empty list.
func (s *GRPCSpawnServer) ListUnits(ctx context.Context, req *proto.ListUnitsRequest) (*proto.ListUnitsResponse, error) {
	begin := time.Now()
	identity, authErr := s.authorize(req.GetTenantId(), orchestration.AgentScopeRuntimeStatus)
	if authErr != nil {
		s.auditRPC(ctx, "list_units", req.GetTenantId(), "", "", authErr)
		observeRPC("list_units", authErr, begin)
		return nil, authErr
	}
	resp := &proto.ListUnitsResponse{}
	if s.units != nil {
		for _, report := range s.units.Reports() {
			resp.Units = append(resp.Units, unitReportToProto(report))
		}
	}
	s.auditRPC(ctx, "list_units", identity.TenantID, identity.AgentID, "", nil)
	observeRPC("list_units", nil, begin)
	return resp, nil
}

// actOnUnit authorizes, audits and observes one acting unit verb. starts
// tells a verb that would bring a unit up, which a draining node refuses.
func (s *GRPCSpawnServer) actOnUnit(ctx context.Context, rpc string, req *proto.UnitRequest, starts bool,
	act func(UnitSupervisor, context.Context, string) error,
) (*proto.UnitResponse, error) {
	begin := time.Now()
	// A caller that hangs up neither leaves a unit half restarted nor takes
	// the call out of the audit log.
	ctx = context.WithoutCancel(ctx)
	tenantID, nodeID := req.GetTenantId(), ""
	identity, err := s.authorize(tenantID, orchestration.AgentScopeRuntimeSpawn)
	if err == nil {
		tenantID, nodeID = identity.TenantID, identity.AgentID
		err = s.runUnitVerb(ctx, req.GetUnit(), starts, act)
	}
	s.auditSubject(ctx, rpc, tenantID, nodeID, "unit", req.GetUnit(), err)
	observeRPC(rpc, err, begin)
	if err != nil {
		return nil, err
	}
	resp := &proto.UnitResponse{}
	for _, report := range s.units.Reports() {
		if report.Unit == req.GetUnit() {
			resp.Unit = unitReportToProto(report)
		}
	}
	return resp, nil
}

// runUnitVerb runs act on the named unit and returns its gRPC status error.
// It ends at unitVerbTimeout, or when Stop's bound on the drain runs out.
func (s *GRPCSpawnServer) runUnitVerb(ctx context.Context, name string, starts bool,
	act func(UnitSupervisor, context.Context, string) error,
) error {
	if name == "" {
		return status.Error(codes.InvalidArgument, "the request names no unit")
	}
	if s.units == nil {
		return status.Error(codes.FailedPrecondition, "this node supervises no units")
	}
	if starts && s.draining.Load() {
		return status.Error(codes.Unavailable, errNodeDraining.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, unitVerbTimeout)
	defer cancel()
	defer context.AfterFunc(s.unitVerbs, cancel)()
	return mapUnitError(act(s.units, ctx, name))
}

// mapUnitError converts a supervisor's answer into its gRPC status.
func mapUnitError(err error) error {
	switch {
	case errors.Is(err, unitreport.ErrUnknownUnit):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, unitreport.ErrRefused):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		return mapRuntimeError(err)
	}
}

// unitReportToProto maps one unit report to the wire.
func unitReportToProto(in unitreport.Report) *proto.UnitReport {
	out := &proto.UnitReport{
		Unit:          in.Unit,
		Class:         in.Class,
		State:         in.State,
		Restarts:      conv.ClampIntToInt32(in.Restarts),
		ExitHookError: in.ExitHookError,
	}
	if in.LastExit != nil {
		out.LastExit = &proto.UnitExit{
			Pid:   conv.ClampIntToInt32(in.LastExit.PID),
			Cause: in.LastExit.Cause,
			At:    timestamppb.New(in.LastExit.At),
		}
	}
	return out
}
