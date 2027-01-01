package fleet

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// lostAnswerNode is a node whose answer to a resume never arrives.
type lostAnswerNode struct {
	*orchestration.RemoteACPBackend
}

func (n lostAnswerNode) Resume(
	ctx context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	if _, err := n.RemoteACPBackend.Resume(ctx, req); err != nil {
		return nil, err
	}
	return nil, &orchestration.RemoteBackendRPCError{
		Op: "ResumeSession", Err: status.Error(codes.Unavailable, "the connection was lost")}
}

type withdrawnGrants struct {
	orchestration.AccountCredentialLeaser
	ids []string
}

func (g *withdrawnGrants) Revoke(_ context.Context, leaseID string) error {
	g.ids = append(g.ids, leaseID)
	return nil
}

// controlOf returns a control plane with the session ses-1, which waits for a
// resume on node, and the grants it withdraws.
func controlOf(
	t *testing.T, node orchestration.AgentBackend) (orchestration.AgentService, orchestration.AgentStore, *withdrawnGrants) {
	t.Helper()
	ctx := context.Background()
	store := orchestration.NewAgentStore(kvstore.NewMemory())
	if err := store.PutSession(ctx, &orchestration.SessionRecord{
		SessionID: "ses-1", TenantID: "tenant-a", Backend: "acp", HostAffinity: "contract-daemon", Persistent: true,
		Status: orchestration.SessionStateResumable, NodeRestartRun: "run-1", NodeResumePending: true}); err != nil {
		t.Fatalf("PutSession: %v", err)
	}
	service, err := orchestration.NewAgentService(
		store, map[string]orchestration.AgentBackend{"acp": &spawnBackend{}}, newTestLogger(t))
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	control, ok := service.(interface {
		SetSessionEventLog(orchestration.SessionEventLog)
		SetRemoteBackendResolver(orchestration.RemoteBackendResolver)
		SetAccountCredentialLeaser(orchestration.AccountCredentialLeaser)
		LoadPersistedSessions(context.Context) error
	})
	if !ok {
		t.Fatal("the agent service lacks its wiring")
	}
	grants := &withdrawnGrants{}
	control.SetSessionEventLog(orchestration.NewMemorySessionEventLog())
	control.SetAccountCredentialLeaser(grants)
	control.SetRemoteBackendResolver(
		func(context.Context, string, string) (orchestration.AgentBackend, bool) { return node, true })
	if err := control.LoadPersistedSessions(ctx); err != nil {
		t.Fatalf("LoadPersistedSessions: %v", err)
	}
	return service, store, grants
}

func checkClosed(t *testing.T, store orchestration.AgentStore, grants *withdrawnGrants, backend *spawnBackend) {
	t.Helper()
	record, err := store.GetSession(context.Background(), "tenant-a", "ses-1")
	if err != nil || record.Status != orchestration.SessionStateClosed {
		t.Errorf("session = %+v (%v), want closed", record, err)
	}
	if backend.closeCalls.Load() != 1 {
		t.Errorf("the node ended %d process(es), want 1", backend.closeCalls.Load())
	}
	if !slices.Contains(grants.ids, "lease-2") {
		t.Errorf("withdrawn grants = %v, want lease-2", grants.ids)
	}
}

// TestCloseSession_TheNodeNamesTheGrantOfAnUnansweredResume: the control plane
// never got the result of a resume. Its close learns from the node that the
// session runs and under which grant, and ends both.
func TestCloseSession_TheNodeNamesTheGrantOfAnUnansweredResume(t *testing.T) {
	t.Parallel()
	backend := &resumingBackend{spawnBackend: &spawnBackend{}}
	remote, cleanup := newContractBoundary(t, backend, &orchestration.MountPolicy{}, nil, nil)
	defer cleanup()
	service, store, grants := controlOf(t, lostAnswerNode{remote})
	ctx := orchestration.ContextWithTenant(context.Background(), "tenant-a")

	_, err := service.PromptSession(ctx, &orchestration.PromptSessionRequest{SessionID: "ses-1", Prompt: "go on"})
	if err == nil {
		t.Fatal("the prompt succeeded without an answer from the node")
	}
	if _, err := service.CloseSession(ctx, &orchestration.CloseSessionRequest{SessionID: "ses-1"}); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	checkClosed(t, store, grants, backend.spawnBackend)
}

// TestCloseSession_AResumeStillRunningIsNotClosedOver: there is no process to
// end while the node is still starting it, so the close is refused and works
// once the resume is through.
func TestCloseSession_AResumeStillRunningIsNotClosedOver(t *testing.T) {
	t.Parallel()
	backend := &slowResumingBackend{resumingBackend: &resumingBackend{spawnBackend: &spawnBackend{}},
		arrived: make(chan struct{}, 1), release: make(chan struct{})}
	remote, cleanup := newContractBoundary(t, backend, &orchestration.MountPolicy{}, nil, nil)
	defer cleanup()
	service, store, grants := controlOf(t, remote)
	ctx := orchestration.ContextWithTenant(context.Background(), "tenant-a")

	prompted := make(chan error, 1)
	go func() {
		_, err := service.PromptSession(ctx, &orchestration.PromptSessionRequest{SessionID: "ses-1", Prompt: "go on"})
		prompted <- err
	}()
	select {
	case <-backend.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the resume did not reach the node")
	}
	_, err := service.CloseSession(ctx, &orchestration.CloseSessionRequest{SessionID: "ses-1"})
	if !errors.Is(err, orchestration.ErrAgentServiceUnavailable) {
		t.Errorf("close during the resume = %v, want ErrAgentServiceUnavailable", err)
	}
	close(backend.release)
	if err := <-prompted; err != nil {
		t.Fatalf("PromptSession: %v", err)
	}
	if _, err := service.CloseSession(ctx, &orchestration.CloseSessionRequest{SessionID: "ses-1"}); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	checkClosed(t, store, grants, backend.spawnBackend)
}
