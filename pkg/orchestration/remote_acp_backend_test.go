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

package orchestration

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

const remoteBackendBufSize = 1024 * 1024

// fakeDaemonServer is a minimal in-memory FleetRuntimeServer for exercising
// the RemoteACPBackend client path. Each RPC records call counts and returns
// the configured response / error.
type fakeDaemonServer struct {
	proto.UnimplementedFleetRuntimeServer

	spawnCalls      atomic.Int32
	promptCalls     atomic.Int32
	statusCalls     atomic.Int32
	closeCalls      atomic.Int32
	execCalls       atomic.Int32
	listModelsCalls atomic.Int32

	// lastSpawnReq captures the most recent SpawnSessionRequest the daemon
	// received so wire-level field-propagation assertions (e.g. Persistent)
	// can inspect what crossed the gRPC boundary. Guarded by spawnReqMu.
	spawnReqMu   sync.Mutex
	lastSpawnReq *proto.SpawnSessionRequest

	// The other three requests are captured for the same reason and read
	// through the accessors below: the backend name a session is served under
	// is a per-RPC field, so proving it is the requested one means reading it
	// off every RPC rather than only the first (go-quicbaas#937).
	reqMu             sync.Mutex
	lastPromptReq     *proto.PromptSessionRequest
	lastListModelsReq *proto.ListModelsRequest
	lastInferReq      *proto.InferRequest

	// inferFrames are the frames Infer streams back; nil sends one final
	// empty-delta frame so a caller that only inspects the request still
	// completes.
	inferFrames []*proto.InferResponse
	inferErr    error
	inferCalls  atomic.Int32

	spawnResp  *proto.SpawnSessionResponse
	spawnErr   error
	promptResp *proto.PromptSessionResponse
	promptErr  error
	// promptHeader is sent as the header of a Prompt answer.
	promptHeader   metadata.MD
	statusResp     *proto.SessionStatusResponse
	statusErr      error
	closeResp      *proto.CloseSessionResponse
	closeErr       error
	listModelsResp *proto.ListModelsResponse
	listModelsErr  error
}

func (f *fakeDaemonServer) Spawn(ctx context.Context, req *proto.SpawnSessionRequest) (*proto.SpawnSessionResponse, error) {
	f.spawnCalls.Add(1)
	f.spawnReqMu.Lock()
	f.lastSpawnReq = req
	f.spawnReqMu.Unlock()
	if f.spawnErr != nil {
		return nil, f.spawnErr
	}
	if f.spawnResp != nil {
		return f.spawnResp, nil
	}
	return &proto.SpawnSessionResponse{
		SessionId: "daemon-sess-1",
		Backend:   req.GetBackend(),
		Model:     req.GetModel(),
		Timestamp: timestamppb.Now(),
	}, nil
}

func (f *fakeDaemonServer) Prompt(req *proto.PromptSessionRequest, stream grpc.ServerStreamingServer[proto.PromptSessionResponse]) error {
	f.promptCalls.Add(1)
	f.reqMu.Lock()
	f.lastPromptReq = req
	f.reqMu.Unlock()
	if f.promptErr != nil {
		return f.promptErr
	}
	resp := f.promptResp
	if resp == nil {
		resp = &proto.PromptSessionResponse{
			SessionId:  req.GetSessionId(),
			Content:    []*proto.ContentBlock{{Type: "text", Text: "hello from daemon"}},
			Model:      req.GetModel(),
			StopReason: "end_turn",
			Timestamp:  timestamppb.Now(),
		}
	}
	if f.promptHeader != nil {
		if err := stream.SetHeader(f.promptHeader); err != nil {
			return err
		}
	}
	return stream.Send(resp)
}

