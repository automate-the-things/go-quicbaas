//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	quiclogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

const (
	restartedNode    = "node-a"
	restartedTenant  = "tenant-1"
	restartedSession = "sess-1"
)

// noResumeBackend is a node's backend that cannot resume a session.
type noResumeBackend struct {
	orchestration.AgentBackend
}

func (noResumeBackend) Type() string { return "mock" }

// resumeBackend is a node's backend that can.
type resumeBackend struct {
	noResumeBackend
}

func (resumeBackend) Resume(_ context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	return &orchestration.ResumeResult{
		Session: &orchestration.Session{ID: req.SessionID}, Mode: orchestration.ResumeModeReplay}, nil
}

func (resumeBackend) Prompt(_ context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{SessionID: req.SessionID,
		Content: []orchestration.ContentBlock{{Type: "text", Text: "done"}}}, nil
}

// containerNode is a node's backend that resumes a session in a new container,
// and the runtime that container runs in. The container holds what a command
// writes to it from standard input.
type containerNode struct {
	resumeBackend
	orchestration.ContainerRuntime
	held, heldAtTurn atomic.Value
}

var _ orchestration.ContainerRuntime = (*containerNode)(nil)

func (*containerNode) IsAvailable() bool { return true }

func (n *containerNode) Resume(_ context.Context, req *orchestration.ResumeRequest) (*orchestration.ResumeResult, error) {
	return &orchestration.ResumeResult{Mode: orchestration.ResumeModeReplay,
		Session: &orchestration.Session{ID: req.SessionID, ContainerID: "ctr-2"}}, nil
}

func (n *containerNode) Exec(_ context.Context, containerID string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	if containerID != "ctr-2" || !slices.Contains(spec.Cmd, sdlc.WorkspaceForgeCredentialFile) {
		return &orchestration.ExecResult{ExitCode: 1}, nil
	}
	n.held.Store(string(spec.Stdin))
	return &orchestration.ExecResult{}, nil
}

func (n *containerNode) Prompt(ctx context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	if token := n.held.Load(); token != nil {
		n.heldAtTurn.Store(token)
	}
	return n.resumeBackend.Prompt(ctx, req)
}

// currentToken is a source whose forge credential is itself.
type currentToken string

func (s currentToken) Serves(name string) bool { return name == "forge-token" }

func (s currentToken) ForgeCredential(context.Context, orchestration.ForgeCredentialRequest) ([]byte, error) {
	return []byte(s), nil
}

// oneNodeRegistry holds the one enrolled node.
type oneNodeRegistry struct {
	orchestration.FleetRegistry
	node *orchestration.FleetNode
}

func (r oneNodeRegistry) GetFleetNode(context.Context, string, string) (*orchestration.FleetNode, error) {
	return r.node, nil
}

func (r oneNodeRegistry) ListFleetNodes(
	context.Context, string, *orchestration.FleetNodeFilter) ([]*orchestration.FleetNode, error) {
	return []*orchestration.FleetNode{r.node}, nil
}

// restartedControl is the control plane's agent service with what its wiring
// sets.
type restartedControl interface {
	orchestration.AgentService
	SetSessionEventLog(orchestration.SessionEventLog)
	SetFleetRegistry(orchestration.FleetRegistry)
	SetRemoteBackendResolver(orchestration.RemoteBackendResolver)
	SetForgeCredentialSource(orchestration.ForgeCredentialSource)
	LoadPersistedSessions(context.Context) error
	TakeNodeRestartReport(context.Context, orchestration.NodeRestartReport) error
}

// controlOfRestartedNode returns a control plane that has the one session of
// record, on a node that runs backend and holds no session since its restart.
// With neverHeld the session comes from another cluster member, after this one
// started.
func controlOfRestartedNode(ctx context.Context, t *testing.T, record *orchestration.SessionRecord, neverHeld bool,
	backend orchestration.AgentBackend, log orchestration.SessionEventLog) restartedControl {
	t.Helper()
	base, err := quiclogger.New(quiclogger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	logger := quiclogger.NewAdapter(base)
	containers, _ := backend.(orchestration.ContainerRuntime)
	runtime, err := fleet.NewRuntime(fleet.RuntimeConfig{
		ContainerRuntime: containers,
		Backends:         map[string]orchestration.AgentBackend{"mock": backend},
		SandboxPolicy:    orchestration.SandboxPolicyOptIn, MountPolicy: &orchestration.MountPolicy{}, Logger: logger})
	require.NoError(t, err)
	calls := bufconn.Listen(1 << 20)
	node, err := fleet.NewGRPCSpawnServer(fleet.GRPCSpawnServerDeps{
		Runtime: runtime, BindAddr: "bufnet", Logger: logger, InProcessListener: calls})
	require.NoError(t, err)
	node.SetIdentity(&orchestration.AgentIdentity{AgentID: restartedNode, TenantID: restartedTenant, Role: "worker",
		Scopes: []string{orchestration.AgentScopeRuntimeSpawn, orchestration.AgentScopeRuntimePrompt}})
	require.NoError(t, node.Start(context.Background()))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = node.Stop(stopCtx)
	})
	registration := &orchestration.FleetNode{ID: restartedNode, TenantID: restartedTenant, Name: restartedNode,
		Host: "bufnet", Backend: "mock", Kind: orchestration.FleetNodeKindDaemon, Status: orchestration.FleetNodeStatusRunning,
		Metadata: map[string]string{orchestration.FleetNodePrincipalMetadataKey: "cn-node-a",
			orchestration.FleetNodePrincipalKeyMetadataKey: "key-node-a"}}
	remote, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration: registration, Backend: "mock", Logger: logger, InProcessListener: calls})
	require.NoError(t, err)
	t.Cleanup(func() { _ = remote.CloseAll() })

	store := orchestration.NewAgentStore(kvstore.NewMemory())
	if !neverHeld {
		require.NoError(t, store.PutSession(ctx, record))
	}
	service, err := orchestration.NewAgentService(store, map[string]orchestration.AgentBackend{"mock": backend}, logger)
	require.NoError(t, err)
	control, ok := service.(restartedControl)
	require.True(t, ok)
	control.SetSessionEventLog(log)
	control.SetFleetRegistry(oneNodeRegistry{node: registration})
	control.SetRemoteBackendResolver(func(context.Context, string, string) (orchestration.AgentBackend, bool) { return remote, true })
	require.NoError(t, control.LoadPersistedSessions(ctx))
	if neverHeld {
		require.NoError(t, store.PutSession(ctx, record))
	}
	return control
}

