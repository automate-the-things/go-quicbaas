package fleet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// resumingBackend records what it was asked to resume and holds the sessions
// it resumed.
type resumingBackend struct {
	*spawnBackend
	asked []*orchestration.ResumeRequest
	err   error
	held  []string
}

func (b *resumingBackend) Resume(
	ctx context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	b.asked = append(b.asked, req)
	if b.err != nil {
		return nil, b.err
	}
	b.held = append(b.held, req.SessionID)
	return &orchestration.ResumeResult{
		Session: &orchestration.Session{
			ID: req.SessionID, Model: req.Spawn.Model, ContainerID: "ctr-2",
			AccountID: "acct-1", AccountGeneration: 2, CredentialLeaseID: "lease-2", ReservationID: "res-2",
		},
		Mode:          orchestration.ResumeModeReplay,
		ReplayedTurns: len(req.Transcript.Turns),
		OmittedTurns:  req.Transcript.Omitted,
	}, nil
}

func (b *resumingBackend) HoldsSession(sessionID string) bool {
	return slices.Contains(b.held, sessionID)
}

func resumeTranscript() *orchestration.ReplayTranscript {
	return &orchestration.ReplayTranscript{
		SessionID: "ses-1", SystemPrompt: "be brief", Omitted: 3,
		Turns: []orchestration.ReplayTurn{
			{Role: orchestration.ReplayRoleUser, Text: "capital of France?"},
			{Role: orchestration.ReplayRoleAssistant, Text: "Paris"},
		},
	}
}

// mountDirs makes the directories sentinelSpawnRequest names.
func mountDirs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"workdir", "mount"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return root
}

// TestResumeSession_CrossesTheRemoteBoundary: the node's backend receives the
// session's ID, its whole spawn configuration and its transcript, and the
// control plane receives what the node made of it.
func TestResumeSession_CrossesTheRemoteBoundary(t *testing.T) {
	t.Parallel()
	root := mountDirs(t)
	backend := &resumingBackend{spawnBackend: &spawnBackend{}}
	remote, cleanup := newContractBoundary(t, backend,
		&orchestration.MountPolicy{AllowedRoots: []string{root}}, &fakeContainerRuntime{available: true}, nil)
	defer cleanup()

	spawn := sentinelSpawnRequest(root)
	want := *spawn
	want.ReplacesSessionID = "ses-1"
	request := &orchestration.ResumeRequest{SessionID: "ses-1", Spawn: spawn, Transcript: resumeTranscript()}
	result, err := remote.Resume(context.Background(), request)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(backend.asked) != 1 || backend.asked[0].SessionID != "ses-1" {
		t.Fatalf("the backend was asked %d times: %+v", len(backend.asked), backend.asked)
	}
	if got := backend.asked[0].Transcript; !reflect.DeepEqual(got, resumeTranscript()) {
		t.Errorf("transcript = %+v, want %+v", got, resumeTranscript())
	}
	skipped := map[string]bool{}
	for name := range spawnRequestProvisionedOnTheDaemon {
		skipped[name] = true
	}
	denied := map[string]string{}
	for name, why := range spawnRequestNotOnTheWire {
		if name != "ReplacesSessionID" {
			denied[name] = why
		}
	}
	compareFields(t, "SpawnRequest", reflect.ValueOf(want), reflect.ValueOf(*backend.asked[0].Spawn), denied, skipped)

	if result.Mode != orchestration.ResumeModeReplay || result.ReplayedTurns != 2 || result.OmittedTurns != 3 {
		t.Errorf("result = %+v, want a replay of 2 turns with 3 omitted", result)
	}
	session := result.Session
	if session.ID != "ses-1" || session.ContainerID != "ctr-2" || session.AccountGeneration != 2 ||
		session.CredentialLeaseID != "lease-2" || session.ReservationID != "res-2" {
		t.Errorf("session = %+v, want what the node reported", session)
	}

	// The node runs the session now, so a second resume starts nothing.
	_, err = remote.Resume(context.Background(), request)
	var live *orchestration.SessionAlreadyLiveError
	if !errors.As(err, &live) || len(backend.asked) != 1 {
		t.Errorf("second resume = %v after %d starts, want *SessionAlreadyLiveError and 1", err, len(backend.asked))
	}
}

