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

package fleet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// fakeContainerRuntime is a local test double for container.ContainerRuntime.
// It records Pull invocations and can be seeded to return errors or simulate
// missing-runtime states.
type fakeContainerRuntime struct {
	mu        sync.Mutex
	pulled    []string
	pullErr   error
	available bool
}

func (f *fakeContainerRuntime) Run(_ context.Context, _ *container.ContainerSpec) (string, error) {
	return "", nil
}

func (f *fakeContainerRuntime) RunInteractive(_ context.Context, _ *container.ContainerSpec) (*container.InteractiveProcess, error) {
	return nil, nil
}

func (f *fakeContainerRuntime) Stop(_ context.Context, _ string) error { return nil }

// Exec satisfies the runtime seam. Nothing in this test runs a command
// inside a container; a call would be a test asserting behaviour it never
// arranged, so it refuses rather than answering.
func (f *fakeContainerRuntime) Exec(context.Context, string, *container.ExecSpec) (*container.ExecResult, error) {
	return nil, &container.ContainerExecError{ContainerID: "fake", Cause: errNoExecInThisTest}
}
func (f *fakeContainerRuntime) Remove(_ context.Context, _ string) error { return nil }
func (f *fakeContainerRuntime) Logs(_ context.Context, _ string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}
func (f *fakeContainerRuntime) IsRunning(_ context.Context, _ string) (bool, error) {
	return false, nil
}
func (f *fakeContainerRuntime) IsAvailable() bool { return f.available }

func (f *fakeContainerRuntime) Pull(_ context.Context, image string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pulled = append(f.pulled, image)
	return f.pullErr
}

func (f *fakeContainerRuntime) pulledSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.pulled))
	copy(out, f.pulled)
	sort.Strings(out)
	return out
}

// TestRuntime_ImageFor_ResolutionTable covers every interesting combination
// of registry-qualified input vs. configured registry prefix.
func TestRuntime_ImageFor_ResolutionTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		registry string
		mapping  map[string]string
		backend  string
		want     string
		found    bool
	}{
		{
			name:     "unqualified image with registry prefix",
			registry: "ghcr.io/example",
			mapping:  map[string]string{"acp": "claude-code:v1"},
			backend:  "acp",
			want:     "ghcr.io/example/claude-code:v1",
			found:    true,
		},
		{
			name:     "already qualified image left untouched",
			registry: "ghcr.io/example",
			mapping:  map[string]string{"acp": "registry.internal/claude-code:v1"},
			backend:  "acp",
			want:     "registry.internal/claude-code:v1",
			found:    true,
		},
		{
			name:     "no registry passes image through",
			registry: "",
			mapping:  map[string]string{"acp": "claude-code:v1"},
			backend:  "acp",
			want:     "claude-code:v1",
			found:    true,
		},
		{
			name:     "missing backend returns not-found",
			registry: "ghcr.io/example",
			mapping:  map[string]string{"acp": "claude-code:v1"},
			backend:  "ollama",
			want:     "",
			found:    false,
		},
		{
			name:     "trailing slash on registry is normalized",
			registry: "ghcr.io/example/",
			mapping:  map[string]string{"acp": "claude-code:v1"},
			backend:  "acp",
			want:     "ghcr.io/example/claude-code:v1",
			found:    true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, err := NewRuntime(RuntimeConfig{
				Backends:      map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
				ImageMap:      tc.mapping,
				ImageRegistry: tc.registry,
				Logger:        newTestLogger(t),
			})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			got, ok := rt.ImageFor(tc.backend)
			if ok != tc.found {
				t.Fatalf("found: got %v want %v", ok, tc.found)
			}
			if got != tc.want {
				t.Fatalf("image: got %q want %q", got, tc.want)
			}
		})
	}
}