func (f *fakeDaemonServer) Status(ctx context.Context, req *proto.SessionStatusRequest) (*proto.SessionStatusResponse, error) {
	f.statusCalls.Add(1)
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	if f.statusResp != nil {
		return f.statusResp, nil
	}
	return &proto.SessionStatusResponse{
		SessionId:     req.GetSessionId(),
		State:         proto.SessionState_SESSION_STATE_ACTIVE,
		LastActivity:  timestamppb.Now(),
		UptimeSeconds: 30,
		Timestamp:     timestamppb.Now(),
	}, nil
}

// ExecSession counts the command and answers it as run, exit 0.
func (f *fakeDaemonServer) ExecSession(_ context.Context, _ *proto.ExecSessionRequest) (*proto.ExecSessionResponse, error) {
	f.execCalls.Add(1)
	return &proto.ExecSessionResponse{}, nil
}

func (f *fakeDaemonServer) Close(ctx context.Context, req *proto.CloseSessionRequest) (*proto.CloseSessionResponse, error) {
	f.closeCalls.Add(1)
	if f.closeErr != nil {
		return nil, f.closeErr
	}
	if f.closeResp != nil {
		return f.closeResp, nil
	}
	return &proto.CloseSessionResponse{
		SessionId: req.GetSessionId(),
		Timestamp: timestamppb.Now(),
	}, nil
}

func (f *fakeDaemonServer) ListModels(ctx context.Context, req *proto.ListModelsRequest) (*proto.ListModelsResponse, error) {
	f.listModelsCalls.Add(1)
	f.reqMu.Lock()
	f.lastListModelsReq = req
	f.reqMu.Unlock()
	if f.listModelsErr != nil {
		return nil, f.listModelsErr
	}
	if f.listModelsResp != nil {
		return f.listModelsResp, nil
	}
	return &proto.ListModelsResponse{
		Backend: req.GetBackend(),
		Models:  []string{"default-model:latest"},
	}, nil
}

func (f *fakeDaemonServer) Infer(req *proto.InferRequest, stream grpc.ServerStreamingServer[proto.InferResponse]) error {
	f.inferCalls.Add(1)
	f.reqMu.Lock()
	f.lastInferReq = req
	f.reqMu.Unlock()
	if f.inferErr != nil {
		return f.inferErr
	}
	frames := f.inferFrames
	if frames == nil {
		frames = []*proto.InferResponse{{Model: req.GetModel(), Final: true}}
	}
	for _, frame := range frames {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	return nil
}

// spawnRequest returns the last SpawnSessionRequest the daemon received.
func (f *fakeDaemonServer) spawnRequest() *proto.SpawnSessionRequest {
	f.spawnReqMu.Lock()
	defer f.spawnReqMu.Unlock()
	return f.lastSpawnReq
}

// promptRequest returns the last PromptSessionRequest the daemon received.
func (f *fakeDaemonServer) promptRequest() *proto.PromptSessionRequest {
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	return f.lastPromptReq
}

// listModelsRequest returns the last ListModelsRequest the daemon received.
func (f *fakeDaemonServer) listModelsRequest() *proto.ListModelsRequest {
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	return f.lastListModelsReq
}

// inferRequest returns the last InferRequest the daemon received.
func (f *fakeDaemonServer) inferRequest() *proto.InferRequest {
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	return f.lastInferReq
}

// bufconnDaemon wires a bufconn listener + grpc.Server + fakeDaemonServer
// together. Callers get the dialer closure the backend uses to reach it.
type bufconnDaemon struct {
	lis    *bufconn.Listener
	server *grpc.Server
	svc    *fakeDaemonServer
	// clientTLS is set when the daemon serves TLS (startTLSBufconnDaemon):
	// dialer() then verifies it instead of dialing plaintext.
	clientTLS *tls.Config
}

func startBufconnDaemon(t *testing.T, svc *fakeDaemonServer) *bufconnDaemon {
	t.Helper()
	if svc == nil {
		svc = &fakeDaemonServer{}
	}
	lis := bufconn.Listen(remoteBackendBufSize)
	server := grpc.NewServer()
	proto.RegisterFleetRuntimeServer(server, svc)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(func() {
		server.Stop()
	})
	return &bufconnDaemon{lis: lis, server: server, svc: svc}
}

func (d *bufconnDaemon) dialer() func(ctx context.Context, target string) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if d.clientTLS != nil {
		creds = credentials.NewTLS(d.clientTLS)
	}
	return func(ctx context.Context, target string) (*grpc.ClientConn, error) {
		return grpc.NewClient(
			"passthrough:///"+target,
			grpc.WithTransportCredentials(creds),
			grpc.WithContextDialer(func(_ context.Context, _ string) (net.Conn, error) {
				return d.lis.Dial()
			}),
		)
	}
}

