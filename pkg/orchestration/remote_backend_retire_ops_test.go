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
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// retiringResolver hands out current and, when armed, retires the instance
// it has just handed out and installs next: a retirement between the lookup
// and the operation's admission.
type retiringResolver struct {
	current atomic.Pointer[RemoteACPBackend]
	next    atomic.Pointer[RemoteACPBackend]
	armed   atomic.Bool
	lookups atomic.Int32
}

func (r *retiringResolver) resolve(_ context.Context, name, _ string) (AgentBackend, bool) {
	if name != "claude" {
		return nil, false
	}
	r.lookups.Add(1)
	b := r.current.Load()
	if r.armed.CompareAndSwap(true, false) {
		r.current.Store(r.next.Load())
		b.Retire()
	}
	return b, true
}

// arm makes the next lookup hand out a fresh instance on oldDaemon and retire
// it, so the operation must resolve again and land on a fresh instance on
// newDaemon.
func (r *retiringResolver) arm(t *testing.T, oldDaemon, newDaemon *bufconnDaemon) {
	t.Helper()
	r.current.Store(newRetireTurnBackend(t, oldDaemon))
	r.next.Store(newRetireTurnBackend(t, newDaemon))
	r.armed.Store(true)
}

func newRetiringService(t *testing.T) (*agentServiceImpl, *retiringResolver) {
	t.Helper()
	svc, err := NewAgentService(NewInMemoryAgentStore(),
		map[string]AgentBackend{"claude": newInstanceBackend("LOCAL", "")}, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	resolver := &retiringResolver{}
	impl.SetRemoteBackendResolver(resolver.resolve)
	return impl, resolver
}

// TestServiceOps_RetiredBetweenLookupAndAdmissionAreResolvedAgain pins that
// Spawn, Status, Infer and ListModels, refused because the instance they were
// handed was retired before their RPC was sent, resolve once more and send it
// to the backend the node resolves to now, never to the retired one.
func TestServiceOps_RetiredBetweenLookupAndAdmissionAreResolvedAgain(t *testing.T) {
	t.Parallel()

	oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	impl, resolver := newRetiringService(t)
	ctx := ContextWithTenant(context.Background(), "tenant-a")

	resolver.arm(t, oldDaemon, newDaemon)
	spawned, err := impl.SpawnSession(ctx, &SpawnSessionRequest{Backend: "claude"})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	if got := newDaemon.svc.spawnCalls.Load(); got != 1 {
		t.Fatalf("the current backend's daemon must receive the spawn once, got %d", got)
	}

	statusBefore := newDaemon.svc.statusCalls.Load()
	resolver.arm(t, oldDaemon, newDaemon)
	if _, err := impl.SessionStatus(ctx, &SessionStatusRequest{SessionID: spawned.SessionID}); err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if got := newDaemon.svc.statusCalls.Load() - statusBefore; got != 1 {
		t.Fatalf("the current backend's daemon must receive the status call once, got %d", got)
	}

	resolver.arm(t, oldDaemon, newDaemon)
	chunks, err := impl.Infer(ctx, &InferRequest{Backend: "claude", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Infer: %v", err)
	}
	for range chunks {
	}
	if got := newDaemon.svc.inferCalls.Load(); got != 1 {
		t.Fatalf("the current backend's daemon must receive the infer call once, got %d", got)
	}

	resolver.arm(t, oldDaemon, newDaemon)
	if _, err := impl.ListBackendModels(ctx, "claude"); err != nil {
		t.Fatalf("ListBackendModels: %v", err)
	}
	if got := newDaemon.svc.listModelsCalls.Load(); got != 1 {
		t.Fatalf("the current backend's daemon must receive the list call once, got %d", got)
	}

	old := oldDaemon.svc
	if n := old.spawnCalls.Load() + old.statusCalls.Load() + old.inferCalls.Load() + old.listModelsCalls.Load(); n != 0 {
		t.Fatalf("a retired instance's daemon must receive no RPC, got %d", n)
	}
}

// TestUnwindSpawnedProcess_RetiredBackendStillClosesTheSession pins that the
// post-spawn unwind reaches the node through the backend its host resolves to
// when the instance that spawned the session was retired meanwhile.
func TestUnwindSpawnedProcess_RetiredBackendStillClosesTheSession(t *testing.T) {
	t.Parallel()

	oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	impl, resolver := newRetiringService(t)
	retired := newRetireTurnBackend(t, oldDaemon)
	retired.Retire()
	resolver.current.Store(newRetireTurnBackend(t, newDaemon))

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	impl.unwindSpawnedProcess(ctx, retired, "sess-unwind", "the record could not be written")

	if got := newDaemon.svc.closeCalls.Load(); got != 1 {
		t.Fatalf("the session must be closed on its node once, got %d", got)
	}
	if got := oldDaemon.svc.closeCalls.Load(); got != 0 {
		t.Fatalf("the retired instance must send nothing, got %d", got)
	}
}

// TestExecSession_RetiredBetweenLookupAndAdmissionIsResolvedAgain pins that a
// command for a remote session, refused because the instance its host
// resolved to was retired before the RPC was sent, resolves again pinned to
// the session's own host and reaches the replacement exactly once.
func TestExecSession_RetiredBetweenLookupAndAdmissionIsResolvedAgain(t *testing.T) {
	t.Parallel()

	oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	impl, resolver := newRetiringService(t)
	var mu sync.Mutex
	var hosts []string
	impl.SetRemoteBackendResolver(func(ctx context.Context, name, projectID string) (AgentBackend, bool) {
		mu.Lock()
		hosts = append(hosts, HostAffinityFromContext(ctx))
		mu.Unlock()
		return resolver.resolve(ctx, name, projectID)
	})
	ctx := ContextWithTenant(context.Background(), "tenant-a")

	resolver.current.Store(newRetireTurnBackend(t, newDaemon))
	spawned, err := impl.SpawnSession(ctx, &SpawnSessionRequest{Backend: "claude"})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	sessionHost := newDaemonRegistration().Host

	resolver.arm(t, oldDaemon, newDaemon)
	mu.Lock()
	hosts = nil
	mu.Unlock()
	if _, err := impl.ExecSession(ctx, &ExecSessionRequest{
		SessionID: spawned.SessionID, Spec: &container.ExecSpec{Cmd: []string{"true"}},
	}); err != nil {
		t.Fatalf("ExecSession: %v", err)
	}
	if got := newDaemon.svc.execCalls.Load(); got != 1 {
		t.Fatalf("the replacement must receive the command exactly once, got %d", got)
	}
	if got := oldDaemon.svc.execCalls.Load(); got != 0 {
		t.Fatalf("the retired instance must send nothing, got %d", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hosts) != 2 {
		t.Fatalf("ExecSession resolved %d times, want the lookup and one retry", len(hosts))
	}
	for _, host := range hosts {
		if host != sessionHost {
			t.Fatalf("a lookup was routed to %q, want the session's host %q", host, sessionHost)
		}
	}
}

// TestUnwindSpawnedProcess_CleanupIgnoresTheSpawnsPlacementRequirements pins
// that the compensating close of a spawn whose instance was retired resolves
// the node by its host and identity only: a node whose image inventory, GPU
// or signing trait no longer meets the spawn's requirements still runs the
// session and is sent the Close.
func TestUnwindSpawnedProcess_CleanupIgnoresTheSpawnsPlacementRequirements(t *testing.T) {
	t.Parallel()

	oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	impl, resolver := newRetiringService(t)
	impl.SetRemoteBackendResolver(func(ctx context.Context, name, projectID string) (AgentBackend, bool) {
		// The node re-enrolled without the image (and GPU, and signing
		// trait) the spawn asked for, and takes no new placement.
		if ContainerImageFromContext(ctx) != "" || GpuRequiredFromContext(ctx) ||
			SigningAgentRequiredFromContext(ctx) || SpawnPlacementFromContext(ctx) ||
			JobSlotHostsFromContext(ctx) != nil {
			return nil, false
		}
		return resolver.resolve(ctx, name, projectID)
	})
	retired := newRetireTurnBackend(t, oldDaemon)
	retired.Retire()
	resolver.current.Store(newRetireTurnBackend(t, newDaemon))

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	ctx = WithContainerImage(WithGpuRequired(WithSigningAgentRequired(WithSpawnPlacement(ctx))), "img:removed")
	ctx = WithJobSlotHosts(ctx, JobSlotHosts{"daemon.test:9091": {}})
	impl.unwindSpawnedProcess(ctx, retired, "sess-unwind", "the record could not be written")

	if got := newDaemon.svc.closeCalls.Load(); got != 1 {
		t.Fatalf("the session must be closed on its node once, got %d", got)
	}
	if got := oldDaemon.svc.closeCalls.Load(); got != 0 {
		t.Fatalf("the retired instance must send nothing, got %d", got)
	}
}
