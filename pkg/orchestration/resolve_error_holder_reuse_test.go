package orchestration

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// sessionlessLocalBackend is a local backend Infer can run on; it counts the
// prompts it receives so a test can prove whether a call reached it.
type sessionlessLocalBackend struct {
	*instanceBackend
	prompts atomic.Int32
}

func (b *sessionlessLocalBackend) Prompt(_ context.Context, _ *PromptRequest) (*PromptResponse, error) {
	b.prompts.Add(1)
	return &PromptResponse{Content: []ContentBlock{{Type: "text", Text: "local"}}, StopReason: "end_turn"}, nil
}

func (b *sessionlessLocalBackend) Capabilities() BackendCapabilities {
	return BackendCapabilities{Kind: BackendKindAgent}
}

func newResolveHolderSvc(t *testing.T, local AgentBackend, resolver RemoteBackendResolver) *agentServiceImpl {
	t.Helper()
	svc, err := NewAgentService(NewInMemoryAgentStore(),
		map[string]AgentBackend{"claude": local}, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	impl.SetRemoteBackendResolver(resolver)
	return impl
}

func drainInfer(ch <-chan *InferChunk) {
	for range ch {
	}
}

// A caller's holder that already carries an earlier resolution's error does
// not hide this resolution's unusable node: Infer fails with that node's
// error and never runs on the local backend.
func TestInfer_ReusedResolveHolderStillRefusesAnUnusableNode(t *testing.T) {
	t.Parallel()

	local := &sessionlessLocalBackend{instanceBackend: newInstanceBackend("LOCAL", "")}
	impl := newResolveHolderSvc(t, local, func(ctx context.Context, _, _ string) (AgentBackend, bool) {
		StashResolveError(ctx, &RemoteNodeUnusableError{NodeID: "node-1", Host: "daemon-1", Backend: "claude"})
		return nil, false
	})

	holder := NewResolveErrorHolder()
	holder.Set(&NoMatchingFleetNodeError{Constraint: "backend", Detail: "an earlier resolution"})
	ctx := WithResolveErrorHolder(ContextWithTenant(context.Background(), "tenant-a"), holder)

	ch, err := impl.Infer(ctx, &InferRequest{Backend: "claude", Prompt: "hi"})
	if ch != nil {
		drainInfer(ch)
	}
	var unusable *RemoteNodeUnusableError
	if !errors.As(err, &unusable) {
		t.Fatalf("Infer must fail with the unusable node's error, got %v", err)
	}
	if unusable.NodeID != "node-1" {
		t.Fatalf("unusable node = %q, want node-1", unusable.NodeID)
	}
	if got := local.prompts.Load(); got != 0 {
		t.Fatalf("Infer must not reach the local backend, got %d prompts", got)
	}
}

// An unusable-node error an earlier resolution left on the caller's holder
// does not refuse a later lookup that legitimately resolves locally.
func TestInfer_EarlierUnusableErrorDoesNotRefuseALocalLookup(t *testing.T) {
	t.Parallel()

	local := &sessionlessLocalBackend{instanceBackend: newInstanceBackend("LOCAL", "")}
	impl := newResolveHolderSvc(t, local, func(context.Context, string, string) (AgentBackend, bool) {
		return nil, false
	})

	holder := NewResolveErrorHolder()
	holder.Set(&RemoteNodeUnusableError{NodeID: "node-1", Host: "daemon-1", Backend: "claude"})
	ctx := WithResolveErrorHolder(ContextWithTenant(context.Background(), "tenant-a"), holder)

	ch, err := impl.Infer(ctx, &InferRequest{Backend: "claude", Prompt: "hi"})
	if err != nil {
		t.Fatalf("a local lookup must not be refused by an earlier resolution's error, got %v", err)
	}
	drainInfer(ch)
	if got := local.prompts.Load(); got != 1 {
		t.Fatalf("Infer must run on the local backend once, got %d prompts", got)
	}
}