func newDaemonRegistration() *fleetregistry.FleetNode {
	return &fleetregistry.FleetNode{
		ID:       "agent-remote",
		TenantID: "tenant-a",
		Name:     "remote-daemon",
		Host:     "daemon.test:9091",
		Backend:  "acp",
		Kind:     fleetregistry.FleetNodeKindDaemon,
		Status:   fleetregistry.FleetNodeStatusRunning,
	}
}

// =============================================================================
// Constructor guards
// =============================================================================

func TestNewRemoteACPBackend_RequiresRegistration(t *testing.T) {
	t.Parallel()
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{Logger: &agentTestLogger{}})
	if !errors.Is(err, ErrRemoteBackendNoRegistration) {
		t.Fatalf("expected ErrRemoteBackendNoRegistration, got %v", err)
	}
}

func TestNewRemoteACPBackend_RequiresLogger(t *testing.T) {
	t.Parallel()
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{Registration: newDaemonRegistration(), Backend: "acp"})
	if !errors.Is(err, ErrRemoteBackendNoLogger) {
		t.Fatalf("expected ErrRemoteBackendNoLogger, got %v", err)
	}
}

func TestNewRemoteACPBackend_RequiresHost(t *testing.T) {
	t.Parallel()
	reg := newDaemonRegistration()
	reg.Host = ""
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: reg,
		Backend:      "acp",
		Logger:       &agentTestLogger{},
	})
	if !errors.Is(err, ErrRemoteBackendNoHost) {
		t.Fatalf("expected ErrRemoteBackendNoHost, got %v", err)
	}
}

func TestNewRemoteACPBackend_RejectsNonDaemonKind(t *testing.T) {
	t.Parallel()
	reg := newDaemonRegistration()
	reg.Kind = fleetregistry.FleetNodeKindContainerScript
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: reg,
		Backend:      "acp",
		Logger:       &agentTestLogger{},
	})
	if !errors.Is(err, ErrRemoteBackendNotDaemon) {
		t.Fatalf("expected ErrRemoteBackendNotDaemon, got %v", err)
	}
}

func TestNewRemoteACPBackend_AcceptsEmbeddedKind(t *testing.T) {
	t.Parallel()
	reg := newDaemonRegistration()
	reg.Kind = fleetregistry.FleetNodeKindEmbedded
	_, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: reg,
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  &stubTokenSource{},
		ConnDialer:   constructionOnlyDialer,
	})
	if err != nil {
		t.Fatalf("expected FleetNodeKindEmbedded to be accepted by NewRemoteACPBackend, got: %v", err)
	}
}

// =============================================================================
// Happy-path RPC round-trips
// =============================================================================