// TestResumeSession_ABackendThatCannotIsUnsupported: the typed error carries
// the reason, whether the backend has no Resume or refuses this session.
func TestResumeSession_ABackendThatCannotIsUnsupported(t *testing.T) {
	t.Parallel()
	refusing := &resumingBackend{spawnBackend: &spawnBackend{}, err: &orchestration.SessionResumeUnsupportedError{
		Backend: "acp", SessionID: "ses-1", Reason: "this session cannot be reconstituted"}}
	for reason, backend := range map[string]orchestration.AgentBackend{
		"does not implement session resume":    &spawnBackend{},
		"this session cannot be reconstituted": refusing,
	} {
		remote, cleanup := newContractBoundary(t, backend, &orchestration.MountPolicy{}, nil, nil)
		_, err := remote.Resume(context.Background(), &orchestration.ResumeRequest{
			SessionID: "ses-1", Spawn: &orchestration.SpawnRequest{Persistent: true}, Transcript: resumeTranscript()})
		cleanup()
		if !errors.Is(err, orchestration.ErrSessionResumeUnsupported) || !strings.Contains(err.Error(), reason) ||
			!strings.Contains(err.Error(), "restarted") {
			t.Errorf("Resume = %v, want ErrSessionResumeUnsupported with %q", err, reason)
		}
	}
}

// TestResumeSession_ANodeOfAnOlderVersionIsUnsupported: a node whose service
// has no ResumeSession leads to a typed error that names its version.
func TestResumeSession_ANodeOfAnOlderVersionIsUnsupported(t *testing.T) {
	t.Parallel()
	older := proto.FleetRuntime_ServiceDesc
	older.Methods = slices.DeleteFunc(slices.Clone(older.Methods), func(m grpc.MethodDesc) bool {
		return m.MethodName == "ResumeSession"
	})
	if len(older.Methods) != len(proto.FleetRuntime_ServiceDesc.Methods)-1 {
		t.Fatal("the service has no ResumeSession to leave out")
	}
	lis := bufconn.Listen(spawnServerBufSize)
	srv := grpc.NewServer()
	srv.RegisterService(&older, proto.UnimplementedFleetRuntimeServer{})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	remote, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: &orchestration.FleetNode{
			ID: "agent-old", TenantID: "tenant-a", Name: "old", Host: "bufnet", Backend: "acp",
			Kind: orchestration.FleetNodeKindDaemon, Status: orchestration.FleetNodeStatusRunning,
		},
		Backend: "acp", Logger: newTestLogger(t), InProcessListener: lis,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = remote.CloseAll() })

	_, err = remote.Resume(context.Background(), &orchestration.ResumeRequest{
		SessionID: "ses-1", Spawn: &orchestration.SpawnRequest{Persistent: true}, Transcript: resumeTranscript()})
	var unsupported *orchestration.SessionResumeUnsupportedError
	if !errors.As(err, &unsupported) || !strings.Contains(unsupported.Reason, "version") ||
		!strings.Contains(unsupported.Reason, "restarted") {
		t.Fatalf("Resume = %v, want *SessionResumeUnsupportedError naming the node's version", err)
	}
}

