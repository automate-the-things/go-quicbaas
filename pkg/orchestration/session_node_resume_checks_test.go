package orchestration

import (
	"context"
	"errors"
	"testing"
)

// TestPromptSession_ANodeResumeAppliesTheCurrentSandboxMode: a session that
// was admitted without a sandbox is not started again without one once its
// tenant requires it.
func TestPromptSession_ANodeResumeAppliesTheCurrentSandboxMode(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	if mode := storedSession(t, h, sessionID).SandboxMode; mode != SandboxModeNone {
		t.Fatalf("the session was admitted with sandbox mode %v, want none", mode)
	}
	required := SandboxPolicyRequired
	h.service.SetTenantPolicyProvider(&fixedTenantPolicies{sandbox: &required})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))

	for name, ctx := range map[string]context.Context{
		"the tenant's caller":  ContextWithTenant(context.Background(), restartTenant),
		"an untenanted caller": context.Background(),
	} {
		_, err := h.service.PromptSession(ctx, &PromptSessionRequest{SessionID: sessionID, Prompt: "go on"})
		var violation *SandboxModeViolationError
		if !errors.As(err, &violation) {
			t.Errorf("%s: prompt = %v, want *SandboxModeViolationError", name, err)
		}
	}
	if len(h.backend.resumeCalls) != 0 {
		t.Fatalf("the node was asked for %d resumes without a sandbox", len(h.backend.resumeCalls))
	}
}

// TestPromptSession_ANodeResumeCarriesTheWorkspaceStorage: the plan is the one
// the project has now, as for a first start.
func TestPromptSession_ANodeResumeCarriesTheWorkspaceStorage(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	storage := ProjectStorage{WorkspaceTier: WorkspaceTierEphemeral, WorkspaceTmpfsMB: 512, ContainerMemoryMB: 4096}
	h.service.SetProjectStore(&storageProjects{ProjectStore: NewInMemoryProjectStore(), storage: storage})
	record := storedSession(t, h, sessionID)
	record.ProjectID = "project-1"
	if err := h.store.PutSession(context.Background(), record); err != nil {
		t.Fatalf("PutSession: %v", err)
	}
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	if err := promptSession(h, sessionID); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(h.backend.resumeCalls) != 1 {
		t.Fatalf("the node was asked for %d resumes, want 1", len(h.backend.resumeCalls))
	}
	if got := h.backend.resumeCalls[0].Spawn.Storage; got != storage.Plan() {
		t.Fatalf("resumed with storage %+v, want %+v", got, storage.Plan())
	}
}

// storageProjects answers every project of restartTenant with one storage
// configuration.
type storageProjects struct {
	ProjectStore
	storage ProjectStorage
}

func (p *storageProjects) Get(_ context.Context, tenantID, projectID string) (*Project, error) {
	if tenantID != restartTenant {
		return nil, errors.New("asked for the project of tenant " + tenantID)
	}
	return &Project{ID: projectID, TenantID: tenantID, Storage: p.storage}, nil
}

// workspaceNode is a node that provisions named workspaces in dir.
type workspaceNode struct {
	*recordingResumeBackend
	dir string
}

func (n workspaceNode) Spawn(ctx context.Context, req *SpawnRequest) (*Session, error) {
	session, err := n.recordingResumeBackend.Spawn(ctx, req)
	if err == nil {
		session.ID, session.WorkDir = "sess-ws", n.dir
		n.liveSessions[session.ID] = true
	}
	return session, err
}

func (n workspaceNode) Resume(ctx context.Context, req *ResumeRequest) (*ResumeResult, error) {
	result, err := n.recordingResumeBackend.Resume(ctx, req)
	if err == nil {
		result.Session.WorkDir = n.dir
	}
	return result, err
}

// TestPromptSession_ANodeResumeNamesTheWorkspaceAgain: the node takes the hold
// on a workspace, and writes its spec, only for a start that names it.
func TestPromptSession_ANodeResumeNamesTheWorkspaceAgain(t *testing.T) {
	t.Parallel()
	const dir, spec = "/srv/projects/acme/p1/workspace/attempt-1", `{"branch":"b1"}`
	h, _ := nodeSession(t, true)
	h.service.SetRemoteBackendResolver(func(context.Context, string, string) (AgentBackend, bool) {
		return workspaceNode{h.backend, dir}, true
	})
	tenantCtx := ContextWithTenant(context.Background(), restartTenant)
	spawned, err := h.service.SpawnSession(tenantCtx, &SpawnSessionRequest{
		Backend: "mock", Persistent: true, HostAffinity: restartNode,
		Workspace: &SessionWorkspace{TenantID: restartTenant, ProjectID: "p1", Key: "attempt-1",
			Spec: &WorkspaceSpecFiles{Files: map[string][]byte{WorkspaceSpecFile: []byte(spec)}}},
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	delete(h.backend.liveSessions, spawned.SessionID)
	takeReport(t, h, reportFrom(restartNode, spawned.SessionID, "run-1"))
	if err := promptSession(h, spawned.SessionID); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(h.backend.resumeCalls) != 1 {
		t.Fatalf("the node was asked for %d resumes, want 1", len(h.backend.resumeCalls))
	}
	got := h.backend.resumeCalls[0].Spawn
	ws := got.Workspace
	if ws == nil {
		t.Fatalf("the resume names no workspace, only the directory %q", got.WorkDir)
	}
	if got.WorkDir != "" || ws.TenantID != restartTenant || ws.ProjectID != "p1" || ws.Key != "attempt-1" {
		t.Errorf("resumed in %q with workspace %+v", got.WorkDir, ws)
	}
	if ws.Pin == nil || ws.Pin.Dir != dir || ws.Pin.AgentHost != restartNode {
		t.Errorf("workspace pin = %+v, want %s on %s", ws.Pin, dir, restartNode)
	}
	if ws.Spec == nil || string(ws.Spec.Files[WorkspaceSpecFile]) != spec {
		t.Errorf("workspace spec = %+v, want the one of the first start", ws.Spec)
	}
	if record := storedSession(t, h, spawned.SessionID); record.WorkDir != dir {
		t.Errorf("the record's directory is %q, want %q", record.WorkDir, dir)
	}
}

// TestPromptSession_AnotherBackendDoesNotTakeAPersistentSession: a turn that
// names another backend neither resumes the session there nor runs there.
func TestPromptSession_AnotherBackendDoesNotTakeAPersistentSession(t *testing.T) {
	t.Parallel()
	h, sessionID := nodeSession(t, true)
	other := &recordingResumeBackend{}
	h.service.SetRemoteBackendResolver(func(_ context.Context, backend, _ string) (AgentBackend, bool) {
		if backend == "other" {
			return other, true
		}
		return h.backend, true
	})
	takeReport(t, h, reportFrom(restartNode, sessionID, "run-1"))
	_, err := h.service.PromptSession(ContextWithTenant(context.Background(), restartTenant),
		&PromptSessionRequest{SessionID: sessionID, Backend: "other", Prompt: "go on"})
	var invalid *InputValidationError
	if !errors.As(err, &invalid) || invalid.Field != "backend" {
		t.Errorf("prompt on another backend = %v, want the backend refused", err)
	}
	if len(other.resumeCalls) != 0 {
		t.Fatalf("the other backend was asked for %d resumes", len(other.resumeCalls))
	}
	if err := promptSession(h, sessionID); err != nil || len(h.backend.resumeCalls) != 1 {
		t.Fatalf("prompt on the session's backend = %v with %d resumes, want one", err, len(h.backend.resumeCalls))
	}
}
