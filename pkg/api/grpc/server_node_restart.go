// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// errNodeRestartUnsupported reports an agent service that takes no node report.
var errNodeRestartUnsupported = errors.New("the agent service takes no node restart report")

// handleNodeRestartReport hands a node's report of a session its restart took
// to the agent service and answers whether it was taken.
//
// Who reports is read from the verified client certificate and the caller's
// tenant. The message names the session and the daemon run, and nothing in it
// says which node sent it.
func (s *OrchestratorServer) handleNodeRestartReport(
	ctx context.Context, req *pb.PushEventRequest, event *orchestration.SessionEvent,
) (*pb.PushEventAck, error) {
	ack := &pb.PushEventAck{SessionId: req.SessionId, Sequence: req.Sequence, Status: "rejected"}
	refuse := func(err error) (*pb.PushEventAck, error) {
		ack.Detail = err.Error()
		return ack, err
	}

	// The agent service reads the caller's tenant under its own context key, so
	// it gets the context that carries the authenticated tenant under both.
	tenantCtx, _, err := orchestratorTenant(ctx, req.TenantId)
	if err != nil {
		return refuse(&orchestration.NodeRestartReportRefusedError{
			SessionID: req.SessionId, Reason: "the caller is not of the session's tenant"})
	}
	reporter, ok := s.agentSvc.(orchestration.NodeRestartReporter)
	if !ok {
		return refuse(errNodeRestartUnsupported)
	}
	report := orchestration.NodeRestartReport{TenantID: req.TenantId, SessionID: req.SessionId}
	if event.NodeRestart != nil {
		report.RunID = event.NodeRestart.RunID
	}
	cert, err := verifiedPeerCertFromGRPC(ctx)
	if err != nil {
		return refuse(err)
	}
	if cert != nil {
		report.NodePrincipal = cert.Subject.CommonName
		report.NodeKey = qrdbsdk.ComputeSPKIThumbprint(cert)
	}

	if err := reporter.TakeNodeRestartReport(tenantCtx, report); err != nil {
		if !errors.Is(err, orchestration.ErrNodeRestartReportRefused) {
			ack.Status = orchestration.NodeRestartAckRetry
		}
		return refuse(err)
	}
	ack.Status = "ok"
	ack.Detail = orchestration.NodeRestartAckTaken
	return ack, nil
}
