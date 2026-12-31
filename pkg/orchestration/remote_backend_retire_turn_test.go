package orchestration

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
)

func newRetireTurnBackend(t *testing.T, d *bufconnDaemon) *RemoteACPBackend {
	t.Helper()
	reg := newDaemonRegistration()
	reg.Backend = "claude"
	b, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      reg,
		Backend:           "claude",
		InProcessListener: d.lis,
		Logger:            &agentTestLogger{},
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	return b
}

// A turn planned on a backend that is retired before it runs (the node's
// trust changed while the turn waited) is sent on the node's new backend,
// and the retired backend admits nothing.
func TestPromptTurn_RetiredBackendIsResolvedAgainBeforeTheTurnRuns(t *testing.T) {
	t.Parallel()

	oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
	oldBackend := newRetireTurnBackend(t, oldDaemon)
	newBackend := newRetireTurnBackend(t, newDaemon)

	svc, err := NewAgentService(NewInMemoryAgentStore(),
		map[string]AgentBackend{"claude": newInstanceBackend("LOCAL", "")}, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	var current atomic.Pointer[RemoteACPBackend]
	current.Store(oldBackend)
	impl.SetRemoteBackendResolver(func(_ context.Context, name, _ string) (AgentBackend, bool) {
		if name != "claude" {
			return nil, false
		}
		return current.Load(), true
	})

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	plan, err := impl.planPromptTurn(ctx, &PromptSessionRequest{Backend: "claude", Prompt: "hi"})
	if err != nil {
		t.Fatalf("planPromptTurn: %v", err)
	}
	if plan.backend != AgentBackend(oldBackend) {
		t.Fatalf("the turn must be planned on the first backend, got %T", plan.backend)
	}

	// The trust change: the pool installs the new backend and retires the old.
	current.Store(newBackend)
	oldBackend.Retire()

	resp, err := impl.runPromptTurn(plan.ctx, plan)
	if err != nil {
		t.Fatalf("runPromptTurn: %v", err)
	}
	if resp == nil {
		t.Fatal("runPromptTurn returned no response")
	}
	if got := newDaemon.svc.promptCalls.Load(); got != 1 {
		t.Fatalf("the new backend's daemon must receive the turn once, got %d", got)
	}
	if got := oldDaemon.svc.promptCalls.Load(); got != 0 {
		t.Fatalf("the retired backend's daemon must receive nothing, got %d", got)
	}
	if got := oldBackend.ActiveOps(); got != 0 {
		t.Fatalf("the retired backend must hold no operation, got %d", got)
	}
}

// A retired backend whose pool is still draining refuses a new operation;
// only the operation that was already running holds the pool.
func TestRemoteACPBackend_RetiredBackendAdmitsNoRPC(t *testing.T) {
	t.Parallel()

	svc := &inferDaemonServer{
		frames: []*proto.InferResponse{
			{Delta: []*proto.ContentBlock{{Type: "text", Text: "first"}}},
			{Delta: []*proto.ContentBlock{{Type: "text", Text: "never"}}, Final: true},
		},
		blockAfterFirst: true,
	}
	backend := newInferBackend(t, startInferBufconnDaemon(t, svc))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := backend.Infer(ctx, &InferRequest{Backend: "ollama", Prompt: "hello"})
	if err != nil {
		t.Fatalf("Infer: %v", err)
	}
	if first := <-ch; first == nil {
		t.Fatal("expected the first chunk before retiring")
	}

	// The running stream keeps the pool open; a new operation is still refused.
	backend.Retire()
	if backend.PoolClosed() {
		t.Fatal("retiring must not close the pool under a running stream")
	}
	late, err := backend.Infer(ctx, &InferRequest{Backend: "ollama", Prompt: "late"})
	if err == nil {
		for range late {
		}
		t.Fatal("a retired backend must refuse a new operation while its pool drains")
	}
	if n := backend.ActiveOps(); n != 1 {
		t.Fatalf("ActiveOps = %d, want 1 (only the running stream)", n)
	}

	cancel()
	for range ch {
	}
	deadline := time.Now().Add(5 * time.Second)
	for !backend.PoolClosed() {
		if time.Now().After(deadline) {
			t.Fatal("the retired backend's pool must close when its last operation ends")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