// TestRuntime_Spawn_MissingImageMappingErrors asserts that a sandboxed spawn
// without an ImageMap entry returns ErrRuntimeNoImage so operators can
// diagnose a misconfiguration at startup rather than mid-request.
func TestRuntime_Spawn_MissingImageMappingErrors(t *testing.T) {
	t.Parallel()

	rt, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		SandboxPolicy:    sandboxpolicy.SandboxPolicyRequired,
		ContainerRuntime: &fakeContainerRuntime{available: true},
		Logger:           newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	_, spawnErr := rt.Spawn(context.Background(), "tenant-a", nil, "acp", &orchestration.SpawnRequest{
		SandboxMode: sandboxpolicy.SandboxModeRequired,
	})
	if !errors.Is(spawnErr, ErrRuntimeNoImage) {
		t.Fatalf("expected ErrRuntimeNoImage, got %v", spawnErr)
	}
}

// TestRuntime_PrepareImages_AutoPullInvokesRuntime verifies that every
// mapped image is pulled exactly once when autoPull is true.
func TestRuntime_PrepareImages_AutoPullInvokesRuntime(t *testing.T) {
	t.Parallel()

	cr := &fakeContainerRuntime{available: true}
	rt, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"acp": &mockBackend{}, "ollama": &mockBackend{}},
		ImageMap:         map[string]string{"acp": "claude-code:v1", "ollama": "ollama/ollama:latest"},
		ImageRegistry:    "ghcr.io/example",
		ContainerRuntime: cr,
		Logger:           newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.PrepareImages(context.Background(), true); err != nil {
		t.Fatalf("PrepareImages: %v", err)
	}

	got := cr.pulledSnapshot()
	want := []string{"ghcr.io/example/claude-code:v1", "ollama/ollama:latest"}
	if len(got) != len(want) {
		t.Fatalf("pulls: got %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("pull[%d]: got %q want %q", i, got[i], want[i])
		}
	}
}

// TestRuntime_PrepareImages_ErrorsLoggedNotPropagated confirms that a Pull
// failure on one image does not abort the whole daemon startup.
func TestRuntime_PrepareImages_ErrorsLoggedNotPropagated(t *testing.T) {
	t.Parallel()

	cr := &fakeContainerRuntime{available: true, pullErr: errors.New("registry unreachable")}
	rt, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		ImageMap:         map[string]string{"acp": "claude-code:v1"},
		ContainerRuntime: cr,
		Logger:           newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.PrepareImages(context.Background(), true); err != nil {
		t.Fatalf("PrepareImages should swallow pull errors, got %v", err)
	}
	if n := len(cr.pulledSnapshot()); n != 1 {
		t.Fatalf("pull attempts: got %d want 1", n)
	}
}

// TestRuntime_PrepareImages_AutoPullDisabledSkips confirms the short-circuit.
func TestRuntime_PrepareImages_AutoPullDisabledSkips(t *testing.T) {
	t.Parallel()

	cr := &fakeContainerRuntime{available: true}
	rt, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		ImageMap:         map[string]string{"acp": "claude-code:v1"},
		ContainerRuntime: cr,
		Logger:           newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.PrepareImages(context.Background(), false); err != nil {
		t.Fatalf("PrepareImages(false): %v", err)
	}
	if n := len(cr.pulledSnapshot()); n != 0 {
		t.Fatalf("expected no pulls when autoPull=false, got %d", n)
	}
}

// TestRuntime_PrepareImages_NilContainerRuntimeSkips protects against the
// air-gapped configuration where no container runtime is available at all.
func TestRuntime_PrepareImages_NilContainerRuntimeSkips(t *testing.T) {
	t.Parallel()

	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
		ImageMap: map[string]string{"acp": "claude-code:v1"},
		Logger:   newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.PrepareImages(context.Background(), true); err != nil {
		t.Fatalf("PrepareImages nil-runtime: %v", err)
	}
}

