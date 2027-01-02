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
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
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

	// The node runs the session now, so a second resume starts nothing and
	// gets what the first one got.
	again, err := remote.Resume(context.Background(), request)
	if err != nil || len(backend.asked) != 1 {
		t.Fatalf("second resume = %v after %d starts, want the first result and 1", err, len(backend.asked))
	}
	if again.Mode != result.Mode || again.ReplayedTurns != 2 || again.OmittedTurns != 3 ||
		!reflect.DeepEqual(again.Session, result.Session) {
		t.Errorf("second resume = %+v (session %+v), want %+v (session %+v)",
			again, again.Session, result, result.Session)
	}
}

// silentResumingBackend resumes like resumingBackend and cannot say which
// sessions it holds.
type silentResumingBackend struct {
	*spawnBackend
	resumer *resumingBackend
}

func (b *silentResumingBackend) Resume(
	ctx context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	return b.resumer.Resume(ctx, req)
}

// TestResumeSession_ARetryGetsTheResultOfABackendThatDoesNotSayWhatItHolds:
// the retry of a resume whose answer was lost starts no second process and
// carries the grant and the reservation of the first.
func TestResumeSession_ARetryGetsTheResultOfABackendThatDoesNotSayWhatItHolds(t *testing.T) {
	t.Parallel()
	root := mountDirs(t)
	backend := &silentResumingBackend{spawnBackend: &spawnBackend{}, resumer: &resumingBackend{}}
	remote, cleanup := newContractBoundary(t, backend,
		&orchestration.MountPolicy{AllowedRoots: []string{root}}, &fakeContainerRuntime{available: true}, nil)
	defer cleanup()

	request := &orchestration.ResumeRequest{
		SessionID: "ses-1", Spawn: sentinelSpawnRequest(root), Transcript: resumeTranscript()}
	first, err := remote.Resume(context.Background(), request)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	again, err := remote.Resume(context.Background(), request)
	if err != nil || len(backend.resumer.asked) != 1 {
		t.Fatalf("retry = %v after %d starts, want the first result and 1", err, len(backend.resumer.asked))
	}
	if !reflect.DeepEqual(again, first) || again.Session.CredentialLeaseID != "lease-2" ||
		again.Session.ReservationID != "res-2" {
		t.Errorf("retry = %+v (session %+v), want the first result", again, again.Session)
	}

	// A closed session has no result left to answer with.
	if err := remote.Close(context.Background(), "ses-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := remote.Resume(context.Background(), request); err != nil || len(backend.resumer.asked) != 2 {
		t.Errorf("resume after the close = %v after %d starts, want a second start", err, len(backend.resumer.asked))
	}
}

// slowResumingBackend holds each resume until release closes, and says when
// one arrived.
type slowResumingBackend struct {
	*resumingBackend
	arrived chan struct{}
	release chan struct{}
}

func (b *slowResumingBackend) Resume(
	ctx context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	b.arrived <- struct{}{}
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.resumingBackend.Resume(ctx, req)
}

func slowResumeRuntime(t *testing.T) (*Runtime, *slowResumingBackend) {
	t.Helper()
	backend := &slowResumingBackend{resumingBackend: &resumingBackend{spawnBackend: &spawnBackend{}},
		arrived: make(chan struct{}, 4), release: make(chan struct{})}
	rt, err := NewRuntime(RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"acp": backend},
		SandboxPolicy: orchestration.SandboxPolicyOptIn, MountPolicy: &orchestration.MountPolicy{},
		Logger: newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt, backend
}

type resumeAnswer struct {
	result *orchestration.ResumeResult
	err    error
}

func resumeInBackground(ctx context.Context, rt *Runtime, tenantID string) <-chan resumeAnswer {
	out := make(chan resumeAnswer, 1)
	go func() {
		result, err := rt.Resume(ctx, tenantID, "acp", &orchestration.ResumeRequest{
			SessionID: "ses-1", Spawn: &orchestration.SpawnRequest{Persistent: true}, Transcript: resumeTranscript()})
		out <- resumeAnswer{result, err}
	}()
	return out
}

// TestResume_ASecondCallerGetsTheResultOfTheFirst: a resume that arrives while
// one is at work waits for it, starts nothing and gets the same result. One of
// another tenant learns nothing of it, and one whose time ends first says so.
func TestResume_ASecondCallerGetsTheResultOfTheFirst(t *testing.T) {
	t.Parallel()
	rt, backend := slowResumeRuntime(t)
	first := resumeInBackground(context.Background(), rt, "tenant-a")
	<-backend.arrived

	var notFound *orchestration.SessionNotFoundError
	if other := <-resumeInBackground(context.Background(), rt, "tenant-b"); !errors.As(other.err, &notFound) {
		t.Errorf("resume by another tenant = %v, want *SessionNotFoundError", other.err)
	}
	short, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if late := <-resumeInBackground(short, rt, "tenant-a"); !errors.Is(late.err, context.DeadlineExceeded) {
		t.Errorf("resume that ran out of time = %v, want context.DeadlineExceeded", late.err)
	}

	second := resumeInBackground(context.Background(), rt, "tenant-a")
	select {
	case early := <-second:
		t.Fatalf("the second resume answered %+v while the first was at work", early)
	case <-time.After(20 * time.Millisecond):
	}
	close(backend.release)
	one, two := <-first, <-second
	if one.err != nil || two.err != nil || two.result != one.result || len(backend.asked) != 1 {
		t.Fatalf("first = %+v, second = %+v after %d starts, want one result and one start", one, two, len(backend.asked))
	}
}

