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
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	quiclogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	restartedNode    = "node-a"
	restartedTenant  = "tenant-1"
	restartedSession = "sess-1"
)

// toolBackend is a node's backend whose every turn invokes one tool.
type toolBackend struct {
	orchestration.AgentBackend
}

func (toolBackend) Type() string { return "mock" }

func (toolBackend) Resume(_ context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	return &orchestration.ResumeResult{
		Session: &orchestration.Session{ID: req.SessionID}, Mode: orchestration.ResumeModeReplay}, nil
}

func (toolBackend) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	if req.EventCallback != nil {
		req.EventCallback(&orchestration.SessionEvent{
			SessionID: req.SessionID, Kind: orchestration.KindToolInvocation,
			ToolInvocation: &orchestration.ToolInvocationPayload{Name: "Read", InvocationID: req.Prompt},
		})
	}
	return &orchestration.PromptResponse{SessionID: req.SessionID,
		Content: []orchestration.ContentBlock{{Type: "text", Text: "done"}}}, nil
}

// oneNodeRegistry holds the one enrolled node.
type oneNodeRegistry struct {
	fleetregistry.FleetRegistry
	node *fleetregistry.FleetNode
}

func (r oneNodeRegistry) GetFleetNode(context.Context, string, string) (*fleetregistry.FleetNode, error) {
	return r.node, nil
}

func (r oneNodeRegistry) ListFleetNodes(context.Context, string, *fleetregistry.FleetNodeFilter) ([]*fleetregistry.FleetNode, error) {
	return []*fleetregistry.FleetNode{r.node}, nil
}

// restartedControl is the control plane's agent service with what its wiring
// sets.
type restartedControl interface {
	orchestration.AgentService
	SetSessionEventLog(orchestration.SessionEventLog)
	SetFleetRegistry(fleetregistry.FleetRegistry)
	SetRemoteBackendResolver(orchestration.RemoteBackendResolver)
	SetForgeCredentialSource(orchestration.ForgeCredentialSource)
	LoadPersistedSessions(context.Context) error
	TakeNodeRestartReport(context.Context, orchestration.NodeRestartReport) error
}

func restartControl(t *testing.T, store orchestration.AgentStore, log orchestration.SessionEventLog) restartedControl {
	t.Helper()
	service, err := orchestration.NewAgentService(store, map[string]orchestration.AgentBackend{"mock": toolBackend{}},
		quiclogger.NewAdapter(createOrchestratorGRPCTestLogger()))
	require.NoError(t, err)
	control, ok := service.(restartedControl)
	require.True(t, ok)
	control.SetSessionEventLog(log)
	return control
}

// attachRestartedNode starts the node after its restart, which runs backend
// and holds no session, and lets control load its sessions and reach it.
// enrolled is the metadata of its registration.
func attachRestartedNode(ctx context.Context, t *testing.T, control restartedControl,
	backend orchestration.AgentBackend, forwarder *fleet.EventForwarder, enrolled map[string]string) {
	t.Helper()
	logger := quiclogger.NewAdapter(createOrchestratorGRPCTestLogger())
	containers, _ := backend.(orchestration.ContainerRuntime)
	runtime, err := fleet.NewRuntime(fleet.RuntimeConfig{
		ContainerRuntime: containers,
		Backends:         map[string]orchestration.AgentBackend{"mock": backend},
		SandboxPolicy:    orchestration.SandboxPolicyOptIn, MountPolicy: &orchestration.MountPolicy{},
		Logger: logger, EventForwarder: forwarder})
	require.NoError(t, err)
	calls := bufconn.Listen(1 << 20)
	node, err := fleet.NewGRPCSpawnServer(fleet.GRPCSpawnServerDeps{
		Runtime: runtime, BindAddr: "bufnet", Logger: logger, InProcessListener: calls})
	require.NoError(t, err)
	node.SetIdentity(&orchestration.AgentIdentity{AgentID: restartedNode, TenantID: restartedTenant, Role: "worker",
		Scopes: []string{orchestration.AgentScopeRuntimeSpawn, orchestration.AgentScopeRuntimePrompt}})
	require.NoError(t, node.Start(context.Background()))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = node.Stop(stopCtx)
	})

	registration := &fleetregistry.FleetNode{ID: restartedNode, TenantID: restartedTenant, Name: restartedNode,
		Host: "bufnet", Backend: "mock", Kind: fleetregistry.FleetNodeKindDaemon, Status: fleetregistry.FleetNodeStatusRunning,
		Metadata: enrolled}
	remote, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: registration, Backend: "mock", Logger: logger, InProcessListener: calls})
	require.NoError(t, err)
	t.Cleanup(func() { _ = remote.CloseAll() })
	control.SetFleetRegistry(oneNodeRegistry{node: registration})
	control.SetRemoteBackendResolver(func(context.Context, string, string) (orchestration.AgentBackend, bool) { return remote, true })
	require.NoError(t, control.LoadPersistedSessions(ctx))
}