// TestRuntime_Spawn_BumpsMetrics ensures SpawnsTotal increments on success.
// The metric labels are unique so parallel tests do not contend on the same
// Prometheus series.
func TestRuntime_Spawn_BumpsMetrics(t *testing.T) {
	t.Parallel()

	const tenant = "bump-tenant"
	const backend = "bump-backend"
	var spawnCalls atomic.Int32
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{
			backend: &metricsBackend{spawnCalls: &spawnCalls},
		},
		Logger: newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	// SpawnsTotal is process-global: assert the change, not the value, so
	// -count=N re-runs see the same delta.
	before := readCounterLabels(t, SpawnsTotal, tenant, backend, "host")
	if _, err := rt.Spawn(context.Background(), tenant, nil, backend,
		&orchestration.SpawnRequest{WorkDir: "/tmp/x"}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got := spawnCalls.Load(); got != 1 {
		t.Fatalf("backend spawn calls: got %d want 1", got)
	}
	if got := readCounterLabels(t, SpawnsTotal, tenant, backend, "host") - before; got != 1 {
		t.Fatalf("SpawnsTotal grew by %v, want 1", got)
	}
}

// metricsBackend is a minimal backend that records how many times its Spawn
// method was called — used by TestRuntime_Spawn_BumpsMetrics.
type metricsBackend struct {
	spawnCalls *atomic.Int32
}

func (m *metricsBackend) Spawn(_ context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	m.spawnCalls.Add(1)
	return &orchestration.Session{ID: "sess-m", WorkDir: req.WorkDir}, nil
}
func (m *metricsBackend) Prompt(_ context.Context, _ *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{}, nil
}
func (m *metricsBackend) Status(_ context.Context, id string) (*orchestration.SessionStatus, error) {
	return &orchestration.SessionStatus{SessionID: id}, nil
}
func (m *metricsBackend) Close(_ context.Context, _ string) error { return nil }
func (m *metricsBackend) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{Kind: orchestration.BackendKindAgent}
}
func (m *metricsBackend) Type() string         { return "acp" }
func (m *metricsBackend) ToolGuidance() string { return "" }

// errNoExecInThisTest is what a fake container runtime answers when a test
// that arranged no container command is asked to run one. Answering an empty
// success instead would let a caller's command silently do nothing and the
// test pass on it.
var errNoExecInThisTest = errors.New("this fake runs no container commands")

// =============================================================================
// Sandbox-required boot rule (go-quicbaas#732)
// =============================================================================

// TestNewRuntime_SandboxRequiredWithoutRuntime asserts that a daemon which must
// sandbox, on a host where nothing can sandbox, is refused at construction. The
// live failure this replaces was a daemon that enrolled, heartbeat and then
// refused every dispatched spawn with "no container runtime available on target
// host" — a boot-time misconfiguration surfacing one task at a time.
func TestNewRuntime_SandboxRequiredWithoutRuntime(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		containerRuntime container.ContainerRuntime
	}{
		{name: "no runtime configured", containerRuntime: nil},
		{name: "runtime configured but unusable", containerRuntime: &fakeContainerRuntime{available: false}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rt, err := NewRuntime(RuntimeConfig{
				Backends:         map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
				ContainerRuntime: tc.containerRuntime,
				SandboxPolicy:    sandboxpolicy.SandboxPolicyRequired,
				Logger:           newTestLogger(t),
			})
			if rt != nil {
				t.Fatal("expected no runtime when the sandbox policy cannot be satisfied")
			}
			if !errors.Is(err, ErrRuntimeSandboxRequiredNoRuntime) {
				t.Fatalf("expected ErrRuntimeSandboxRequiredNoRuntime, got %v", err)
			}
		})
	}
}

// TestNewRuntime_SandboxNotRequiredWithoutRuntimeStarts is the control: only
// the "required" policy is impossible without an engine. A preferred or opt-in
// daemon on the same host is serviceable and must still start.
func TestNewRuntime_SandboxNotRequiredWithoutRuntimeStarts(t *testing.T) {
	t.Parallel()

	for _, policy := range []sandboxpolicy.SandboxPolicy{
		sandboxpolicy.SandboxPolicyOptIn,
		sandboxpolicy.SandboxPolicyPreferred,
	} {
		t.Run(policy.String(), func(t *testing.T) {
			t.Parallel()

			rt, err := NewRuntime(RuntimeConfig{
				Backends:      map[string]orchestration.AgentBackend{"acp": &mockBackend{}},
				SandboxPolicy: policy,
				Logger:        newTestLogger(t),
			})
			if err != nil {
				t.Fatalf("NewRuntime(%s): %v", policy, err)
			}
			if rt.SandboxResolver().HasContainerRuntime() {
				t.Fatal("resolver claims a container runtime the daemon does not have")
			}
		})
	}
}