// TestResume_ASecondCallerTriesWhenTheFirstFailed: a first caller that goes
// away does not take the second one's resume with it.
func TestResume_ASecondCallerTriesWhenTheFirstFailed(t *testing.T) {
	t.Parallel()
	rt, backend := slowResumeRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	first := resumeInBackground(ctx, rt, "tenant-a")
	<-backend.arrived
	second := resumeInBackground(context.Background(), rt, "tenant-a")
	cancel()
	if gone := <-first; !errors.Is(gone.err, context.Canceled) {
		t.Fatalf("first resume = %v, want context.Canceled", gone.err)
	}
	close(backend.release)
	if two := <-second; two.err != nil || two.result == nil || two.result.Session.CredentialLeaseID != "lease-2" {
		t.Fatalf("second resume = %+v, want its own result", two)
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
		Registration: &fleetregistry.FleetNode{
			ID: "agent-old", TenantID: "tenant-a", Name: "old", Host: "bufnet", Backend: "acp",
			Kind: fleetregistry.FleetNodeKindDaemon, Status: fleetregistry.FleetNodeStatusRunning,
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

// checkedBackend is a resumingBackend that says beforehand what it cannot
// resume.
type checkedBackend struct {
	*resumingBackend
	refuse error
}

func (b *checkedBackend) CheckResume(context.Context, *orchestration.ResumeRequest) error {
	return b.refuse
}

// TestResumeSession_ACheckStartsNothing: a check gets the answer a resume
// would get, and the backend is not asked to resume anything.
func TestResumeSession_ACheckStartsNothing(t *testing.T) {
	t.Parallel()
	refusal := &orchestration.SessionResumeUnsupportedError{Backend: "acp", SessionID: "ses-1", Reason: "no transcript"}
	owned := func(tenantID string) func(*Runtime) {
		return func(rt *Runtime) { rt.recordSessionOwner(tenantID, "acp", "ses-1") }
	}
	for _, tc := range []struct {
		name        string
		backend     func(*resumingBackend) orchestration.AgentBackend
		prepare     func(*Runtime)
		asks        string
		want        codes.Code
		unsupported string
	}{
		{name: "it can"},
		{name: "it says it can", backend: func(b *resumingBackend) orchestration.AgentBackend { return &checkedBackend{b, nil} }},
		{name: "it says it cannot", unsupported: "no transcript",
			backend: func(b *resumingBackend) orchestration.AgentBackend { return &checkedBackend{b, refusal} }},
		{name: "no resume", unsupported: "does not implement session resume",
			backend: func(b *resumingBackend) orchestration.AgentBackend { return b.spawnBackend }},
		{name: "started in this run", prepare: owned("tenant-a"), want: codes.AlreadyExists},
		{name: "started for another tenant", prepare: owned("tenant-b"), want: codes.NotFound},
		{name: "another backend", asks: "other", want: codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resuming := &resumingBackend{spawnBackend: &spawnBackend{}}
			var backend orchestration.AgentBackend = resuming
			if tc.backend != nil {
				backend = tc.backend(resuming)
			}
			rt, err := NewRuntime(RuntimeConfig{
				Backends:      map[string]orchestration.AgentBackend{"acp": backend},
				SandboxPolicy: orchestration.SandboxPolicyOptIn, MountPolicy: &orchestration.MountPolicy{},
				Logger: newTestLogger(t),
			})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			if tc.prepare != nil {
				tc.prepare(rt)
			}
			srv, err := NewGRPCSpawnServer(GRPCSpawnServerDeps{
				Runtime: rt, BindAddr: "bufnet", Logger: newTestLogger(t), InProcessListener: bufconn.Listen(1024)})
			if err != nil {
				t.Fatalf("NewGRPCSpawnServer: %v", err)
			}
			srv.SetIdentity(newTestIdentity())
			asks := tc.asks
			if asks == "" {
				asks = "acp"
			}
			resp, err := srv.ResumeSession(context.Background(), &proto.ResumeSessionRequest{
				SessionId: "ses-1", CheckOnly: true,
				Spawn: &proto.SpawnSessionRequest{Backend: asks, TenantId: "tenant-a", Persistent: true}})
			if status.Code(err) != tc.want {
				t.Fatalf("ResumeSession = %v, want %v", err, tc.want)
			}
			if got := resp.GetUnsupported(); (got == "") != (tc.unsupported == "") || !strings.Contains(got, tc.unsupported) {
				t.Errorf("unsupported = %q, want %q", got, tc.unsupported)
			}
			if resp.GetSession() != nil || len(resuming.asked) != 0 {
				t.Errorf("the check resumed the session: %+v after %d starts", resp.GetSession(), len(resuming.asked))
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