func TestRemoteACPBackend_SpawnRoundTrip(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	session, err := backend.Spawn(context.Background(), &SpawnRequest{
		ProjectID: "proj-1",
		WorkDir:   "/workspace",
		Model:     "claude-3.5",
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if session.ID != "daemon-sess-1" {
		t.Fatalf("session ID: got %q want daemon-sess-1", session.ID)
	}
	if daemon.svc.spawnCalls.Load() != 1 {
		t.Fatalf("expected 1 spawn call on daemon, got %d", daemon.svc.spawnCalls.Load())
	}
}

// TestRemoteACPBackend_SpawnCarriesPersistentTrue proves the Persistent flag
// survives the gRPC boundary: a SpawnRequest.Persistent=true must produce a
// proto.SpawnSessionRequest with Persistent=true on the daemon side. This is
// the wire half of the fix for "a spawned session is not found on the immediate
// prompt" — without Persistent on the wire the daemon always took the one-shot
// branch and registered no durable session.
func TestRemoteACPBackend_SpawnCarriesPersistentTrue(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	if _, err := backend.Spawn(context.Background(), &SpawnRequest{
		ProjectID:  "proj-1",
		WorkDir:    "/workspace",
		Persistent: true,
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	daemon.svc.spawnReqMu.Lock()
	got := daemon.svc.lastSpawnReq
	daemon.svc.spawnReqMu.Unlock()
	if got == nil {
		t.Fatal("daemon did not capture a spawn request")
	}
	if !got.GetPersistent() {
		t.Errorf("proto SpawnSessionRequest.Persistent = false, want true (flag dropped on the wire)")
	}
}

// TestRemoteACPBackend_SpawnCarriesExtraArgs is the SENDER side of the remote
// permission grant (go-quicbaas#218).
//
// The receiving server's own test starts from an already-populated protobuf
// request, so it cannot notice this mapping being deleted: the daemon would
// keep honouring an ExtraArgs nobody was sending. Asserting on what the fake
// daemon RECEIVES after a real Spawn is what pins the wire hop, and the wire
// hop is precisely where the grant used to be lost — a local worker getting
// --permission-mode acceptEdits while a remote one was spawned exactly the way
// the burn-in measured it.
func TestRemoteACPBackend_SpawnCarriesExtraArgs(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	if _, err := backend.Spawn(context.Background(), &SpawnRequest{
		ProjectID: "proj-1",
		WorkDir:   "/workspace",
		ExtraArgs: []string{"--permission-mode", "acceptEdits"},
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	daemon.svc.spawnReqMu.Lock()
	got := daemon.svc.lastSpawnReq
	daemon.svc.spawnReqMu.Unlock()
	if got == nil {
		t.Fatal("daemon did not capture a spawn request")
	}
	args := got.GetExtraArgs()
	if len(args) != 2 || args[0] != "--permission-mode" || args[1] != "acceptEdits" {
		t.Fatalf("proto SpawnSessionRequest.ExtraArgs = %v, want the grant the caller stated", args)
	}
}

// TestRemoteACPBackend_SpawnWithNoExtraArgsSendsNone is the negative control:
// a caller that states no argv must not acquire one on the wire.
func TestRemoteACPBackend_SpawnWithNoExtraArgsSendsNone(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	if _, err := backend.Spawn(context.Background(), &SpawnRequest{
		ProjectID: "proj-1", WorkDir: "/workspace",
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	daemon.svc.spawnReqMu.Lock()
	got := daemon.svc.lastSpawnReq
	daemon.svc.spawnReqMu.Unlock()
	if got == nil {
		t.Fatal("daemon did not capture a spawn request")
	}
	if len(got.GetExtraArgs()) != 0 {
		t.Errorf("proto SpawnSessionRequest.ExtraArgs = %v, want none", got.GetExtraArgs())
	}
}

// TestRemoteACPBackend_SpawnCarriesPersistentFalse is the negative control: a
// SpawnRequest.Persistent=false must NOT set the wire flag, preserving the
// one-shot path for callers (e.g. the autonomous control loop spawning a
// non-persistent agent role) that deliberately opt out.
func TestRemoteACPBackend_SpawnCarriesPersistentFalse(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	if _, err := backend.Spawn(context.Background(), &SpawnRequest{
		ProjectID:  "proj-1",
		WorkDir:    "/workspace",
		Persistent: false,
	}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	daemon.svc.spawnReqMu.Lock()
	got := daemon.svc.lastSpawnReq
	daemon.svc.spawnReqMu.Unlock()
	if got == nil {
		t.Fatal("daemon did not capture a spawn request")
	}
	if got.GetPersistent() {
		t.Errorf("proto SpawnSessionRequest.Persistent = true, want false")
	}
}

func TestRemoteACPBackend_PromptAccumulatesStream(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{
		promptResp: &proto.PromptSessionResponse{
			SessionId:  "sess-1",
			Content:    []*proto.ContentBlock{{Type: "text", Text: "hi"}, {Type: "text", Text: "there"}},
			Model:      "m",
			StopReason: "end_turn",
		},
	})
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	resp, err := backend.Prompt(context.Background(), &PromptRequest{
		SessionID: "sess-1",
		Prompt:    "hi",
	})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if resp.SessionID != "sess-1" {
		t.Fatalf("session ID: got %q", resp.SessionID)
	}
	if len(resp.Content) != 2 {
		t.Fatalf("expected 2 content blocks, got %d", len(resp.Content))
	}
	if resp.StopReason != "end_turn" {
		t.Fatalf("stop_reason: got %q", resp.StopReason)
	}
}

// TestRemoteACPBackend_PromptEmitsTextTheNodeDidNotForward: the text of the
// answer is an event of the turn only when the node did not say that its own
// events carried it. The answer itself holds the text either way.
func TestRemoteACPBackend_PromptEmitsTextTheNodeDidNotForward(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		header metadata.MD
		chunks int
	}{
		"the node says nothing":   {chunks: 1},
		"the node forwarded text": {header: AssistantTextForwardedHeader(), chunks: 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			daemon := startBufconnDaemon(t, &fakeDaemonServer{promptHeader: tc.header})
			backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
				Registration:      newDaemonRegistration(),
				Backend:           "acp",
				Logger:            &agentTestLogger{},
				InProcessListener: daemon.lis,
			})
			if err != nil {
				t.Fatalf("NewRemoteACPBackend: %v", err)
			}
			t.Cleanup(func() { _ = backend.CloseAll() })

			chunks := 0
			resp, err := backend.Prompt(context.Background(), &PromptRequest{
				SessionID: "sess-1", Prompt: "hi", EventCallback: func(*SessionEvent) { chunks++ }})
			if err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			if chunks != tc.chunks || resp.TextForwarded != (tc.chunks == 0) {
				t.Errorf("%d chunks, forwarded %t; want %d chunks", chunks, resp.TextForwarded, tc.chunks)
			}
			if len(resp.Content) != 1 || resp.Content[0].Text != "hello from daemon" {
				t.Errorf("the answer is %+v", resp.Content)
			}
		})
	}
}

func TestRemoteACPBackend_PromptEmptyStreamFails(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{
		promptErr: status.Error(codes.OK, ""), // nil-style; but empty body
	})
	// Override: we need an empty-but-successful stream. Use a server that
	// sends nothing and returns nil. Replace promptErr with a nil-returning
	// override via an emptyPromptServer.
	daemon.server.Stop()
	empty := startTLSBufconnDaemon(t, &emptyPromptServer{})

	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  testBearerTokenSource(),
		ConnDialer:   empty.dialer(),
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	_, err = backend.Prompt(context.Background(), &PromptRequest{Prompt: "hi"})
	if !errors.Is(err, ErrRemoteBackendEmptyStream) {
		t.Fatalf("expected ErrRemoteBackendEmptyStream, got %v", err)
	}
}

// emptyPromptServer returns an empty stream for Prompt; other methods are
// unimplemented.
type emptyPromptServer struct {
	proto.UnimplementedFleetRuntimeServer
}

func (*emptyPromptServer) Prompt(req *proto.PromptSessionRequest, stream grpc.ServerStreamingServer[proto.PromptSessionResponse]) error {
	return nil
}

func TestRemoteACPBackend_StatusRoundTrip(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	st, err := backend.Status(context.Background(), "sess-1")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.State != SessionStateActive {
		t.Fatalf("state: got %q want active", st.State)
	}
	if st.Uptime != 30 {
		t.Fatalf("uptime: got %d want 30", st.Uptime)
	}
}

func TestRemoteACPBackend_CloseRoundTrip(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	if err := backend.Close(context.Background(), "sess-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if daemon.svc.closeCalls.Load() != 1 {
		t.Fatalf("expected 1 close call, got %d", daemon.svc.closeCalls.Load())
	}
}

// =============================================================================
// Connection reuse + pool lifecycle
// =============================================================================

func TestRemoteACPBackend_ReusesConnectionAcrossCalls(t *testing.T) {
	t.Parallel()
	daemon := startTLSBufconnDaemon(t, nil)

	var dialCalls atomic.Int32
	reuseDialer := func(ctx context.Context, target string) (*grpc.ClientConn, error) {
		dialCalls.Add(1)
		return daemon.dialer()(ctx, target)
	}

	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  testBearerTokenSource(),
		ConnDialer:   reuseDialer,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	// Multiple calls against the same host should dial exactly once.
	for i := 0; i < 5; i++ {
		if _, err := backend.Spawn(context.Background(), &SpawnRequest{}); err != nil {
			t.Fatalf("Spawn[%d]: %v", i, err)
		}
	}
	if got := dialCalls.Load(); got != 1 {
		t.Fatalf("expected 1 dial, got %d", got)
	}
	if got := daemon.svc.spawnCalls.Load(); got != 5 {
		t.Fatalf("expected 5 spawn calls, got %d", got)
	}
}

func TestRemoteACPBackend_HandlesDaemonDisconnect(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	// Prime the conn pool with a good call.
	if _, err := backend.Spawn(context.Background(), &SpawnRequest{}); err != nil {
		t.Fatalf("initial Spawn: %v", err)
	}

	// Abruptly kill the daemon's server.
	daemon.server.Stop()

	// Subsequent call should surface a RemoteBackendRPCError wrapping the
	// underlying gRPC failure.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = backend.Spawn(ctx, &SpawnRequest{})
	if err == nil {
		t.Fatal("expected RPC error after daemon shutdown")
	}
	var rpcErr *RemoteBackendRPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("expected RemoteBackendRPCError, got %T: %v", err, err)
	}
}

// =============================================================================
// Nil-request validation
// =============================================================================

func TestRemoteACPBackend_SpawnNilRequest(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	_, err = backend.Spawn(context.Background(), nil)
	var ve *InputValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected InputValidationError, got %v", err)
	}
}

func TestRemoteACPBackend_PromptNilRequest(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	_, err = backend.Prompt(context.Background(), nil)
	var ve *InputValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected InputValidationError, got %v", err)
	}
}