// startRestartedNode starts a control plane whose log holds six events of the
// session, and the node after its restart: a new runtime, which runs backend,
// and a new forwarder. The node reaches the event stream once eventsOpen is
// closed, or at once when it is nil. options configure the server of that
// stream.
func startRestartedNode(ctx context.Context, t *testing.T, backend orchestration.AgentBackend, eventsOpen <-chan struct{},
	options ...grpc.ServerOption) (restartedControl, *OrchestratorServer) {
	t.Helper()
	serverLogger := createOrchestratorGRPCTestLogger()
	logger := quiclogger.NewAdapter(serverLogger)
	kv := kvstore.NewMemory()
	log, err := orchestration.NewKVSessionEventLog(orchestration.KVSessionEventLogConfig{KVStore: kv})
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, orchestration.AppendNextSessionEvent(ctx, log, &orchestration.SessionEvent{
			SessionID: restartedSession, TenantID: restartedTenant, Kind: orchestration.KindPromptSubmitted,
			Prompt: &orchestration.PromptSubmittedPayload{Prompt: "before the restart"}}))
	}
	store := orchestration.NewAgentStore(kv)
	require.NoError(t, store.PutSession(ctx, &orchestration.SessionRecord{
		SessionID: restartedSession, TenantID: restartedTenant, Backend: "mock", HostAffinity: restartedNode,
		Persistent: true, Status: orchestration.SessionStateResumable, NodeResumePending: true}))

	control := restartControl(t, store, log)
	server := NewOrchestratorServer(control, serverLogger)

	events := bufconn.Listen(1 << 20)
	eventServer := grpc.NewServer(options...)
	pb.RegisterOrchestratorServiceServer(eventServer, server)
	go func() { _ = eventServer.Serve(events) }()
	t.Cleanup(eventServer.Stop)

	forwarder, err := fleet.NewEventForwarder(fleet.EventForwarderConfig{ServerAddr: "passthrough:///events", Logger: logger})
	require.NoError(t, err)
	forwarder.DialFn = func(dialCtx context.Context, target string) (*grpc.ClientConn, error) {
		if eventsOpen != nil {
			select {
			case <-eventsOpen:
			case <-dialCtx.Done():
				return nil, dialCtx.Err()
			}
		}
		return grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(dialCtx context.Context, _ string) (net.Conn, error) { return events.DialContext(dialCtx) }))
	}
	runCtx, cancel := context.WithCancel(context.Background())
	forwarder.Start(runCtx)
	t.Cleanup(func() {
		cancel()
		_ = forwarder.Stop(context.Background())
	})
	attachRestartedNode(ctx, t, control, backend, forwarder, nil)
	return control, server
}

// TestAttach_ShowsTheToolEventsOfASessionResumedAfterANodeRestart: the node's
// new process numbers the session's events after the ones the log holds, so
// attach shows the tool event of the first and of the next turn, and each
// prompt once.
func TestAttach_ShowsTheToolEventsOfASessionResumedAfterANodeRestart(t *testing.T) {
	ctx := orchestration.ContextWithTenant(tenantctx.WithTenant(context.Background(), restartedTenant), restartedTenant)
	control, server := startRestartedNode(ctx, t, toolBackend{}, nil)

	for _, prompt := range []string{"first", "second"} {
		_, err := control.PromptSession(ctx, &orchestration.PromptSessionRequest{SessionID: restartedSession, Prompt: prompt})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			tools, prompts := attachedTurn(ctx, t, server, prompt)
			return tools == 1 && prompts == 1
		}, 5*time.Second, 20*time.Millisecond, "attach shows no tool event of the turn %q", prompt)
	}
}

// attachedTurn counts the tool events and the prompts of one turn that attach
// delivers.
func attachedTurn(ctx context.Context, t *testing.T, server *OrchestratorServer, prompt string) (tools, prompts int) {
	t.Helper()
	for _, event := range attachedEvents(ctx, t, server) {
		switch {
		case event.ToolInvocation != nil && event.ToolInvocation.InvocationID == prompt:
			tools++
		case event.Prompt != nil && event.Prompt.Prompt == prompt:
			prompts++
		}
	}
	return tools, prompts
}

// attachedEvents returns the events of the session that attach delivers.
func attachedEvents(ctx context.Context, t *testing.T, server *OrchestratorServer) []orchestration.SessionEvent {
	t.Helper()
	stream := &fakeSubscribeStream{ctx: ctx}
	require.NoError(t, server.SubscribeSessionEvents(
		&pb.SubscribeSessionRequest{TenantId: restartedTenant, SessionId: restartedSession}, stream))
	events := make([]orchestration.SessionEvent, len(stream.sent))
	for i, envelope := range stream.sent {
		require.NoError(t, json.Unmarshal(envelope.PayloadJson, &events[i]))
	}
	return events
}
