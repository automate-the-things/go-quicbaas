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
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// noResumeBackend is a node's backend that cannot resume a session.
type noResumeBackend struct {
	orchestration.AgentBackend
}

func (noResumeBackend) Type() string { return "mock" }

// TestPromptSession_ANodeRestartIsAFailedPrecondition: a caller of the public
// prompt call hears that a node restart took the session's process, or that
// the session was closed for it. Such a prompt leaves nothing in the session's
// log. A session the node can resume is accepted, and its turn runs. All of it
// holds on a cluster member that never held the session, whether or not the
// caller names the backend.
func TestPromptSession_ANodeRestartIsAFailedPrecondition(t *testing.T) {
	t.Run("on the member that holds the session", func(t *testing.T) { checkRestartedPrompts(t, false) })
	t.Run("on a member that never held it", func(t *testing.T) { checkRestartedPrompts(t, true) })
}

func checkRestartedPrompts(t *testing.T, neverHeld bool) {
	t.Helper()
	active, resumable := orchestration.SessionStateActive, orchestration.SessionStateResumable
	for _, tc := range []struct {
		name       string
		persistent bool
		state      orchestration.SessionState
		backend    orchestration.AgentBackend
		reported   bool
		want       string
	}{
		{"process gone, not reported yet", false, active, toolBackend{}, false, orchestration.ErrSessionProcessGone.Error()},
		{"closed by the node's report", false, active, toolBackend{}, true, orchestration.ErrSessionClosed.Error()},
		{"not resumable on its node", true, resumable, noResumeBackend{}, false, orchestration.ErrSessionResumeUnsupported.Error()},
		{"resumable", true, resumable, toolBackend{}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := orchestration.ContextWithTenant(tenantctx.WithTenant(context.Background(), restartedTenant), restartedTenant)
			store := orchestration.NewAgentStore(kvstore.NewMemory())
			record := &orchestration.SessionRecord{
				SessionID: restartedSession, TenantID: restartedTenant, Backend: "mock", HostAffinity: restartedNode,
				Persistent: tc.persistent, Status: tc.state, NodeResumePending: tc.state == resumable}
			request := &pb.PromptSessionRequest{TenantId: restartedTenant, SessionId: restartedSession, Prompt: "still there?"}
			if neverHeld {
				request.Backend = "mock"
			} else {
				require.NoError(t, store.PutSession(ctx, record))
			}
			log := orchestration.NewMemorySessionEventLog()
			control := restartControl(t, store, log)
			attachRestartedNode(ctx, t, control, tc.backend, nil, map[string]string{
				orchestration.FleetNodePrincipalMetadataKey:    "cn-node-a",
				orchestration.FleetNodePrincipalKeyMetadataKey: "key-node-a"})
			if neverHeld {
				require.NoError(t, store.PutSession(ctx, record))
			}
			if tc.reported {
				require.NoError(t, control.TakeNodeRestartReport(ctx, orchestration.NodeRestartReport{
					TenantID: restartedTenant, SessionID: restartedSession, RunID: "run-1",
					NodePrincipal: "cn-node-a", NodeKey: "key-node-a"}))
			}
			before, err := log.LatestSequence(ctx, restartedTenant, restartedSession)
			require.NoError(t, err)

			ack, err := NewOrchestratorServer(control, createOrchestratorGRPCTestLogger()).PromptSession(ctx, request)
			if tc.want == "" {
				require.NoError(t, err)
				require.Eventually(t, func() bool {
					events, _, readErr := log.Range(ctx, restartedTenant, restartedSession, before, 0)
					return readErr == nil && turnCompleted(events, ack.GetTurnId())
				}, 10*time.Second, 10*time.Millisecond, "the accepted turn did not complete")
				return
			}
			require.Equal(t, codes.FailedPrecondition, status.Code(err), "PromptSession = %v, %v", ack, err)
			assert.Contains(t, err.Error(), tc.want)
			after, err := log.LatestSequence(ctx, restartedTenant, restartedSession)
			require.NoError(t, err)
			assert.Equal(t, before, after, "the refused prompt was appended to the session's log")
		})
	}
}

func turnCompleted(events []*orchestration.SessionEvent, turnID string) bool {
	for _, event := range events {
		if event.TurnCompleted != nil && event.TurnCompleted.TurnID == turnID {
			return true
		}
	}
	return false
}