// =============================================================================
// Capabilities / Type / ToolGuidance
// =============================================================================

func TestRemoteACPBackend_CapabilitiesAndType(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, nil)
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	caps := backend.Capabilities()
	if caps.Kind != BackendKindAgent {
		t.Fatalf("kind: got %q want %q", caps.Kind, BackendKindAgent)
	}
	if !caps.PersistentSessions {
		t.Fatal("expected persistent sessions")
	}
	if backend.Type() != "remote_acp" {
		t.Fatalf("type: got %q", backend.Type())
	}
	if backend.ToolGuidance() != "" {
		t.Fatalf("expected empty tool guidance, got %q", backend.ToolGuidance())
	}
	if backend.Registration() == nil {
		t.Fatal("expected registration pointer")
	}
}

// =============================================================================
// ListModels — proxies to the remote daemon
// =============================================================================

// TestRemoteACPBackend_ListModels_ProxiesToDaemon verifies that ListModels
// issues the ListModels RPC to the remote daemon and returns the model list.
func TestRemoteACPBackend_ListModels_ProxiesToDaemon(t *testing.T) {
	t.Parallel()

	svc := &fakeDaemonServer{
		listModelsResp: &proto.ListModelsResponse{
			Backend: "ollama",
			Models:  []string{"qwen3:1.7b", "llama3.2:1b"},
		},
	}
	daemon := startBufconnDaemon(t, svc)
	reg := newDaemonRegistration()
	reg.Backend = "ollama"
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      reg,
		Backend:           "ollama",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	models, err := backend.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels error: %v", err)
	}
	if svc.listModelsCalls.Load() != 1 {
		t.Errorf("expected 1 ListModels RPC call, got %d", svc.listModelsCalls.Load())
	}
	if len(models) != 2 {
		t.Fatalf("model count: got %d, want 2", len(models))
	}
	if models[0] != "qwen3:1.7b" {
		t.Errorf("models[0]: got %q, want %q", models[0], "qwen3:1.7b")
	}
}

