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
	"encoding/json"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// nodeRestartAgentService records the reports it is handed and answers err.
type nodeRestartAgentService struct {
	sessionLogAgentService
	err     error
	reports []orchestration.NodeRestartReport
}

func (m *nodeRestartAgentService) TakeNodeRestartReport(_ context.Context, report orchestration.NodeRestartReport) error {
	m.reports = append(m.reports, report)
	return m.err
}

// nodeRestartRequest is a report whose payload also claims to come from
// another node, which nothing may believe.
func nodeRestartRequest(t *testing.T) *pb.PushEventRequest {
	t.Helper()
	payload, err := json.Marshal(&orchestration.SessionEvent{
		Kind:        orchestration.KindSessionProcessGone,
		Source:      "agent:some-other-node",
		NodeRestart: &orchestration.NodeRestartPayload{RunID: "run-1"},
	})
	require.NoError(t, err)
	return &pb.PushEventRequest{SessionId: "sess-1", TenantId: "tenant-1", PayloadJson: payload}
}

// TestHandlePushEvent_NodeRestartReport: the node is known by the certificate
// of the connection, the answer says whether the report was taken, and the
// report leaves no entry in the session's log.
func TestHandlePushEvent_NodeRestartReport(t *testing.T) {
	cert := grpcTestCert(t)
	node := tenantctx.WithTenant(mtlsPeerContext(cert), "tenant-1")
	refused := &orchestration.NodeRestartReportRefusedError{SessionID: "sess-1", Reason: "bound to another node"}
	cases := []struct {
		name       string
		ctx        context.Context
		err        error
		wantStatus string
		wantDetail string
		wantCalls  int
	}{
		{"taken", node, nil, "ok", orchestration.NodeRestartAckTaken, 1},
		{"refused", node, refused, "rejected", refused.Error(), 1},
		{"not carried out", node, errors.New("store away"), orchestration.NodeRestartAckRetry, "store away", 1},
		{"caller of another tenant", tenantctx.WithTenant(mtlsPeerContext(cert), "tenant-2"), nil, "rejected", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := orchestration.NewMemorySessionEventLog()
			svc := &nodeRestartAgentService{sessionLogAgentService: sessionLogAgentService{log: log}, err: tc.err}
			srv := NewOrchestratorServer(svc, createOrchestratorGRPCTestLogger())

			ack, err := srv.handlePushEvent(tc.ctx, log, nodeRestartRequest(t))
			assert.Equal(t, tc.wantStatus == "ok", err == nil, "err = %v", err)
			assert.Equal(t, tc.wantStatus, ack.Status)
			if tc.wantDetail != "" {
				assert.Equal(t, tc.wantDetail, ack.Detail)
			}
			require.Len(t, svc.reports, tc.wantCalls)
			if tc.wantCalls == 1 {
				assert.Equal(t, orchestration.NodeRestartReport{
					TenantID: "tenant-1", SessionID: "sess-1", RunID: "run-1",
					NodePrincipal: cert.Subject.CommonName,
					NodeKey:       qrdbsdk.ComputeSPKIThumbprint(cert),
				}, svc.reports[0])
			}
			latest, latestErr := log.LatestSequence(context.Background(), "tenant-1", "sess-1")
			require.NoError(t, latestErr)
			assert.Zero(t, latest, "the report was appended to the session's log")
		})
	}
}

// TestConvertOrchestratorError_NodeRestart: a session a node restart took is
// the caller's condition, never an internal error or an unknown session.
func TestConvertOrchestratorError_NodeRestart(t *testing.T) {
	cases := map[codes.Code]error{
		codes.PermissionDenied: &orchestration.NodeRestartReportRefusedError{SessionID: "s", Reason: "r"},
	}
	for want, err := range cases {
		assert.Equal(t, want, status.Code(convertOrchestratorError(err)))
	}
	for _, err := range []error{
		&orchestration.SessionProcessGoneError{SessionID: "s", Host: "h"},
		&orchestration.SessionResumeUnsupportedError{Backend: "b", SessionID: "s", Reason: "the node restarted"},
	} {
		converted := convertOrchestratorError(err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(converted))
		assert.Contains(t, converted.Error(), err.Error())
	}
}