// TestPushEvents_ARefusedReportIsPermissionDenied: the stream of a caller that
// may not make a report ends with PermissionDenied and names the session. A
// report that is only not carried out yet keeps its stream.
func TestPushEvents_ARefusedReportIsPermissionDenied(t *testing.T) {
	cert := grpcTestCert(t)
	for _, tc := range []struct {
		name   string
		tenant string
		err    error
	}{
		{"bound to another node", "tenant-1",
			&orchestration.NodeRestartReportRefusedError{SessionID: "sess-1", Reason: "bound to another node"}},
		{"caller of another tenant", "tenant-2", nil},
		{"not carried out", "tenant-1", &orchestration.AgentServiceError{
			Sentinel: orchestration.ErrAgentServiceUnavailable, Message: "store away"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &nodeRestartAgentService{
				sessionLogAgentService: sessionLogAgentService{log: orchestration.NewMemorySessionEventLog()}, err: tc.err}
			lis := bufconn.Listen(1 << 20)
			srv := grpc.NewServer(grpc.StreamInterceptor(
				func(impl any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
					return handler(impl, &callerStream{stream, tenantctx.WithTenant(mtlsPeerContext(cert), tc.tenant)})
				}))
			pb.RegisterOrchestratorServiceServer(srv, NewOrchestratorServer(svc, createOrchestratorGRPCTestLogger()))
			go func() { _ = srv.Serve(lis) }()
			t.Cleanup(srv.Stop)
			conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			stream, err := pb.NewOrchestratorServiceClient(conn).PushEvents(ctx)
			require.NoError(t, err)
			require.NoError(t, stream.Send(nodeRestartRequest(t)))
			ack, err := stream.Recv()
			if tc.name == "not carried out" {
				require.NoError(t, err)
				assert.Equal(t, orchestration.NodeRestartAckRetry, ack.GetStatus())
				return
			}
			require.Equal(t, codes.PermissionDenied, status.Code(err), "answer = %v, %v", ack, err)
			assert.True(t, orchestration.IsNodeRestartReportRefused(err, "sess-1"), "the status does not name the report")
		})
	}
}

// callerStream is a server stream of the caller ctx describes.
// TestPushEvents_TheAgentServiceTakesTheReportOfTheSessionsNode: the stream's
// interceptor binds the authenticated tenant and nothing else, and the report
// of the node the session is bound to is carried out under it.
func TestPushEvents_TheAgentServiceTakesTheReportOfTheSessionsNode(t *testing.T) {
	cert := grpcTestCert(t)
	ctx := context.Background()
	store := orchestration.NewAgentStore(kvstore.NewMemory())
	require.NoError(t, store.PutSession(ctx, &orchestration.SessionRecord{
		SessionID: restartedSession, TenantID: restartedTenant, Backend: "mock", HostAffinity: restartedNode,
		Persistent: true, Status: orchestration.SessionStateActive}))
	log := orchestration.NewMemorySessionEventLog()
	control := restartControl(t, store, log)
	control.SetFleetRegistry(oneNodeRegistry{node: &orchestration.FleetNode{
		ID: restartedNode, TenantID: restartedTenant, Name: restartedNode, Backend: "mock",
		Kind: orchestration.FleetNodeKindDaemon, Status: orchestration.FleetNodeStatusRunning,
		Metadata: map[string]string{
			orchestration.FleetNodePrincipalMetadataKey:    cert.Subject.CommonName,
			orchestration.FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(cert)}}})
	stream := &fakePushEventsStream{
		ctx:  tenantctx.WithTenant(mtlsPeerContext(cert), restartedTenant),
		reqs: []*pb.PushEventRequest{nodeRestartRequest(t)}}

	require.NoError(t, NewOrchestratorServer(control, createOrchestratorGRPCTestLogger()).PushEvents(stream))

	require.Len(t, stream.acks, 1)
	assert.Equal(t, "ok", stream.acks[0].GetStatus())
	assert.Equal(t, orchestration.NodeRestartAckTaken, stream.acks[0].GetDetail())
	record, err := store.GetSession(ctx, restartedTenant, restartedSession)
	require.NoError(t, err)
	assert.Equal(t, orchestration.SessionStateResumable, record.Status)
	assert.True(t, record.NodeResumePending)
}

type callerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *callerStream) Context() context.Context { return s.ctx }