// TestRuntime_Spawn_ContainerRuntimeReachesResolver is the end of the wire the
// serve path had cut: a runtime constructed WITH a container runtime resolves a
// required spawn instead of refusing it, and the backend receives the
// containerized request. Without the ContainerRuntime field this spawn fails
// with a SandboxModeViolationError, which is exactly the reported defect.
func TestRuntime_Spawn_ContainerRuntimeReachesResolver(t *testing.T) {
	t.Parallel()

	backend := &recordingBackend{}
	rt, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"acp": backend},
		ContainerRuntime: &fakeContainerRuntime{available: true},
		SandboxPolicy:    sandboxpolicy.SandboxPolicyRequired,
		ImageMap:         map[string]string{"acp": "quicbaas/acp:test"},
		Logger:           newTestLogger(t),
		MountPolicy:      &mountpolicy.MountPolicy{AllowedRoots: []string{t.TempDir()}},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if !rt.SandboxResolver().HasContainerRuntime() {
		t.Fatal("the configured container runtime never reached the sandbox resolver")
	}

	sess, spawnErr := rt.Spawn(context.Background(), "tenant-a", nil, "acp", &orchestration.SpawnRequest{
		SandboxMode: sandboxpolicy.SandboxModeRequired,
	})
	if spawnErr != nil {
		t.Fatalf("Spawn: %v", spawnErr)
	}
	if sess == nil {
		t.Fatal("Spawn returned no session")
	}
	if len(backend.spawns) != 1 {
		t.Fatalf("backend spawns = %d, want 1", len(backend.spawns))
	}
	got := backend.spawns[0]
	if got.SandboxMode != sandboxpolicy.SandboxModeRequired {
		t.Fatalf("resolved sandbox mode = %v, want required", got.SandboxMode)
	}
	if !got.Sandboxed {
		t.Fatal("spawn reached the backend unsandboxed under a required policy")
	}
	if got.ContainerImage != "quicbaas/acp:test" {
		t.Fatalf("container image = %q, want %q", got.ContainerImage, "quicbaas/acp:test")
	}
}

// pinnedCodexAccountResolver is an AccountResolver that answers every request
// with one env-credential codex account.
type pinnedCodexAccountResolver struct{}

func (pinnedCodexAccountResolver) Resolve(_ context.Context, req orchestration.AccountResolveRequest) (*orchestration.ResolvedAccountCredential, error) {
	return &orchestration.ResolvedAccountCredential{
		AccountID: req.AccountID,
		Strategy:  "pinned",
		Env:       map[string]string{"OPENAI_API_KEY": "sk-test"},
	}, nil
}

// TestRuntime_SetAccountResolverReachesCodexExec pins that the daemon's
// late-bound resolver reaches a codex exec backend, not only ACP ones: the
// embedded fleet node serves codex that way.
func TestRuntime_SetAccountResolverReachesCodexExec(t *testing.T) {
	t.Parallel()

	codex := orchestration.NewCodexExecBackend(orchestration.CodexExecBackendConfig{Command: "codex"})
	rt, err := NewRuntime(RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"codex": codex},
		Logger:   newTestLogger(t),
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	req := &orchestration.SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-cx"}
	_, spawnErr := codex.Spawn(context.Background(), req)
	var notConfigured *orchestration.AccountResolverNotConfiguredError
	if !errors.As(spawnErr, &notConfigured) {
		t.Fatalf("Spawn before SetAccountResolver: error = %v, want AccountResolverNotConfiguredError", spawnErr)
	}

	rt.SetAccountResolver(pinnedCodexAccountResolver{})

	sess, spawnErr := codex.Spawn(context.Background(), &orchestration.SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-cx"})
	if errors.As(spawnErr, &notConfigured) {
		t.Fatalf("Spawn after SetAccountResolver still fails closed: %v", spawnErr)
	}
	if spawnErr != nil {
		t.Fatalf("Spawn after SetAccountResolver: %v", spawnErr)
	}
	defer codex.Close(context.Background(), sess.ID)
	if sess.AccountID != "acct-cx" {
		t.Fatalf("Session.AccountID = %q, want acct-cx", sess.AccountID)
	}
}
