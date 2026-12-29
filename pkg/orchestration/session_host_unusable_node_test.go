package orchestration

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// A session pinned to a fleet node whose node is now unusable keeps the
// session error on every verb, and carries the resolver's reason with it.
func TestPinnedSessionVerbs_UnusableNodeKeepsSessionHostUnavailable(t *testing.T) {
	t.Parallel()

	local := newInstanceBackend("LOCAL", "")
	remote := newInstanceBackend("REMOTE", "daemon-1")
	svc, err := NewAgentService(NewInMemoryAgentStore(),
		map[string]AgentBackend{"claude": local}, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	var unusableNode atomic.Bool
	impl.SetRemoteBackendResolver(func(ctx context.Context, name, _ string) (AgentBackend, bool) {
		if name != "claude" || HostAffinityFromContext(ctx) != "daemon-1" {
			return nil, false
		}
		if unusableNode.Load() {
			StashResolveError(ctx, &RemoteNodeUnusableError{NodeID: "node-1", Host: "daemon-1", Backend: "claude"})
			return nil, false
		}
		return remote, true
	})

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	spawned, err := impl.SpawnSession(ctx, &SpawnSessionRequest{Backend: "claude", HostAffinity: "daemon-1"})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	sessionID := spawned.SessionID
	unusableNode.Store(true)

	check := func(verb string, err error) {
		t.Helper()
		if !errors.Is(err, ErrSessionHostUnavailable) {
			t.Fatalf("%s: want ErrSessionHostUnavailable, got %v", verb, err)
		}
		var hostErr *SessionHostUnavailableError
		if !errors.As(err, &hostErr) || hostErr.SessionID != sessionID {
			t.Fatalf("%s: want SessionHostUnavailableError for %q, got %v", verb, sessionID, err)
		}
		var unusable *RemoteNodeUnusableError
		if !errors.As(err, &unusable) || unusable.NodeID != "node-1" {
			t.Fatalf("%s: want the resolver's RemoteNodeUnusableError, got %v", verb, err)
		}
	}

	_, err = impl.PromptSession(ctx, &PromptSessionRequest{SessionID: sessionID, Prompt: "hi"})
	check("prompt", err)
	_, err = impl.SessionStatus(ctx, &SessionStatusRequest{SessionID: sessionID})
	check("status", err)
	_, err = impl.ExecSession(ctx, &ExecSessionRequest{SessionID: sessionID, Spec: &container.ExecSpec{Cmd: []string{"true"}}})
	check("exec", err)
	_, err = impl.CloseSession(ctx, &CloseSessionRequest{SessionID: sessionID})
	check("close", err)

	remote.mu.Lock()
	stillThere := remote.sessions["ses-REMOTE"]
	remote.mu.Unlock()
	if !stillThere {
		t.Fatal("a refused close must leave the session on its node")
	}
}