// TestResumeSession_RefusesWhatSpawnRefuses: the caller's tenant, the drain
// and the owner of a live session are checked before the backend is asked for
// anything.
func TestResumeSession_RefusesWhatSpawnRefuses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		request *proto.ResumeSessionRequest
		prepare func(*GRPCSpawnServer, *resumingBackend)
		want    codes.Code
	}{
		{name: "no tenant", want: codes.PermissionDenied,
			request: &proto.ResumeSessionRequest{SessionId: "ses-1", Spawn: &proto.SpawnSessionRequest{Backend: "acp"}}},
		{name: "another tenant", want: codes.PermissionDenied,
			request: &proto.ResumeSessionRequest{SessionId: "ses-1",
				Spawn: &proto.SpawnSessionRequest{Backend: "acp", TenantId: "tenant-b"}}},
		{name: "no spawn", want: codes.PermissionDenied, request: &proto.ResumeSessionRequest{SessionId: "ses-1"}},
		{name: "no session", want: codes.InvalidArgument,
			request: &proto.ResumeSessionRequest{Spawn: &proto.SpawnSessionRequest{Backend: "acp", TenantId: "tenant-a"}}},
		{name: "no backend", want: codes.InvalidArgument,
			request: &proto.ResumeSessionRequest{SessionId: "ses-1", Spawn: &proto.SpawnSessionRequest{TenantId: "tenant-a"}}},
		{name: "draining", want: codes.Unavailable,
			prepare: func(srv *GRPCSpawnServer, _ *resumingBackend) { srv.draining.Store(true) }},
		{name: "live for another tenant", want: codes.NotFound,
			prepare: func(srv *GRPCSpawnServer, backend *resumingBackend) {
				backend.held = []string{"ses-1"}
				srv.runtime.sessionTenants["ses-1"] = "tenant-b"
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			backend := &resumingBackend{spawnBackend: &spawnBackend{}}
			rt, err := NewRuntime(RuntimeConfig{
				Backends:      map[string]orchestration.AgentBackend{"acp": backend},
				SandboxPolicy: orchestration.SandboxPolicyOptIn, MountPolicy: &orchestration.MountPolicy{},
				Logger: newTestLogger(t),
			})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
				Runtime: rt, BindAddr: "bufnet", Logger: newTestLogger(t), InProcessListener: bufconn.Listen(1024)})
			if err != nil {
				t.Fatalf("NewGRPCSpawnServer: %v", err)
			}
			srv.SetIdentity(newTestIdentity())
			if tc.prepare != nil {
				tc.prepare(srv, backend)
			}
			request := tc.request
			if request == nil {
				request = &proto.ResumeSessionRequest{SessionId: "ses-1",
					Spawn: &proto.SpawnSessionRequest{Backend: "acp", TenantId: "tenant-a"}}
			}
			_, err = srv.ResumeSession(context.Background(), request)
			if status.Code(err) != tc.want {
				t.Errorf("ResumeSession = %v, want %v", err, tc.want)
			}
			if len(backend.asked) != 0 {
				t.Errorf("the backend was asked to resume a refused session")
			}
		})
	}
}

// TestResumeSession_AMountOutsideThePolicyStartsNothing: the node's own mount
// policy decides for a resume as it does for a spawn.
func TestResumeSession_AMountOutsideThePolicyStartsNothing(t *testing.T) {
	t.Parallel()
	root, outside := mountDirs(t), t.TempDir()
	backend := &resumingBackend{spawnBackend: &spawnBackend{}}
	remote, cleanup := newContractBoundary(t, backend,
		&orchestration.MountPolicy{AllowedRoots: []string{root}}, &fakeContainerRuntime{available: true}, nil)
	defer cleanup()
	spawn := sentinelSpawnRequest(root)
	spawn.ExtraMounts = []orchestration.ContainerMount{{Source: outside, Target: "/data"}}
	_, err := remote.Resume(context.Background(), &orchestration.ResumeRequest{
		SessionID: "ses-1", Spawn: spawn, Transcript: resumeTranscript()})
	if !errors.Is(err, orchestration.ErrSessionResumeFailed) || !strings.Contains(err.Error(), "mount") ||
		len(backend.asked) != 0 {
		t.Fatalf("Resume = %v after %d starts, want ErrSessionResumeFailed and none", err, len(backend.asked))
	}
}