// TestRemoteACPBackend_ListModels_DaemonError verifies that a daemon-side
// error is wrapped in a RemoteBackendRPCError and returned to the caller.
func TestRemoteACPBackend_ListModels_DaemonError(t *testing.T) {
	t.Parallel()

	svc := &fakeDaemonServer{
		listModelsErr: status.Error(codes.Internal, "ollama not reachable"),
	}
	daemon := startBufconnDaemon(t, svc)
	reg := newDaemonRegistration()
	reg.Backend = "ollama"
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      reg,
		Backend:           "ollama",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = backend.ListModels(ctx)
	if err == nil {
		t.Fatal("expected error from ListModels, got nil")
	}
	var rpcErr *RemoteBackendRPCError
	if !errors.As(err, &rpcErr) {
		t.Errorf("expected RemoteBackendRPCError, got %T: %v", err, err)
	}
}

// =============================================================================
// A daemon that no longer holds the session (#774)
// =============================================================================

// TestRemoteACPBackend_StatusTranslatesNotFoundToSessionNotFound is the
// regression for #774: the daemon answers codes.NotFound for a session whose
// worker container is gone, and the stall detector type-asserts for
// *SessionNotFoundError to tell "gone" from "unreachable". Wrapping the status
// in RemoteBackendRPCError made every dead remote worker permanently
// unreadable, so the job kept its lease and its slot.
func TestRemoteACPBackend_StatusTranslatesNotFoundToSessionNotFound(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{
		statusErr: status.Error(codes.NotFound, `orchestration: session not found: sess-dead`),
	})
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	st, statusErr := backend.Status(context.Background(), "sess-dead")
	if st != nil {
		t.Fatalf("a vanished session has no status, got %+v", st)
	}
	var missing *SessionNotFoundError
	if !errors.As(statusErr, &missing) || missing.SessionID != "sess-dead" {
		t.Fatalf("expected SessionNotFoundError for sess-dead, got %v", statusErr)
	}
	if !errors.Is(statusErr, ErrSessionNotFound) {
		t.Fatal("the translated error must unwrap to the package sentinel")
	}
}

// TestRemoteACPBackend_StatusKeepsEveryOtherFailureAsAnRPCError is the
// bad-input half: only NotFound is an answer. Anything else is a failure to
// reach the daemon and must stay an RPC error, or the detector would read a
// broken link as a dead agent and end live work.
func TestRemoteACPBackend_StatusKeepsEveryOtherFailureAsAnRPCError(t *testing.T) {
	t.Parallel()
	daemon := startBufconnDaemon(t, &fakeDaemonServer{
		statusErr: status.Error(codes.Unavailable, "daemon restarting"),
	})
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	st, statusErr := backend.Status(context.Background(), "sess-1")
	if st != nil {
		t.Fatalf("an unreachable daemon has no status, got %+v", st)
	}
	var missing *SessionNotFoundError
	if errors.As(statusErr, &missing) {
		t.Fatal("an unavailable daemon must not be reported as a vanished session")
	}
	var rpcErr *RemoteBackendRPCError
	if !errors.As(statusErr, &rpcErr) || rpcErr.Op != "Status" {
		t.Fatalf("expected RemoteBackendRPCError{Op: Status}, got %v", statusErr)
	}
}