// TestOrchestratorPrompt_ANodeRestartIsAConflict: a caller of the prompt route
// hears that a node restart took the session's process, or that the session
// was closed for it, as 409. Such a prompt leaves nothing in the session's
// log. A session the node can resume is accepted, and its turn runs, with the
// forge credential of its workspace if that has one. All of it holds on a cluster member that never held the session, whether or not the
// caller names the backend.
func TestOrchestratorPrompt_ANodeRestartIsAConflict(t *testing.T) {
	t.Run("on the member that holds the session", func(t *testing.T) {
		checkRestartedPrompts(t, false, `{"prompt":"still there?"}`)
	})
	t.Run("on a member that never held it", func(t *testing.T) {
		checkRestartedPrompts(t, true, `{"prompt":"still there?","backend":"mock"}`)
	})
}

func checkRestartedPrompts(t *testing.T, neverHeld bool, body string) {
	t.Helper()
	active, resumable := orchestration.SessionStateActive, orchestration.SessionStateResumable
	for _, tc := range []struct {
		name       string
		persistent bool
		state      orchestration.SessionState
		backend    orchestration.AgentBackend
		reported   bool
		status     int
		want       string
	}{
		{"process gone, not reported yet", false, active, resumeBackend{}, false,
			http.StatusConflict, orchestration.ErrSessionProcessGone.Error()},
		{"closed by the node's report", false, active, resumeBackend{}, true,
			http.StatusConflict, orchestration.ErrSessionClosed.Error()},
		{"not resumable on its node", true, resumable, noResumeBackend{}, false,
			http.StatusConflict, orchestration.ErrSessionResumeUnsupported.Error()},
		{"resumable", true, resumable, resumeBackend{}, false, http.StatusAccepted, "turn_id"},
		{"no source for its forge credential", true, resumable, &containerNode{}, false,
			http.StatusConflict, orchestration.ErrSessionResumeUnsupported.Error()},
		{"resumable with a forge credential", true, resumable, &containerNode{}, false, http.StatusAccepted, "turn_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := orchestration.ContextWithTenant(context.Background(), restartedTenant)
			log := orchestration.NewMemorySessionEventLog()
			record := &orchestration.SessionRecord{
				SessionID: restartedSession, TenantID: restartedTenant, Backend: "mock", HostAffinity: restartedNode,
				Persistent: tc.persistent, Status: tc.state, NodeResumePending: tc.state == resumable}
			container, contained := tc.backend.(*containerNode)
			if contained {
				record.WorkspaceSpecFiles = map[string][]byte{orchestration.WorkspaceSpecFile: []byte(
					`{"credential_files":[{"name":"forge-token","path":"` + sdlc.WorkspaceForgeCredentialFile + `","https":true}]}`)}
			}
			control := controlOfRestartedNode(ctx, t, record, neverHeld, tc.backend, log)
			if contained && tc.status == http.StatusAccepted {
				control.SetForgeCredentialSource(currentToken("token-of-today"))
			}
			if tc.reported {
				require.NoError(t, control.TakeNodeRestartReport(ctx, orchestration.NodeRestartReport{
					TenantID: restartedTenant, SessionID: restartedSession, RunID: "run-1",
					NodePrincipal: "cn-node-a", NodeKey: "key-node-a"}))
			}
			before, err := log.LatestSequence(ctx, restartedTenant, restartedSession)
			require.NoError(t, err)

			server, _, cleanup := setupOrchestratorMockServer(t)
			defer cleanup()
			server.service.(*MockQuicBaaSWithAgent).agentService = control
			router := chi.NewRouter()
			mountOrchestratorTestRoutes(server, router)
			answer := httptest.NewRecorder()
			router.ServeHTTP(answer, systemRequest(http.MethodPost,
				"/orchestrator/sessions/"+restartedSession+"/prompt?tenant_id="+restartedTenant,
				strings.NewReader(body)))

			require.Equal(t, tc.status, answer.Code, "body: %s", answer.Body.String())
			assert.Contains(t, answer.Body.String(), tc.want)
			if tc.status == http.StatusAccepted {
				require.Eventually(t, func() bool { return hasCompletedTurn(ctx, log, before) },
					10*time.Second, 10*time.Millisecond, "the accepted turn did not complete")
				if contained {
					assert.Equal(t, "token-of-today", container.heldAtTurn.Load(), "the forge credential the turn ran with")
				}
				return
			}
			after, err := log.LatestSequence(ctx, restartedTenant, restartedSession)
			require.NoError(t, err)
			assert.Equal(t, before, after, "the refused prompt was appended to the session's log")
		})
	}
}

func hasCompletedTurn(ctx context.Context, log orchestration.SessionEventLog, after uint64) bool {
	events, _, err := log.Range(ctx, restartedTenant, restartedSession, after, 0)
	if err != nil {
		return false
	}
	for _, event := range events {
		if event.Kind == orchestration.KindTurnCompleted {
			return true
		}
	}
	return false
}
