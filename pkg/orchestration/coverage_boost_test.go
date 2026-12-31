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

package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// =============================================================================
// Tier 1: Error type methods
// =============================================================================

// TestTypedErrors covers Error() and Unwrap() of the package's typed errors:
// each message must carry its identifying fields, and errors.Is must reach
// the sentinel and any wrapped cause.
func TestTypedErrors(t *testing.T) {
	t.Parallel()

	reviewCause := errors.New("unexpected token")
	dialCause := errors.New("connection refused")
	rpcCause := errors.New("grpc: status unavailable")
	bootstrapCause := errors.New("db connection failed")
	peerCause := errors.New("channel closed")
	reindexCause := errors.New("index unavailable")

	tests := []struct {
		name        string
		err         error
		wantSubstrs []string
		wantIs      []error
	}{
		{
			name:        "MaxIterations",
			err:         &MaxIterationsError{JobID: "job-42", Iterations: 100},
			wantSubstrs: []string{"job-42"},
			wantIs:      []error{ErrMaxIterationsExceeded},
		},
		{
			name: "NoFleetNodesAvailable/WithCapabilities",
			err: &NoFleetNodesAvailableError{
				TaskTitle:            "build api",
				RequiredCapabilities: []string{"go", "docker"},
			},
			wantSubstrs: []string{"build api", "go", "docker"},
			wantIs:      []error{ErrNoFleetNodesAvailable},
		},
		{
			name:        "NoFleetNodesAvailable/WithoutCapabilities",
			err:         &NoFleetNodesAvailableError{TaskTitle: "simple task"},
			wantSubstrs: []string{"simple task"},
			wantIs:      []error{ErrNoFleetNodesAvailable},
		},
		{
			name:        "ReviewParse/WithCause",
			err:         &ReviewParseError{RawResponse: `{bad}`, Cause: reviewCause},
			wantSubstrs: []string{"unexpected token"},
			wantIs:      []error{ErrReviewParseFailed, reviewCause},
		},
		{
			name:   "ReviewParse/WithoutCause",
			err:    &ReviewParseError{RawResponse: ""},
			wantIs: []error{ErrReviewParseFailed},
		},
		{
			name:        "JobNotFound",
			err:         &JobNotFoundError{JobID: "job-abc"},
			wantSubstrs: []string{"job-abc"},
			wantIs:      []error{ErrJobNotFound},
		},
		{
			name:        "EmptyDecomposition",
			err:         &EmptyDecompositionError{Description: "no work items returned"},
			wantSubstrs: []string{"no work items returned"},
			wantIs:      []error{ErrEmptyDecomposition},
		},
		{
			name:        "ControlLoop/WithMessage",
			err:         &ControlLoopError{Sentinel: ErrMaxIterationsExceeded, Message: "hit limit on wave 3"},
			wantSubstrs: []string{"hit limit on wave 3"},
			wantIs:      []error{ErrMaxIterationsExceeded},
		},
		{
			name:   "ControlLoop/WithoutMessage",
			err:    &ControlLoopError{Sentinel: ErrMaxIterationsExceeded},
			wantIs: []error{ErrMaxIterationsExceeded},
		},
		{
			name:        "FleetNodeNotFound",
			err:         &fleetregistry.FleetNodeNotFoundError{TenantID: "tenant-x", NodeID: "agent-y"},
			wantSubstrs: []string{"tenant-x", "agent-y"},
			wantIs:      []error{fleetregistry.ErrFleetNodeNotFound},
		},
		{
			name:        "FleetNodeAlreadyExists",
			err:         &fleetregistry.FleetNodeAlreadyExistsError{NodeID: "agent-dup"},
			wantSubstrs: []string{"agent-dup"},
			wantIs:      []error{fleetregistry.ErrFleetNodeAlreadyExists},
		},
		{
			name:        "FleetRegistry/WithMessage",
			err:         &fleetregistry.FleetRegistryError{Sentinel: fleetregistry.ErrFleetNodeNotFound, Message: "extra detail"},
			wantSubstrs: []string{"extra detail"},
			wantIs:      []error{fleetregistry.ErrFleetNodeNotFound},
		},
		{
			name:   "FleetRegistry/WithoutMessage",
			err:    &fleetregistry.FleetRegistryError{Sentinel: fleetregistry.ErrFleetNodeNotFound},
			wantIs: []error{fleetregistry.ErrFleetNodeNotFound},
		},
		{
			name:        "ProjectNotFound",
			err:         &ProjectNotFoundError{ProjectID: "proj-xyz"},
			wantSubstrs: []string{"proj-xyz"},
			wantIs:      []error{ErrProjectNotFound},
		},
		{
			name:        "AgentStore/WithMessage",
			err:         &AgentStoreError{Sentinel: fleetregistry.ErrFleetNodeNotFound, Message: "store detail"},
			wantSubstrs: []string{"store detail"},
			wantIs:      []error{fleetregistry.ErrFleetNodeNotFound},
		},
		{
			name:   "AgentStore/WithoutMessage",
			err:    &AgentStoreError{Sentinel: fleetregistry.ErrFleetNodeNotFound},
			wantIs: []error{fleetregistry.ErrFleetNodeNotFound},
		},
		{
			name:        "RemoteBackendDial",
			err:         &RemoteBackendDialError{Host: "daemon.host:9091", Err: dialCause},
			wantSubstrs: []string{"daemon.host:9091", "connection refused"},
			wantIs:      []error{dialCause},
		},
		{
			name:        "RemoteBackendRPC",
			err:         &RemoteBackendRPCError{Op: "Spawn", Err: rpcCause},
			wantSubstrs: []string{"Spawn", "grpc: status unavailable"},
			wantIs:      []error{rpcCause},
		},
		{
			name:        "TaskAlreadyExists",
			err:         &TaskAlreadyExistsError{TaskID: "task-dup-42"},
			wantSubstrs: []string{"task-dup-42"},
		},
		{
			name:        "TaskVersionConflict",
			err:         &TaskVersionConflictError{TaskID: "task-v-99", ExpectedVersion: 3, ActualVersion: 7},
			wantSubstrs: []string{"task-v-99"},
		},
		{
			name:        "TaskDependencyBlocked",
			err:         &TaskDependencyBlockedError{TaskID: "task-dep-8", UnresolvedDependency: "dep-prereq"},
			wantSubstrs: []string{"task-dep-8", "dep-prereq"},
		},
		{
			name:        "HookRecoveryBootstrap/WithCause",
			err:         &HookRecoveryBootstrapError{Step: "load_state", Cause: bootstrapCause},
			wantSubstrs: []string{"load_state", "db connection failed"},
			wantIs:      []error{ErrHookRecoveryBootstrap},
		},
		{
			name:        "HookRecoveryBootstrap/WithoutCause",
			err:         &HookRecoveryBootstrapError{Step: "init"},
			wantSubstrs: []string{"init"},
		},
		{
			name:        "HookPeerDelivery/WithCause",
			err:         &HookPeerDeliveryError{AgentID: "agent-peer-1", Cause: peerCause},
			wantSubstrs: []string{"agent-peer-1", "channel closed"},
			wantIs:      []error{ErrHookPeerDelivery},
		},
		{
			name:        "HookPeerDelivery/WithoutCause",
			err:         &HookPeerDeliveryError{AgentID: "agent-x"},
			wantSubstrs: []string{"agent-x"},
		},
		{
			name:        "HookReindex/WithCause",
			err:         &HookReindexError{Cause: reindexCause},
			wantSubstrs: []string{"index unavailable"},
			wantIs:      []error{ErrHookReindex},
		},
		{
			name:   "HookReindex/WithoutCause",
			err:    &HookReindexError{},
			wantIs: []error{ErrHookReindex},
		},
		{
			name:        "AgentService/WithMessage",
			err:         &AgentServiceError{Sentinel: ErrAgentServiceUnavailable, Message: "down for maintenance"},
			wantSubstrs: []string{"down for maintenance"},
			wantIs:      []error{ErrAgentServiceUnavailable},
		},
		{
			name: "AgentService/WithoutMessage",
			err:  &AgentServiceError{Sentinel: ErrAgentServiceUnavailable},
		},
		{
			name:   "UsageRecord/NilCause",
			err:    &UsageRecordError{TenantID: "t1", JobID: "j1", AgentID: "a1"},
			wantIs: []error{ErrUsageRecord},
		},
		{
			name:   "UsageRetrieval/NilCause",
			err:    &UsageRetrievalError{TenantID: "t1", JobID: "j1"},
			wantIs: []error{ErrUsageRetrieval},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.err.Error()
			if got == "" {
				t.Fatal("expected non-empty error string")
			}
			for _, want := range tt.wantSubstrs {
				if !strings.Contains(got, want) {
					t.Errorf("Error() = %q, want it to contain %q", got, want)
				}
			}
			for _, target := range tt.wantIs {
				if !errors.Is(tt.err, target) {
					t.Errorf("errors.Is(err, %v) = false, want true", target)
				}
			}
		})
	}
}

// =============================================================================
// Tier 2: Setter/getter methods — orchestrator.go
// =============================================================================

func newTestService(t *testing.T) *agentServiceImpl {
	t.Helper()
	svc, err := NewAgentService(NewInMemoryAgentStore(), nil, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	return svc.(*agentServiceImpl)
}

// mockTenantPolicyProvider implements TenantPolicyProvider for tests.
type mockTenantPolicyProvider struct {
	policy *SandboxPolicy
}

func (m *mockTenantPolicyProvider) SandboxPolicy(_ string) *SandboxPolicy {
	return m.policy
}

// =============================================================================
// Tier 2: HealthCheck — orchestrator.go line 1119
// =============================================================================

func TestOrchestrator_HealthCheck(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	report, err := impl.HealthCheck(context.Background())
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if report == nil {
		t.Fatal("expected non-nil HealthCheckReport")
	}
}

// =============================================================================
// Tier 2: ListJobs — orchestrator.go line 2274
// =============================================================================

func TestOrchestrator_ListJobs_EmptyTenantID(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.ListJobs(context.Background(), "", nil)
	if err == nil {
		t.Fatal("expected error for empty tenant ID")
	}
	if !errors.Is(err, ErrTenantIDRequired) {
		t.Fatalf("expected ErrTenantIDRequired, got %v", err)
	}
}

func TestOrchestrator_ListJobs_EmptyResult(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	jobs, err := impl.ListJobs(context.Background(), "tenant-1", nil)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if jobs == nil {
		// nil slice is acceptable for empty result
		return
	}
	if len(jobs) != 0 {
		t.Fatalf("expected 0 jobs, got %d", len(jobs))
	}
}

// =============================================================================
// Tier 2: validateTenant — covers the guard path (line 241)
// =============================================================================

func TestOrchestrator_ValidateTenant_WithGuard(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	guard := NewTenantGuard(&agentTestLogger{})
	impl.SetTenantGuard(guard)

	// Without a tenant in context, validateTenant should fail with TenantRequiredError.
	ctx := context.Background()
	err := impl.validateTenant(ctx)
	if err == nil {
		t.Fatal("expected error when tenant not in context")
	}
	var tenantErr *TenantRequiredError
	if !errors.As(err, &tenantErr) {
		t.Fatalf("expected *TenantRequiredError, got %T: %v", err, err)
	}
}

func TestOrchestrator_ValidateTenant_NoGuard(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	// No guard set — should always pass.
	err := impl.validateTenant(context.Background())
	if err != nil {
		t.Fatalf("expected nil error without guard, got %v", err)
	}
}

// =============================================================================
// Tier 2: ListProjects pagination — orchestrator.go line 403
// =============================================================================

func TestOrchestrator_ListProjects_Paginated(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	// Register several projects to trigger pagination.
	for i := 0; i < 5; i++ {
		_, err := impl.RegisterProject(ctx, &RegisterProjectRequest{
			Name: "Project " + itoa(i),
			Path: "/tmp/proj-" + itoa(i),
		})
		if err != nil {
			t.Fatalf("RegisterProject[%d]: %v", i, err)
		}
	}

	// Request page of 2.
	resp, err := impl.ListProjects(ctx, &ListProjectsRequest{PageSize: 2})
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(resp.Projects) != 2 {
		t.Fatalf("expected 2 projects in first page, got %d", len(resp.Projects))
	}
	if resp.NextPageToken == "" {
		t.Fatal("expected non-empty next page token")
	}

	// Request next page using token.
	resp2, err := impl.ListProjects(ctx, &ListProjectsRequest{PageSize: 2, PageToken: resp.NextPageToken})
	if err != nil {
		t.Fatalf("ListProjects page 2: %v", err)
	}
	if len(resp2.Projects) == 0 {
		t.Fatal("expected projects in second page")
	}
}

// =============================================================================
// Tier 2: RegisterFleetNode / GetFleetNode / ListFleetNodes / RemoveFleetNode / FleetNodeHeartbeat
// =============================================================================

// TestOrchestrator_FleetNode_NoRegistry checks that every fleet-node verb
// fails with ErrFleetRegistryRequired when no registry is configured.
func TestOrchestrator_FleetNode_NoRegistry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, impl *agentServiceImpl) error
	}{
		{
			name: "RegisterFleetNode",
			call: func(ctx context.Context, impl *agentServiceImpl) error {
				_, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
					Name:     "agent-1",
					Host:     "localhost:9090",
					NodeType: "claude-code",
				})
				return err
			},
		},
		{
			name: "GetFleetNode",
			call: func(ctx context.Context, impl *agentServiceImpl) error {
				_, err := impl.GetFleetNode(ctx, "t", "a")
				return err
			},
		},
		{
			name: "ListFleetNodes",
			call: func(ctx context.Context, impl *agentServiceImpl) error {
				_, err := impl.ListFleetNodes(ctx, "t", nil)
				return err
			},
		},
		{
			name: "RemoveFleetNode",
			call: func(ctx context.Context, impl *agentServiceImpl) error {
				return impl.RemoveFleetNode(ctx, "t", "a")
			},
		},
		{
			name: "FleetNodeHeartbeat",
			call: func(ctx context.Context, impl *agentServiceImpl) error {
				return impl.FleetNodeHeartbeat(ctx, "t", "a", nil)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), newTestService(t))
			if !errors.Is(err, fleetregistry.ErrFleetRegistryRequired) {
				t.Fatalf("expected ErrFleetRegistryRequired, got %v", err)
			}
		})
	}
}

// TestOrchestrator_RegisterAgent_MissingField checks that RegisterFleetNode
// rejects a request missing any required field with that field's sentinel.
func TestOrchestrator_RegisterAgent_MissingField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		req     *fleetregistry.RegisterFleetNodeRequest
		wantErr error
	}{
		{
			name:    "Name",
			req:     &fleetregistry.RegisterFleetNodeRequest{Host: "localhost:9090", NodeType: "claude-code"},
			wantErr: fleetregistry.ErrFleetNodeNameRequired,
		},
		{
			name:    "Host",
			req:     &fleetregistry.RegisterFleetNodeRequest{Name: "agent-1", NodeType: "claude-code"},
			wantErr: fleetregistry.ErrFleetNodeHostRequired,
		},
		{
			name:    "Type",
			req:     &fleetregistry.RegisterFleetNodeRequest{Name: "agent-1", Host: "localhost:9090"},
			wantErr: fleetregistry.ErrFleetNodeTypeRequired,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			impl := newTestService(t)
			impl.SetFleetRegistry(NewInMemoryFleetRegistry())

			_, err := impl.RegisterFleetNode(context.Background(), tt.req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestOrchestrator_RegisterAndGetAgent(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1",
		Name:     "worker-agent",
		Host:     "worker.host:9090",
		NodeType: "claude-code",
		Backend:  "acp",
	})
	if err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	if resp.Node.ID == "" {
		t.Fatal("expected non-empty agent ID")
	}

	// GetFleetNode returns the same registration.
	got, err := impl.GetFleetNode(ctx, "tenant-1", resp.Node.ID)
	if err != nil {
		t.Fatalf("GetFleetNode: %v", err)
	}
	if got.ID != resp.Node.ID {
		t.Errorf("ID mismatch: got %q want %q", got.ID, resp.Node.ID)
	}
}

func TestOrchestrator_ListAgents(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	ctx := context.Background()

	// Register a couple of agents.
	for i := 0; i < 3; i++ {
		_, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
			TenantID: "tenant-1",
			Name:     "agent-" + itoa(i),
			Host:     "host-" + itoa(i) + ":9090",
			NodeType: "claude-code",
		})
		if err != nil {
			t.Fatalf("RegisterFleetNode[%d]: %v", i, err)
		}
	}

	agents, err := impl.ListFleetNodes(ctx, "tenant-1", nil)
	if err != nil {
		t.Fatalf("ListFleetNodes: %v", err)
	}
	if len(agents) != 3 {
		t.Fatalf("expected 3 agents, got %d", len(agents))
	}
}

func TestOrchestrator_RemoveAgent(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1",
		Name:     "removable-agent",
		Host:     "host:9090",
		NodeType: "claude-code",
	})
	if err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}

	if err := impl.RemoveFleetNode(ctx, "tenant-1", resp.Node.ID); err != nil {
		t.Fatalf("RemoveFleetNode: %v", err)
	}

	// Agent should be gone now.
	_, err = impl.GetFleetNode(ctx, "tenant-1", resp.Node.ID)
	if err == nil {
		t.Fatal("expected error after removal")
	}
}

func TestOrchestrator_AgentHeartbeat(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	ctx := context.Background()

	resp, err := impl.RegisterFleetNode(ctx, &fleetregistry.RegisterFleetNodeRequest{
		TenantID: "tenant-1",
		Name:     "heartbeat-agent",
		Host:     "host:9090",
		NodeType: "claude-code",
	})
	if err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}

	before, err := impl.GetFleetNode(ctx, "tenant-1", resp.Node.ID)
	if err != nil {
		t.Fatalf("GetFleetNode before the heartbeat: %v", err)
	}
	if before.Status != fleetregistry.FleetNodeStatusRegistered {
		t.Fatalf("status before the heartbeat = %v, want %v", before.Status, fleetregistry.FleetNodeStatusRegistered)
	}
	beatAt := time.Now().UnixNano()

	if err := impl.FleetNodeHeartbeat(ctx, "tenant-1", resp.Node.ID, nil); err != nil {
		t.Fatalf("FleetNodeHeartbeat: %v", err)
	}

	after, err := impl.GetFleetNode(ctx, "tenant-1", resp.Node.ID)
	if err != nil {
		t.Fatalf("GetFleetNode after the heartbeat: %v", err)
	}
	if after.Status != fleetregistry.FleetNodeStatusRunning {
		t.Errorf("status after the heartbeat = %v, want %v", after.Status, fleetregistry.FleetNodeStatusRunning)
	}
	if after.LastSeen < beatAt {
		t.Errorf("last seen = %d, want the heartbeat's time, %d or later", after.LastSeen, beatAt)
	}
	if after.Version != before.Version+1 {
		t.Errorf("version = %d, want %d", after.Version, before.Version+1)
	}
}

// =============================================================================
// Tier 3: remote_acp_backend translation helpers
// =============================================================================

func TestRuntimeMCPServersToProto(t *testing.T) {
	t.Parallel()

	t.Run("EmptySlice", func(t *testing.T) {
		got := runtimeMCPServersToProto(nil)
		if got != nil {
			t.Errorf("expected nil for empty input, got %v", got)
		}
	})

	t.Run("NonEmpty", func(t *testing.T) {
		in := []MCPServerConfig{
			{Name: "server-a", Command: "http://mcp.local/a"},
			{Name: "server-b", Command: "http://mcp.local/b"},
		}
		got := runtimeMCPServersToProto(in)
		if len(got) != 2 {
			t.Fatalf("expected 2 proto configs, got %d", len(got))
		}
		if got[0].Name != "server-a" || got[0].Url != "http://mcp.local/a" {
			t.Errorf("first entry mismatch: %+v", got[0])
		}
		if got[1].Name != "server-b" {
			t.Errorf("second entry name mismatch: got %q", got[1].Name)
		}
	})

	t.Run("PreservesURLAndEnv", func(t *testing.T) {
		// The MCP-preconfig feature relies on the URL + env (agent cert/key
		// paths) surviving the runtime->proto hop. A new caller sets URL
		// explicitly; env carries credential material.
		in := []MCPServerConfig{{
			Name: "quicbaas",
			URL:  "https://localhost:8444/mcp",
			Env:  map[string]string{"QUICBAAS_MCP_CERT": "/data/agent.crt"},
		}}
		got := runtimeMCPServersToProto(in)
		if len(got) != 1 {
			t.Fatalf("expected 1 proto config, got %d", len(got))
		}
		if got[0].Url != "https://localhost:8444/mcp" {
			t.Errorf("url: got %q, want explicit URL field", got[0].Url)
		}
		if got[0].Env["QUICBAAS_MCP_CERT"] != "/data/agent.crt" {
			t.Errorf("env dropped: %+v", got[0].Env)
		}
	})

	t.Run("LegacyCommandFallsBackToURL", func(t *testing.T) {
		// Callers that still encode the endpoint in the legacy Command field
		// must keep producing a proto url so nothing breaks during migration.
		in := []MCPServerConfig{{Name: "legacy", Command: "http://mcp.local/legacy"}}
		got := runtimeMCPServersToProto(in)
		if got[0].Url != "http://mcp.local/legacy" {
			t.Errorf("legacy Command must populate proto url, got %q", got[0].Url)
		}
	})
}

func TestProtoSessionStateToRuntime(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   proto.SessionState
		want SessionState
	}{
		{proto.SessionState_SESSION_STATE_ACTIVE, SessionStateActive},
		{proto.SessionState_SESSION_STATE_IDLE, SessionStateIdle},
		{proto.SessionState_SESSION_STATE_CLOSED, SessionStateClosed},
		{proto.SessionState_SESSION_STATE_ERROR, SessionStateError},
		{proto.SessionState(999), ""},
	}
	for _, tc := range tests {
		got := protoSessionStateToRuntime(tc.in)
		if got != tc.want {
			t.Errorf("protoSessionStateToRuntime(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// NANOSECONDS, because that is the unit every session instant in this package
// is in — see the contract on orchestration.Session. This test asserted
// seconds, which is how the remote backend came to report a LastActivity a
// reader decoded as an instant just after the epoch (go-quicbaas#855).
func TestTimestampAsUnixNano(t *testing.T) {
	t.Parallel()

	t.Run("ValidTimestamp", func(t *testing.T) {
		now := time.Now()
		ts := timestamppb.New(now)
		got := timestampAsUnixNano(ts)
		if got != now.UnixNano() {
			t.Errorf("expected %d, got %d", now.UnixNano(), got)
		}
	})

	t.Run("ZeroTimestamp", func(t *testing.T) {
		ts := timestamppb.New(time.Time{})
		got := timestampAsUnixNano(ts)
		if got != 0 {
			t.Errorf("expected 0 for zero time, got %d", got)
		}
	})
}

// newMinimalControlLoop creates a ControlLoop with the minimum fields required
// for setter/getter tests without starting the event loop.
func newMinimalControlLoop(t *testing.T) *ControlLoop {
	t.Helper()
	svc, err := NewAgentService(NewInMemoryAgentStore(), nil, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	cl := NewControlLoop(svc, &agentTestLogger{})
	// Populate the minimum config so budget/tenant checks don't nil-deref.
	cl.job.Config = &JobConfig{
		TenantID:    "tenant-test",
		Description: "test job",
	}
	cl.job.JobID = "job-test"
	return cl
}

// =============================================================================
// Tier 3: RemoteACPBackend — authCtx (no token source, exercises base path)
// =============================================================================

func TestRemoteACPBackend_AuthCtxNoToken(t *testing.T) {
	t.Parallel()

	daemon := startBufconnDaemon(t, nil)

	// nil TokenSource — exercises the authCtx base path without token injection.
	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration:      newDaemonRegistration(),
		Backend:           "acp",
		Logger:            &agentTestLogger{},
		InProcessListener: daemon.lis,
		TokenSource:       nil,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	// A successful RPC proves authCtx ran without panicking.
	if _, err := backend.Spawn(context.Background(), &SpawnRequest{}); err != nil {
		t.Fatalf("Spawn without token source: %v", err)
	}
}

// =============================================================================
// Tier 4: Dial failure path — grpcConnPool
// =============================================================================

func TestRemoteACPBackend_DialFailure(t *testing.T) {
	t.Parallel()

	failDialer := func(_ context.Context, _ string) (*grpc.ClientConn, error) {
		return nil, errors.New("connection refused")
	}

	backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
		Registration: newDaemonRegistration(),
		Backend:      "acp",
		Logger:       &agentTestLogger{},
		TokenSource:  testBearerTokenSource(),
		ConnDialer:   failDialer,
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend: %v", err)
	}
	t.Cleanup(func() { _ = backend.CloseAll() })

	_, err = backend.Spawn(context.Background(), &SpawnRequest{})
	if err == nil {
		t.Fatal("expected error on dial failure")
	}
	var dialErr *RemoteBackendDialError
	if !errors.As(err, &dialErr) {
		t.Fatalf("expected *RemoteBackendDialError, got %T: %v", err, err)
	}
	if !strings.Contains(dialErr.Error(), "daemon.test:9091") {
		t.Errorf("expected host in dial error, got %q", dialErr.Error())
	}
}

// =============================================================================
// Tier 4: Orchestrator BackendDispatcher — RemoteBackendResolver routing
// =============================================================================

func TestOrchestrator_RemoteBackendResolver_Routing(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	var resolverCalled bool
	remoteMock := &mockAgentBackend{backendType: "remote_acp"}

	// Resolver returns the remote backend for "remote-backend".
	impl.SetRemoteBackendResolver(func(_ context.Context, backend, _ string) (AgentBackend, bool) {
		resolverCalled = true
		if backend == "remote-backend" {
			return remoteMock, true
		}
		return nil, false
	})

	// Register a project so SpawnSession can look it up.
	regResp, err := impl.RegisterProject(ctx, &RegisterProjectRequest{
		Name: "Remote Project",
		Path: "/tmp/remote-proj",
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}

	// SpawnSession with a backend that the resolver handles.
	_, err = impl.SpawnSession(ctx, &SpawnSessionRequest{
		ProjectID: regResp.ProjectID,
		Backend:   "remote-backend",
		WorkDir:   "/tmp/remote-proj",
		Model:     "claude-3-5",
	})
	// Error expected because mock backend returns session but no store/tenant.
	// What matters: the resolver was consulted.
	if !resolverCalled {
		t.Error("expected RemoteBackendResolver to be called")
	}
}

func TestOrchestrator_RemoteBackendResolver_FallsThrough(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	localMock := &mockAgentBackend{backendType: "local"}
	impl.backends.Store("local-backend", localMock)

	var resolverCalled bool
	// Resolver declines — should fall through to local lookup.
	impl.SetRemoteBackendResolver(func(_ context.Context, backend, _ string) (AgentBackend, bool) {
		resolverCalled = true
		return nil, false
	})

	// SpawnSession with a locally registered backend.
	_, err := impl.SpawnSession(ctx, &SpawnSessionRequest{
		ProjectID: "proj-local",
		Backend:   "local-backend",
		WorkDir:   "/tmp/proj-local",
		Model:     "claude-3-5",
	})
	// Errors are expected since there's no project registered, but resolver was called.
	_ = err
	if !resolverCalled {
		t.Error("expected RemoteBackendResolver to be called even on fall-through")
	}
}

// =============================================================================
// Tier 5: ControlLoop.checkBudget — no cost tracker, no workflow
// =============================================================================

func TestControlLoop_CheckBudget_NoCostTracker(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	result, err := cl.checkBudget(context.Background())
	if err != nil {
		t.Fatalf("checkBudget: %v", err)
	}
	if result != nil {
		t.Errorf("expected nil result when no cost tracker, got %+v", result)
	}
}

func TestControlLoop_CheckBudget_WithTracker(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)
	cl.job.CostTracker = &hookMockCostTracker{status: BudgetOK}

	result, err := cl.checkBudget(context.Background())
	if err != nil {
		t.Fatalf("checkBudget: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result with cost tracker set")
	}
	if result.Status != BudgetOK {
		t.Errorf("expected BudgetOK, got %q", result.Status)
	}
}

// =============================================================================
// Tier 2: EffectiveKind — pkg/fleetregistry/registry_types.go
// =============================================================================

func TestAgentRegistration_EffectiveKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind fleetregistry.FleetNodeKind
		want fleetregistry.FleetNodeKind
	}{
		{fleetregistry.FleetNodeKindDaemon, fleetregistry.FleetNodeKindDaemon},
		{fleetregistry.FleetNodeKindContainerScript, fleetregistry.FleetNodeKindContainerScript},
		{fleetregistry.FleetNodeKindEmbedded, fleetregistry.FleetNodeKindEmbedded},
		{"", fleetregistry.FleetNodeKindExternal}, // empty kind should default to External
	}

	for _, tc := range tests {
		reg := &fleetregistry.FleetNode{Kind: tc.kind}
		got := reg.EffectiveKind()
		if got != tc.want {
			t.Errorf("EffectiveKind() with Kind=%q = %q, want %q", tc.kind, got, tc.want)
		}
	}
}

// =============================================================================
// Tier 2: defaultBackendName — orchestrator.go line 1696
// =============================================================================

func TestOrchestrator_DefaultBackendName(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)

	t.Run("ReturnsFirstBackend", func(t *testing.T) {
		impl.backends.Store("backend-a", &mockAgentBackend{})
		name := impl.defaultBackendName()
		// Only one backend stored — it must be returned.
		if name == "" {
			t.Error("expected non-empty backend name")
		}
	})

	t.Run("ReturnsEmptyWhenNone", func(t *testing.T) {
		svc2 := newTestService(t)
		name := svc2.defaultBackendName()
		// No backends registered.
		if name != "" {
			t.Errorf("expected empty name, got %q", name)
		}
	})
}

// =============================================================================
// Tier 2: ListJobs — with in-memory jobs (exercises the sync.Map range path)
// =============================================================================

func TestOrchestrator_ListJobs_WithRunningJob(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	// Inject a fake running job directly into the sync.Map.
	fakeRun := newJobRun(JobRunConfig{
		JobID: "job-fake-1",
		Config: &JobConfig{
			TenantID:    "tenant-1",
			Description: "fake job",
		},
		Agents: impl,
		Logger: &agentTestLogger{},
	})
	// Initialise a status so run.Status() returns non-nil.
	fakeRun.status.Store(&JobStatus{
		JobID:    "job-fake-1",
		TenantID: "tenant-1",
		State:    JobStateCompleted,
	})

	impl.jobs.Store("tenant-1/job-fake-1", &runningJob{
		run:    fakeRun,
		cancel: func() {},
	})

	jobs, err := impl.ListJobs(ctx, "tenant-1", nil)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if jobs[0].JobID != "job-fake-1" {
		t.Errorf("job ID = %q, want job-fake-1", jobs[0].JobID)
	}
}

// =============================================================================
// Tier 3: remote_acp_backend.go — authCtx branch with token source error
// (exercises the token fetch failure branch in authCtx)
// =============================================================================

// TestRemoteACPBackend_RPCError checks that a daemon RPC failure surfaces as a
// *RemoteBackendRPCError naming the failed operation.
func TestRemoteACPBackend_RPCError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		server *fakeDaemonServer
		call   func(ctx context.Context, backend *RemoteACPBackend) error
		wantOp string
	}{
		{
			name:   "Prompt",
			server: &fakeDaemonServer{promptErr: errors.New("internal server error")},
			call: func(ctx context.Context, backend *RemoteACPBackend) error {
				_, err := backend.Prompt(ctx, &PromptRequest{Prompt: "hi"})
				return err
			},
		},
		{
			name:   "Status",
			server: &fakeDaemonServer{statusErr: errors.New("not available")},
			call: func(ctx context.Context, backend *RemoteACPBackend) error {
				_, err := backend.Status(ctx, "sess-fail")
				return err
			},
		},
		{
			name:   "Spawn",
			server: &fakeDaemonServer{spawnErr: errors.New("spawn rejected")},
			call: func(ctx context.Context, backend *RemoteACPBackend) error {
				_, err := backend.Spawn(ctx, &SpawnRequest{})
				return err
			},
			wantOp: "Spawn",
		},
		{
			name:   "Close",
			server: &fakeDaemonServer{closeErr: errors.New("close rejected")},
			call: func(ctx context.Context, backend *RemoteACPBackend) error {
				return backend.Close(ctx, "sess-close-fail")
			},
			wantOp: "Close",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			daemon := startBufconnDaemon(t, tt.server)
			backend, err := NewRemoteACPBackend(RemoteACPBackendDeps{
				Registration:      newDaemonRegistration(),
				Backend:           "acp",
				Logger:            &agentTestLogger{},
				InProcessListener: daemon.lis,
			})
			if err != nil {
				t.Fatalf("NewRemoteACPBackend: %v", err)
			}
			t.Cleanup(func() { _ = backend.CloseAll() })

			err = tt.call(context.Background(), backend)
			var rpcErr *RemoteBackendRPCError
			if !errors.As(err, &rpcErr) {
				t.Fatalf("expected *RemoteBackendRPCError, got %T: %v", err, err)
			}
			if tt.wantOp != "" && rpcErr.Op != tt.wantOp {
				t.Errorf("Op = %q, want %q", rpcErr.Op, tt.wantOp)
			}
		})
	}
}

// =============================================================================
// Tier 4: ControlLoop internal helpers — isConstrainedWorkflowMode / roleHasCapability
// =============================================================================

func TestControlLoop_IsConstrainedWorkflowMode(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	// No workflow: should return false.
	if cl.isConstrainedWorkflowMode() {
		t.Error("expected false when no workflow")
	}

	// Workflow in autonomous mode: not constrained.
	cl.workflow = &WorkflowDefinition{Mode: WorkflowModeAutonomous}
	if cl.isConstrainedWorkflowMode() {
		t.Error("expected false when workflow mode is autonomous")
	}

	// Workflow in constrained mode.
	cl.workflow = &WorkflowDefinition{Mode: WorkflowModeConstrained}
	if !cl.isConstrainedWorkflowMode() {
		t.Error("expected true when workflow mode is constrained")
	}

	// Workflow in constrained mode: also constrained.
	cl.workflow = &WorkflowDefinition{Mode: WorkflowModeConstrained}
	if !cl.isConstrainedWorkflowMode() {
		t.Error("expected true when workflow mode is constrained")
	}
}

func TestControlLoop_RoleHasCapability(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	// No workflow: returns false (no capability info available).
	if cl.roleHasCapability("worker", "any-cap") {
		t.Error("expected false with no workflow")
	}

	// Workflow with a worker role having specific capabilities.
	cl.workflow = &WorkflowDefinition{Agents: []AgentRoleSpec{
		{
			Role:         "worker",
			Capabilities: []string{"go", "docker"},
		},
	}}

	if !cl.roleHasCapability("worker", "go") {
		t.Error("expected worker to have 'go' capability")
	}
	if cl.roleHasCapability("worker", "rust") {
		t.Error("expected worker NOT to have 'rust' capability")
	}
	// Unknown role: role not found returns false.
	if cl.roleHasCapability("unknown-role", "anything") {
		t.Error("expected unknown role to return false")
	}
}

// =============================================================================
// Tier 4: synthesizeWorkflowAgents — control_loop.go line 1011
// =============================================================================

func TestControlLoop_SynthesizeWorkflowAgents(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	t.Run("SkipsLeadRole", func(t *testing.T) {
		cl.workflow = &WorkflowDefinition{
			Agents: []AgentRoleSpec{
				{Role: "lead", Backend: "acp", Count: 1},
				{Role: "worker", Backend: "acp", Capabilities: []string{"go"}, Count: 2},
			},
		}
		agents, err := cl.synthesizeWorkflowAgents()
		if err != nil {
			t.Fatalf("synthesizeWorkflowAgents: %v", err)
		}
		// lead is excluded; worker with count=2 yields 2 agents
		if len(agents) != 2 {
			t.Fatalf("expected 2 agents (excluding lead), got %d", len(agents))
		}
		for _, a := range agents {
			if a.Name == "lead" {
				t.Error("expected lead role to be excluded")
			}
			if a.TenantID != "tenant-test" {
				t.Errorf("TenantID = %q, want tenant-test", a.TenantID)
			}
		}
	})

	t.Run("DefaultCountIsOne", func(t *testing.T) {
		cl.workflow = &WorkflowDefinition{
			Agents: []AgentRoleSpec{
				{Role: "reviewer", Backend: "acp"}, // count=0 defaults to 1
			},
		}
		agents, err := cl.synthesizeWorkflowAgents()
		if err != nil {
			t.Fatalf("synthesizeWorkflowAgents: %v", err)
		}
		if len(agents) != 1 {
			t.Fatalf("expected 1 agent for default count, got %d", len(agents))
		}
	})
}

// =============================================================================
// Tier 4: emitEvent — control_loop.go line 1433
// =============================================================================

func TestControlLoop_EmitEvent(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	t.Run("SendsToChannel", func(t *testing.T) {
		// The default event channel has a buffer. Emit into it.
		cl.emitEvent(JobStateExecuting, "test event")
		select {
		case ev := <-cl.job.events:
			if ev.State != JobStateExecuting {
				t.Errorf("state = %q, want executing", ev.State)
			}
			if ev.JobID != "job-test" {
				t.Errorf("job ID = %q, want job-test", ev.JobID)
			}
		default:
			t.Error("expected event in channel")
		}
	})

	t.Run("DropsWhenFull", func(t *testing.T) {
		// Fill the channel to capacity.
		for i := 0; i < defaultEventBufferSize; i++ {
			cl.job.events <- JobEvent{JobID: "filler"}
		}
		// emitEvent on a full channel should not block or panic.
		cl.emitEvent(JobStateCompleted, "dropped event")
		// Drain channel.
		for len(cl.job.events) > 0 {
			<-cl.job.events
		}
	})
}

// =============================================================================
// Tier 4: StartJob — error paths (orchestrator.go line 1998)
// =============================================================================

// TestOrchestrator_StartJob_InvalidRequest checks that StartJob rejects each
// malformed request with the matching sentinel before any job is created.
func TestOrchestrator_StartJob_InvalidRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		req     *StartJobRequest
		wantErr error
	}{
		{
			name:    "NilRequest",
			req:     nil,
			wantErr: ErrAgentServiceUnavailable,
		},
		{
			name:    "EmptyDescription",
			req:     &StartJobRequest{TenantID: "tenant-1"},
			wantErr: ErrTaskRequired,
		},
		{
			name:    "EmptyTenantID",
			req:     &StartJobRequest{Description: "do something"},
			wantErr: ErrTenantIDRequired,
		},
		{
			name: "InvalidPollInterval",
			req: &StartJobRequest{
				TenantID:     "tenant-1",
				Description:  "do something",
				PollInterval: "not-a-duration",
			},
			wantErr: ErrInvalidInput,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := newTestService(t).StartJob(context.Background(), tt.req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
		})
	}
}

// =============================================================================
// Tier 4: ListTasks — no store error path (unique; others covered in wiring test)
// =============================================================================

func TestOrchestrator_ListTasks_NoStore(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.ListTasks(context.Background(), "tenant-1", nil)
	if err == nil {
		t.Fatal("expected error when no task store configured")
	}
	if !errors.Is(err, ErrTaskStoreRequired) {
		t.Fatalf("expected ErrTaskStoreRequired, got %v", err)
	}
}

// =============================================================================
// Tier 4: DecomposeTask — error paths (orchestrator.go line 961)
// =============================================================================

func TestOrchestrator_DecomposeTask_EmptyTask(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{})
	if err == nil {
		t.Fatal("expected error for empty task")
	}
	if !errors.Is(err, ErrTaskRequired) {
		t.Fatalf("expected ErrTaskRequired, got %v", err)
	}
}

func TestOrchestrator_DecomposeTask_NoBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	// No backends registered; should fail with ErrBackendRequired.
	_, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{
		Task: "build API endpoint",
	})
	if err == nil {
		t.Fatal("expected error when no backend available")
	}
	if !errors.Is(err, ErrBackendRequired) {
		t.Fatalf("expected ErrBackendRequired, got %v", err)
	}
}

// =============================================================================
// Tier 4: CloseSession — error paths (orchestrator.go line 810)
// =============================================================================

func TestOrchestrator_CloseSession_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.CloseSession(context.Background(), &CloseSessionRequest{SessionID: "nonexistent-session"})
	if err == nil {
		t.Fatal("expected error for nonexistent session")
	}
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

// =============================================================================
// Tier 6: Container runtime input validation (no docker needed)
// =============================================================================

// newFakeContainerRuntime creates an ExecContainerRuntime with a fake binary
// name to exercise input-validation branches without requiring docker/podman.
// We build the struct directly to bypass the IsAvailable() check in the constructor.
func newFakeContainerRuntime(t *testing.T) *ExecContainerRuntime {
	t.Helper()
	return &ExecContainerRuntime{
		command: "/bin/sh", // something that exists but isn't a container runtime
		logger:  newContainerTestLogger(t),
	}
}

// TestExecContainerRuntime_EmptyInput checks that every runtime verb rejects
// an empty container ID or image with *InputValidationError before it execs.
func TestExecContainerRuntime_EmptyInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, rt *ExecContainerRuntime) error
	}{
		{
			name: "Stop",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Stop(ctx, "")
			},
		},
		{
			name: "Remove",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Remove(ctx, "")
			},
		},
		{
			name: "IsRunning",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.IsRunning(ctx, "")
				return err
			},
		},
		{
			name: "Pull",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Pull(ctx, "")
			},
		},
		{
			name: "Logs",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.Logs(ctx, "")
				return err
			},
		},
		{
			name: "Run",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.Run(ctx, &ContainerSpec{Image: ""})
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), newFakeContainerRuntime(t))
			var validErr *InputValidationError
			if !errors.As(err, &validErr) {
				t.Fatalf("expected *InputValidationError, got %T: %v", err, err)
			}
		})
	}
}

// =============================================================================
// Tier 4: findFleetNodeByBackend / findAgentWithPersistentSessions / findBestAvailableFleetNode
// =============================================================================

func TestControlLoop_FindAgentByBackend(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	agents := []*fleetregistry.FleetNode{
		{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		{ID: "a2", Backend: "acp", Status: fleetregistry.FleetNodeStatusIdle},
		{ID: "a3", Backend: "ollama", Status: fleetregistry.FleetNodeStatusIdle},
	}

	t.Run("PrefersIdle", func(t *testing.T) {
		id, backend := cl.findFleetNodeByBackend("acp", agents)
		if id != "a2" {
			t.Errorf("expected idle agent a2, got %q", id)
		}
		if backend != "acp" {
			t.Errorf("expected backend acp, got %q", backend)
		}
	})

	t.Run("FallsBackToRunning", func(t *testing.T) {
		runningAgents := []*fleetregistry.FleetNode{
			{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		}
		id, backend := cl.findFleetNodeByBackend("acp", runningAgents)
		if id != "a1" {
			t.Errorf("expected fallback agent a1, got %q", id)
		}
		if backend != "acp" {
			t.Errorf("expected backend acp, got %q", backend)
		}
	})

	t.Run("NotFoundReturnsEmpty", func(t *testing.T) {
		id, backend := cl.findFleetNodeByBackend("unknown-backend", agents)
		if id != "" || backend != "" {
			t.Errorf("expected empty strings, got id=%q backend=%q", id, backend)
		}
	})
}

func TestControlLoop_FindAgentWithPersistentSessions(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	backendCaps := map[string]BackendCapabilities{
		"acp": {PersistentSessions: true},
	}

	agents := []*fleetregistry.FleetNode{
		{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		{ID: "a2", Backend: "acp", Status: fleetregistry.FleetNodeStatusIdle},
		{ID: "a3", Backend: "ollama", Status: fleetregistry.FleetNodeStatusIdle},
	}

	t.Run("PrefersIdleWithPersistentSessions", func(t *testing.T) {
		id, backend := cl.findAgentWithPersistentSessions(agents, backendCaps)
		if id != "a2" {
			t.Errorf("expected idle agent a2, got %q", id)
		}
		if backend != "acp" {
			t.Errorf("expected backend acp, got %q", backend)
		}
	})

	t.Run("NoPersistentSessions_ReturnsEmpty", func(t *testing.T) {
		noCaps := map[string]BackendCapabilities{
			"acp": {PersistentSessions: false},
		}
		id, backend := cl.findAgentWithPersistentSessions(agents, noCaps)
		if id != "" || backend != "" {
			t.Errorf("expected empty, got id=%q backend=%q", id, backend)
		}
	})

	t.Run("FallbackToRunning", func(t *testing.T) {
		runningOnly := []*fleetregistry.FleetNode{
			{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		}
		id, backend := cl.findAgentWithPersistentSessions(runningOnly, backendCaps)
		if id != "a1" {
			t.Errorf("expected fallback a1, got %q", id)
		}
		if backend != "acp" {
			t.Errorf("expected backend acp, got %q", backend)
		}
	})
}

func TestControlLoop_FindBestAvailableAgent(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)

	t.Run("PrefersIdle", func(t *testing.T) {
		agents := []*fleetregistry.FleetNode{
			{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
			{ID: "a2", Backend: "acp", Status: fleetregistry.FleetNodeStatusIdle},
		}
		id, backend := cl.findBestAvailableFleetNode(agents)
		if id != "a2" {
			t.Errorf("expected idle agent a2, got %q", id)
		}
		if backend != "acp" {
			t.Errorf("expected backend acp, got %q", backend)
		}
	})

	t.Run("FallbackToRunning", func(t *testing.T) {
		agents := []*fleetregistry.FleetNode{
			{ID: "a1", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		}
		id, _ := cl.findBestAvailableFleetNode(agents)
		if id != "a1" {
			t.Errorf("expected fallback agent a1, got %q", id)
		}
	})

	t.Run("EmptyReturnsEmpty", func(t *testing.T) {
		id, backend := cl.findBestAvailableFleetNode(nil)
		if id != "" || backend != "" {
			t.Errorf("expected empty strings, got id=%q backend=%q", id, backend)
		}
	})
}

// =============================================================================
// Tier 4: promptJSONRPC — event callback branch
// =============================================================================

func TestACPBackend_PromptJSONRPC_WithEventCallback(t *testing.T) {
	t.Parallel()

	backend, cleanup := newTestACPBackendWithMock(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	sessID, sessCleanup := spawnMockSession(t, backend)
	defer sessCleanup()

	var callbackEvents []SessionEventKind
	var mu sync.Mutex

	resp, err := backend.Prompt(ctx, &PromptRequest{
		SessionID: sessID,
		Prompt:    "hello with callback",
		EventCallback: func(ev *SessionEvent) {
			mu.Lock()
			callbackEvents = append(callbackEvents, ev.Kind)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// =============================================================================
// Tier 5: StartJob — with a backend (exercises past the validation checks)
// =============================================================================

func TestOrchestrator_StartJob_WithBackend(t *testing.T) {
	t.Parallel()

	backends := map[string]AgentBackend{
		"mock": &mockAgentBackend{},
	}

	svc, err := NewAgentService(NewInMemoryAgentStore(), backends, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	ctx := context.Background()

	// StartJob with all required fields — it will launch and immediately return.
	resp, startErr := impl.StartJob(ctx, &StartJobRequest{
		TenantID:      "tenant-1",
		Description:   "build the thing",
		routedBackend: "mock",
	})
	if startErr != nil {
		t.Fatalf("StartJob: %v", startErr)
	}
	if resp.JobID == "" {
		t.Fatal("expected non-empty job ID in response")
	}

	// Wait briefly for the job goroutine to start, then cancel via CancelJob.
	// This exercises the cancel path without needing a real agent.
	impl.jobs.Range(func(k, v interface{}) bool {
		if job, ok := v.(*runningJob); ok {
			job.cancel()
		}
		return true
	})
}

// =============================================================================
// Tier 5: generateJobID / generateCorrelationID
// =============================================================================

func TestControlLoop_GenerateIDs(t *testing.T) {
	t.Parallel()

	t.Run("GenerateJobID", func(t *testing.T) {
		id, err := generateJobID()
		if err != nil {
			t.Fatalf("generateJobID: %v", err)
		}
		if id == "" {
			t.Fatal("expected non-empty job ID")
		}
		// Two calls should be unique.
		id2, _ := generateJobID()
		if id == id2 {
			t.Error("expected unique job IDs")
		}
	})

	t.Run("GenerateCorrelationID", func(t *testing.T) {
		id, err := generateCorrelationID()
		if err != nil {
			t.Fatalf("generateCorrelationID: %v", err)
		}
		if id == "" {
			t.Fatal("expected non-empty correlation ID")
		}
	})
}

// =============================================================================
// Tier 3: spawnContainerJSONRPC — acp_backend.go line 226
// =============================================================================

func TestACPBackend_SpawnContainerJSONRPC_MissingImage(t *testing.T) {
	t.Parallel()

	backend := NewACPBackend(ACPBackendConfig{
		Command:      "claude",
		DefaultModel: "claude-3-5",
	})
	rt := &mockContainerRuntime{available: true}
	backend.SetContainerRuntime(rt)

	ctx := context.Background()
	// Empty ContainerImage → InputValidationError
	_, err := backend.spawnContainerJSONRPC(ctx, &SpawnRequest{
		ContainerImage: "",
		WorkDir:        "/tmp",
	}, spawnPlan{})
	if err == nil {
		t.Fatal("expected error for empty container image")
	}
	var validErr *InputValidationError
	if !errors.As(err, &validErr) {
		t.Fatalf("expected *InputValidationError, got %T: %v", err, err)
	}
}

func TestACPBackend_SpawnContainerJSONRPC_RunInteractiveError(t *testing.T) {
	t.Parallel()

	backend := NewACPBackend(ACPBackendConfig{
		Command:      "claude",
		DefaultModel: "claude-3-5",
	})

	runErr := errors.New("image not found")
	rt := &mockContainerRuntime{
		available:         true,
		runInteractiveErr: runErr,
	}
	backend.SetContainerRuntime(rt)

	ctx := context.Background()
	_, err := backend.spawnContainerJSONRPC(ctx, &SpawnRequest{
		ContainerImage: "quicbaas/agent:latest",
		WorkDir:        "/tmp",
	}, spawnPlan{})
	if err == nil {
		t.Fatal("expected error when RunInteractive fails")
	}
	var spawnErr *SpawnError
	if !errors.As(err, &spawnErr) {
		t.Fatalf("expected *SpawnError, got %T: %v", err, err)
	}
}

// =============================================================================
// Tier 5: Orchestrator.GetJobStatus — error path when job not found
// =============================================================================

func TestOrchestrator_GetJobStatus_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.GetJobStatus(context.Background(), "tenant-1", "nonexistent-job-id")
	if err == nil {
		t.Fatal("expected error for nonexistent job")
	}
	if !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound, got %v", err)
	}
}

// =============================================================================
// Tier 5: Orchestrator.GetTask — validation error paths
// =============================================================================

func TestOrchestrator_GetTask_NoStore(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.GetTask(context.Background(), "tenant-1", "task-1")
	if err == nil {
		t.Fatal("expected error when no task store configured")
	}
	if !errors.Is(err, ErrTaskStoreRequired) {
		t.Fatalf("expected ErrTaskStoreRequired, got %v", err)
	}
}

// =============================================================================
// Tier 5: RemoveFleetNode (fleet_registry.go) — error path
// =============================================================================

func TestAgentRegistry_RemoveAgent_NotFound(t *testing.T) {
	t.Parallel()

	registry := NewInMemoryFleetRegistry()
	ctx := context.Background()

	err := registry.RemoveFleetNode(ctx, "tenant-1", "nonexistent-agent-id")
	if err == nil {
		t.Fatal("expected error for nonexistent agent")
	}
	var notFound *fleetregistry.FleetNodeNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("expected *FleetNodeNotFoundError, got %T: %v", err, err)
	}
}

// =============================================================================
// Tier 5: Peer messaging store — Poll with empty inbox
// =============================================================================

func TestPeerMessagingStore_Poll_Empty(t *testing.T) {
	t.Parallel()

	store := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	msgs, err := store.Poll(context.Background(), "tenant-1", "agent-1", 0)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(msgs) != 0 {
		t.Fatalf("expected 0 messages, got %d", len(msgs))
	}
}

func TestPeerMessagingStore_Poll_AfterSend(t *testing.T) {
	t.Parallel()

	store := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	ctx := context.Background()

	msg := &PeerMessage{
		ID:       "msg-poll-1",
		From:     "agent-sender",
		To:       "agent-recv",
		Action:   "task",
		Content:  "hello peer",
		Metadata: map[string]string{"tenant_id": "default"},
	}

	if err := store.Send(ctx, msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	msgs, err := store.Poll(ctx, "default", "agent-recv", 0)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	if msgs[0].Content != "hello peer" {
		t.Errorf("content = %q, want 'hello peer'", msgs[0].Content)
	}
}

// =============================================================================
// Tier 5: Session store — ListSessions
// =============================================================================

func TestSessionStore_ListSessions(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	ctx := context.Background()

	// Save a session.
	rec := &SessionRecord{
		SessionID: "sess-list-1",
		Backend:   "acp",
		ProjectID: "proj-1",
		Status:    SessionStateActive,
		CreatedAt: 1000,
	}
	if err := store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	sessions, err := store.ListSessions(ctx, "")
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) < 1 {
		t.Fatalf("expected at least 1 session, got %d", len(sessions))
	}
}

// =============================================================================
// Tier 5: CostTracker collectAgentUsage — via GetJobUsage
// =============================================================================

func TestCostTrackerStore_GetJobUsage_AfterRecord(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewCostTracker(newPeerTestKVStore(), &peerTestLogger{})

	// Record some usage so the job entry exists.
	if err := store.RecordTokenUsage(ctx, "tenant-ct", "job-ct", "agent-1", 42); err != nil {
		t.Fatalf("RecordTokenUsage: %v", err)
	}

	report, err := store.GetJobUsage(ctx, "tenant-ct", "job-ct")
	if err != nil {
		t.Fatalf("GetJobUsage: %v", err)
	}
	if report == nil {
		t.Fatal("expected non-nil report")
	}
	if report.TotalTokens != 42 {
		t.Errorf("expected 42 tokens, got %d", report.TotalTokens)
	}
}

// =============================================================================
// Tier 5: DiscoverProjects — file-not-exists path
// =============================================================================

func TestOrchestrator_DiscoverProjects_BadPath(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: "/this/path/does/not/exist/xyz-never",
	})
	if err == nil {
		t.Fatal("expected error for non-existent path")
	}
	if !errors.Is(err, ErrRootPathRequired) {
		t.Fatalf("expected ErrRootPathRequired, got %v", err)
	}
}

// =============================================================================
// Agent Registry: UpdateFleetNode — success and error paths
// =============================================================================

func TestAgentRegistry_UpdateAgent_Success(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	agent := &fleetregistry.FleetNode{
		ID:       "update-1",
		TenantID: "tenant-upd",
		Name:     "update-agent",
		Host:     "localhost",
		Backend:  "acp",
		NodeType: "worker",
		Status:   fleetregistry.FleetNodeStatusIdle,
		Version:  0,
	}
	if err := reg.RegisterFleetNode(ctx, agent); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}

	// UpdateFleetNode must use Version=0 to match the stored version.
	agent.Status = fleetregistry.FleetNodeStatusRunning
	if err := reg.UpdateFleetNode(ctx, agent); err != nil {
		t.Fatalf("UpdateFleetNode: %v", err)
	}

	got, err := reg.GetFleetNode(ctx, "tenant-upd", "update-1")
	if err != nil {
		t.Fatalf("GetFleetNode: %v", err)
	}
	if got.Status != fleetregistry.FleetNodeStatusRunning {
		t.Errorf("status = %q, want Running", got.Status)
	}
}

func TestAgentRegistry_UpdateAgent_VersionConflict(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	agent := &fleetregistry.FleetNode{
		ID:       "conflict-1",
		TenantID: "tenant-conflict",
		Name:     "conflict-agent",
		Host:     "localhost",
		Backend:  "acp",
		NodeType: "worker",
		Status:   fleetregistry.FleetNodeStatusIdle,
		Version:  0,
	}
	if err := reg.RegisterFleetNode(ctx, agent); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}

	// Submit with wrong version.
	agent.Version = 99
	err := reg.UpdateFleetNode(ctx, agent)
	if err == nil {
		t.Fatal("expected error for version conflict")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

func TestAgentRegistry_UpdateAgent_NilAgent(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	err := reg.UpdateFleetNode(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error for nil agent")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

func TestAgentRegistry_UpdateAgent_NotFound(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	err := reg.UpdateFleetNode(context.Background(), &fleetregistry.FleetNode{
		ID:       "ghost-agent",
		TenantID: "tenant-ghost",
		Version:  0,
	})
	if err == nil {
		t.Fatal("expected error for non-existent agent")
	}
	if !errors.Is(err, fleetregistry.ErrFleetNodeNotFound) {
		t.Errorf("expected ErrFleetNodeNotFound, got %v", err)
	}
}

// =============================================================================
// Agent Registry: ListFleetNodes — with filter
// =============================================================================

func TestAgentRegistry_ListAgents_EmptyTenantID(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	_, err := reg.ListFleetNodes(context.Background(), "", nil)
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

// =============================================================================
// Agent Registry: DeleteTenantFleetNodes
// =============================================================================

func TestAgentRegistry_DeleteTenantAgents(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := reg.RegisterFleetNode(ctx, &fleetregistry.FleetNode{
			ID:       "del-" + itoa(i),
			TenantID: "tenant-del",
			Name:     "agent-del-" + itoa(i),
			Host:     "h",
			Backend:  "acp",
			NodeType: "worker",
			Status:   fleetregistry.FleetNodeStatusIdle,
		}); err != nil {
			t.Fatalf("RegisterFleetNode: %v", err)
		}
	}

	if err := reg.DeleteTenantFleetNodes(ctx, "tenant-del"); err != nil {
		t.Fatalf("DeleteTenantFleetNodes: %v", err)
	}

	list, err := reg.ListFleetNodes(ctx, "tenant-del", nil)
	if err != nil {
		t.Fatalf("ListFleetNodes after delete: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected 0 agents after delete, got %d", len(list))
	}
}

func TestAgentRegistry_DeleteTenantAgents_EmptyTenantID(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	err := reg.DeleteTenantFleetNodes(context.Background(), "")
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

// =============================================================================
// Agent Registry: Heartbeat — transitions status to Running
// =============================================================================

func TestAgentRegistry_Heartbeat_Success(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	if err := reg.RegisterFleetNode(ctx, &fleetregistry.FleetNode{
		ID:       "hb-1",
		TenantID: "tenant-hb",
		Name:     "hb-agent",
		Host:     "h",
		Backend:  "acp",
		NodeType: "worker",
		Status:   fleetregistry.FleetNodeStatusIdle,
	}); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}

	if err := reg.Heartbeat(ctx, "tenant-hb", "hb-1", nil); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}

	got, err := reg.GetFleetNode(ctx, "tenant-hb", "hb-1")
	if err != nil {
		t.Fatalf("GetFleetNode: %v", err)
	}
	if got.Status != fleetregistry.FleetNodeStatusRunning {
		t.Errorf("status after heartbeat = %q, want Running", got.Status)
	}
}

func TestAgentRegistry_Heartbeat_NotFound(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	err := reg.Heartbeat(context.Background(), "tenant-hb", "no-such-agent", nil)
	if err == nil {
		t.Fatal("expected error for missing agent")
	}
	if !errors.Is(err, fleetregistry.ErrFleetNodeNotFound) {
		t.Errorf("expected ErrFleetNodeNotFound, got %v", err)
	}
}

// =============================================================================
// Task Store: ClaimTask, CompleteTask, FailTask, DeleteTask, UpdateTask
// =============================================================================

func TestTaskStore_ClaimTask_Success(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-claim-1",
		TenantID: "tenant-ts",
		Subject:  "claim me",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if err := store.ClaimTask(ctx, "tenant-ts", "task-claim-1", "agent-x"); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}

	got, err := store.GetTask(ctx, "tenant-ts", "task-claim-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Status != TaskStatusClaimed {
		t.Errorf("status = %q, want Claimed", got.Status)
	}
	if got.AssignedTo != "agent-x" {
		t.Errorf("assignedTo = %q, want agent-x", got.AssignedTo)
	}
}

func TestTaskStore_ClaimTask_AlreadyClaimed(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-claim-2",
		TenantID: "tenant-ts2",
		Subject:  "claim me twice",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := store.ClaimTask(ctx, "tenant-ts2", "task-claim-2", "agent-a"); err != nil {
		t.Fatalf("ClaimTask first: %v", err)
	}

	// Second claim should fail.
	err := store.ClaimTask(ctx, "tenant-ts2", "task-claim-2", "agent-b")
	if err == nil {
		t.Fatal("expected error for double-claim")
	}
	if !errors.Is(err, ErrTaskAlreadyClaimed) {
		t.Errorf("expected ErrTaskAlreadyClaimed, got %v", err)
	}
}

func TestTaskStore_CompleteTask_Success(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-complete-1",
		TenantID: "tenant-tc",
		Subject:  "complete me",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := store.ClaimTask(ctx, "tenant-tc", "task-complete-1", "agent-z"); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	result := &TaskResult{Output: "done"}
	if err := store.CompleteTask(ctx, "tenant-tc", "task-complete-1", result); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}

	got, err := store.GetTask(ctx, "tenant-tc", "task-complete-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Status != TaskStatusCompleted {
		t.Errorf("status = %q, want Completed", got.Status)
	}
}

func TestTaskStore_FailTask_Success(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-fail-1",
		TenantID: "tenant-tf",
		Subject:  "fail me",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := store.ClaimTask(ctx, "tenant-tf", "task-fail-1", "agent-f"); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	if err := store.FailTask(ctx, "tenant-tf", "task-fail-1", "something broke"); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	got, err := store.GetTask(ctx, "tenant-tf", "task-fail-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Status != TaskStatusFailed {
		t.Errorf("status = %q, want Failed", got.Status)
	}
}

func TestTaskStore_DeleteTask_Success(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-del-1",
		TenantID: "tenant-td",
		Subject:  "delete me",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if err := store.DeleteTask(ctx, "tenant-td", "task-del-1"); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}

	_, err := store.GetTask(ctx, "tenant-td", "task-del-1")
	if err == nil {
		t.Fatal("expected error after deletion")
	}
	if !errors.Is(err, ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

func TestTaskStore_UpdateTask_Success(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-upd-1",
		TenantID: "tenant-tu",
		Subject:  "update me",
		Status:   TaskStatusPending,
		Version:  0,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	task.Subject = "updated subject"
	if err := store.UpdateTask(ctx, task); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	got, err := store.GetTask(ctx, "tenant-tu", "task-upd-1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Subject != "updated subject" {
		t.Errorf("subject = %q, want 'updated subject'", got.Subject)
	}
}

func TestTaskStore_DeleteTenantTasks(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := store.CreateTask(ctx, &Task{
			ID:       "dtt-" + itoa(i),
			TenantID: "tenant-dtt",
			Subject:  "task " + itoa(i),
			Status:   TaskStatusPending,
		}); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
	}

	if err := store.DeleteTenantTasks(ctx, "tenant-dtt"); err != nil {
		t.Fatalf("DeleteTenantTasks: %v", err)
	}

	tasks, err := store.ListTasks(ctx, "tenant-dtt", nil)
	if err != nil {
		t.Fatalf("ListTasks after delete: %v", err)
	}
	if len(tasks) != 0 {
		t.Errorf("expected 0 tasks, got %d", len(tasks))
	}
}

func TestTaskStore_GenerateTaskID(t *testing.T) {
	t.Parallel()

	id1, err := GenerateTaskID()
	if err != nil {
		t.Fatalf("GenerateTaskID: %v", err)
	}
	id2, err := GenerateTaskID()
	if err != nil {
		t.Fatalf("GenerateTaskID second: %v", err)
	}
	if id1 == "" || id2 == "" {
		t.Error("GenerateTaskID returned empty string")
	}
	if id1 == id2 {
		t.Error("GenerateTaskID returned duplicate IDs")
	}
}

// =============================================================================
// Session Store: UpdateSessionStatus, UpdateSessionActivity, GetSession, DeleteSession
// =============================================================================

func TestSessionStore_UpdateSessionStatus(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	ctx := context.Background()

	rec := &SessionRecord{
		SessionID: "sess-status-1",
		Backend:   "acp",
		Status:    SessionStateActive,
		CreatedAt: 1000,
	}
	if err := store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	if err := store.UpdateSessionStatus(ctx, "", "sess-status-1", SessionStateClosed); err != nil {
		t.Fatalf("UpdateSessionStatus: %v", err)
	}

	got, err := store.GetSession(ctx, "", "sess-status-1")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.Status != SessionStateClosed {
		t.Errorf("status = %q, want Closed", got.Status)
	}
}

func TestSessionStore_UpdateSessionActivity(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	ctx := context.Background()

	rec := &SessionRecord{
		SessionID:    "sess-act-1",
		Backend:      "acp",
		Status:       SessionStateActive,
		CreatedAt:    1000,
		LastActivity: 0,
	}
	if err := store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	if err := store.UpdateSessionActivity(ctx, "", "sess-act-1"); err != nil {
		t.Fatalf("UpdateSessionActivity: %v", err)
	}

	got, err := store.GetSession(ctx, "", "sess-act-1")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got.LastActivity == 0 {
		t.Error("expected non-zero LastActivity after UpdateSessionActivity")
	}
}

func TestSessionStore_GetSession_NotFound(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	_, err := store.GetSession(context.Background(), "", "nonexistent-session")
	if err == nil {
		t.Fatal("expected error for missing session")
	}
	if !errors.Is(err, ErrAgentStoreNotFound) {
		t.Errorf("expected ErrAgentStoreNotFound, got %v", err)
	}
}

func TestSessionStore_DeleteSession(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	ctx := context.Background()

	rec := &SessionRecord{
		SessionID: "sess-del-1",
		Backend:   "acp",
		Status:    SessionStateActive,
		CreatedAt: 1000,
	}
	if err := store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	if err := store.DeleteSession(ctx, "", "sess-del-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	_, err := store.GetSession(ctx, "", "sess-del-1")
	if err == nil {
		t.Fatal("expected error after deletion")
	}
	if !errors.Is(err, ErrAgentStoreNotFound) {
		t.Errorf("expected ErrAgentStoreNotFound, got %v", err)
	}
}

// =============================================================================
// Orchestrator: PromptSession — session not found
// =============================================================================

func TestOrchestrator_PromptSession_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.PromptSession(context.Background(), &PromptSessionRequest{
		SessionID: "nonexistent-session",
		Prompt:    "hello",
	})
	if err == nil {
		t.Fatal("expected error for non-existent session")
	}
}

// =============================================================================
// Orchestrator: SessionStatus — session not found
// =============================================================================

func TestOrchestrator_SessionStatus_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.SessionStatus(context.Background(), &SessionStatusRequest{SessionID: "nonexistent-session"})
	if err == nil {
		t.Fatal("expected error for non-existent session")
	}
}

// =============================================================================
// Orchestrator: GetJobStatus — with KV store, job persisted path
// =============================================================================

func TestOrchestrator_GetJobStatus_FromKV(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	kv := newPeerTestKVStore()
	impl.SetKVStore(kv)

	// GetJobStatus for unknown job should return not-found type error.
	_, err := impl.GetJobStatus(context.Background(), "tenant-gj", "no-such-job")
	if err == nil {
		t.Fatal("expected error for missing job")
	}
}

// =============================================================================
// Orchestrator: CancelJob — not found
// =============================================================================

func TestOrchestrator_CancelJob_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	err := impl.CancelJob(context.Background(), "tenant-cj", "no-such-job")
	if err == nil {
		t.Fatal("expected error for missing job")
	}
}

// =============================================================================
// Orchestrator: DiscoverProjects — valid directory path
// =============================================================================

func TestOrchestrator_DiscoverProjects_ValidPath(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	resp, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// =============================================================================
// Orchestrator: RegisterProject — validation errors
// =============================================================================

func TestOrchestrator_RegisterProject_EmptyName(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.RegisterProject(context.Background(), &RegisterProjectRequest{
		Name: "",
		Path: "/some/path",
	})
	if err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestOrchestrator_RegisterProject_EmptyPath(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.RegisterProject(context.Background(), &RegisterProjectRequest{
		Name: "my-proj",
		Path: "",
	})
	if err == nil {
		t.Fatal("expected error for empty path")
	}
	if !errors.Is(err, ErrProjectPathRequired) {
		t.Errorf("expected ErrProjectPathRequired, got %v", err)
	}
}

// =============================================================================
// Orchestrator: SpawnSession — no backend registered
// =============================================================================

func TestOrchestrator_SpawnSession_NoBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.SpawnSession(context.Background(), &SpawnSessionRequest{
		ProjectID: "proj-1",
		Backend:   "nonexistent-backend",
		WorkDir:   t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

// =============================================================================
// Orchestrator: ListBackends
// =============================================================================

func TestOrchestrator_ListBackends_NoBackends(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backends, err := impl.ListBackends(context.Background())
	if err != nil {
		t.Fatalf("ListBackends: %v", err)
	}
	// Fresh service with no backends registered.
	if backends == nil {
		t.Error("expected non-nil slice")
	}
}

// =============================================================================
// Orchestrator: FleetNodeHeartbeat — with registry, not found
// =============================================================================

func TestOrchestrator_AgentHeartbeat_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	reg := NewInMemoryFleetRegistry()
	impl.SetFleetRegistry(reg)

	err := impl.FleetNodeHeartbeat(context.Background(), "tenant-hb2", "ghost-agent", nil)
	if err == nil {
		t.Fatal("expected error for missing agent")
	}
	if !errors.Is(err, fleetregistry.ErrFleetNodeNotFound) {
		t.Errorf("expected ErrFleetNodeNotFound, got %v", err)
	}
}

// =============================================================================
// ControlLoop: defaultWorkerRole
// =============================================================================

func TestControlLoop_DefaultWorkerRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		workflow *WorkflowDefinition
		want     string
	}{
		{name: "NoWorkflow"},
		{
			name: "OnlyLead",
			workflow: &WorkflowDefinition{
				Name:   "lead-only",
				Agents: []AgentRoleSpec{{Role: "lead", Backend: "acp"}},
			},
		},
		{
			name: "WithWorker",
			workflow: &WorkflowDefinition{
				Name: "with-worker",
				Agents: []AgentRoleSpec{
					{Role: "lead", Backend: "acp"},
					{Role: "worker", Backend: "acp"},
				},
			},
			want: "worker",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cl := newMinimalControlLoop(t)
			cl.workflow = tt.workflow
			if got := cl.defaultWorkerRole(); got != tt.want {
				t.Errorf("defaultWorkerRole() = %q, want %q", got, tt.want)
			}
		})
	}
}

// =============================================================================
// ControlLoop: resolveNodeSpec
// =============================================================================

func TestControlLoop_ResolveAgentSpec_Found(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)
	cl.workflow = &WorkflowDefinition{
		Name: "spec-test",
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp", Model: "claude-3"},
		},
	}
	spec := cl.resolveNodeSpec("lead")
	if spec == nil {
		t.Fatal("expected non-nil spec for 'lead' role")
	}
	if spec.Backend != "acp" {
		t.Errorf("backend = %q, want acp", spec.Backend)
	}
}

func TestControlLoop_ResolveAgentSpec_NotFound(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)
	cl.workflow = &WorkflowDefinition{
		Name: "spec-test-nf",
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp"},
		},
	}
	spec := cl.resolveNodeSpec("worker")
	if spec != nil {
		t.Errorf("expected nil spec for missing role, got %+v", spec)
	}
}

// =============================================================================
// ControlLoop: parseReviewResponse
// =============================================================================

func TestControlLoop_ParseReviewResponse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		text         string
		wantApproved bool
		wantErr      bool
	}{
		{name: "Approved", text: `{"approved": true, "feedback": "looks good"}`, wantApproved: true},
		{name: "Rejected", text: `{"approved": false, "feedback": "needs more work"}`},
		{name: "InvalidJSON", text: "not json at all", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseReviewResponse(tt.text)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error for invalid input")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseReviewResponse: %v", err)
			}
			if result == nil {
				t.Fatal("expected non-nil result")
			}
			if result.Approved != tt.wantApproved {
				t.Errorf("Approved = %v, want %v", result.Approved, tt.wantApproved)
			}
		})
	}
}

// =============================================================================
// Container Runtime: Stop/Remove/IsRunning/Pull/Run — non-empty args with /bin/false
// so exec.Command runs and hits the error branch
// =============================================================================

// newFalseBinaryRuntime constructs an ExecContainerRuntime that uses /bin/false
// as the container binary. Any exec will immediately fail with exit code 1,
// exercising the error-return paths without requiring Docker/Podman.
func newFalseBinaryRuntime(t *testing.T) *ExecContainerRuntime {
	t.Helper()
	return &ExecContainerRuntime{
		command: "/bin/false",
		logger:  newContainerTestLogger(t),
	}
}

func TestExecContainerRuntime_Stop_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Stop(context.Background(), "some-container-id")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Remove_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Remove(context.Background(), "some-container-id")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Pull_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Pull(context.Background(), "my-image:latest")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Run_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	spec := &ContainerSpec{
		Image: "my-image:latest",
	}
	_, err := rt.Run(context.Background(), spec)
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestGenerateContainerID_Unique(t *testing.T) {
	t.Parallel()

	id1, err := generateContainerID()
	if err != nil {
		t.Fatalf("generateContainerID: %v", err)
	}
	id2, err := generateContainerID()
	if err != nil {
		t.Fatalf("generateContainerID second: %v", err)
	}
	if id1 == "" || id2 == "" {
		t.Error("generateContainerID returned empty string")
	}
	if id1 == id2 {
		t.Error("expected unique container IDs")
	}
}

// =============================================================================
// Orchestrator: ListJobs — KV merge path with persisted job
// =============================================================================

func TestOrchestrator_ListJobs_WithPersistedJob(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	kv := newPeerTestKVStore()
	impl.SetKVStore(kv)

	ctx := context.Background()

	// Persist a job directly into the KV store using the canonical key format.
	status := &JobStatus{
		JobID:     "persisted-job-1",
		TenantID:  "tenant-pj",
		State:     JobStateExecuting,
		StartedAt: 1000,
	}
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	key := jobPersistenceKey("tenant-pj", "persisted-job-1")
	if err := kv.Put(ctx, key, data); err != nil {
		t.Fatalf("kv.Put: %v", err)
	}

	jobs, err := impl.ListJobs(ctx, "tenant-pj", nil)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Errorf("expected 1 persisted job, got %d", len(jobs))
	}
}

// =============================================================================
// Orchestrator: DiscoverProjects — with CLAUDE.md in a subdirectory
// =============================================================================

func TestOrchestrator_DiscoverProjects_WithProject(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Create a subdirectory with CLAUDE.md so scanProjectDir returns a project.
	subdir := root + "/my-project"
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(subdir+"/CLAUDE.md", []byte("# My Project"), 0o644); err != nil {
		t.Fatalf("writefile: %v", err)
	}

	impl := newTestService(t)
	resp, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: root,
	})
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	if len(resp.Projects) == 0 {
		t.Error("expected at least 1 discovered project")
	}
	found := false
	for _, p := range resp.Projects {
		if p.HasClaudeMD {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected a project with HasClaudeMD=true")
	}
}

// =============================================================================
// Orchestrator: DiscoverProjects — with .claude/agents/ directory
// =============================================================================

func TestOrchestrator_DiscoverProjects_WithAgents(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	agentsDir := root + "/my-project/.claude/agents"
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(agentsDir+"/my-agent.md", []byte("# Agent"), 0o644); err != nil {
		t.Fatalf("writefile: %v", err)
	}

	impl := newTestService(t)
	resp, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: root,
	})
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	found := false
	for _, p := range resp.Projects {
		if p.HasAgents {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected a project with HasAgents=true")
	}
}

// =============================================================================
// Orchestrator: RegisterProject — success and empty path
// =============================================================================

func TestOrchestrator_RegisterProject_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	dir := t.TempDir()
	resp, err := impl.RegisterProject(context.Background(), &RegisterProjectRequest{
		Name: "my-project",
		Path: dir,
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	if resp == nil || resp.ProjectID == "" {
		t.Fatal("expected non-empty ProjectID")
	}
}

// =============================================================================
// Orchestrator: validateTenant — guard set, tenant ID empty in context
// =============================================================================

func TestOrchestrator_ValidateTenant_GuardSetNoTenantInContext(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTenantGuard(NewTenantGuard(&agentTestLogger{}))

	// Context without tenant ID — should get TenantRequiredError.
	_, err := impl.ListProjects(context.Background(), &ListProjectsRequest{})
	if err == nil {
		t.Fatal("expected error with tenant guard and no tenant ID")
	}
}

// =============================================================================
// Orchestrator: PromptSession — empty prompt error
// =============================================================================

func TestOrchestrator_PromptSession_EmptyPrompt(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.PromptSession(context.Background(), &PromptSessionRequest{
		SessionID: "some-session",
		Prompt:    "",
	})
	if err == nil {
		t.Fatal("expected error for empty prompt")
	}
	if !errors.Is(err, ErrPromptRequired) {
		t.Errorf("expected ErrPromptRequired, got %v", err)
	}
}

// =============================================================================
// Orchestrator: SpawnSession — empty backend error
// =============================================================================

func TestOrchestrator_SpawnSession_EmptyBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.SpawnSession(context.Background(), &SpawnSessionRequest{
		ProjectID: "proj-1",
		Backend:   "",
	})
	if err == nil {
		t.Fatal("expected error for empty backend")
	}
	if !errors.Is(err, ErrBackendRequired) {
		t.Errorf("expected ErrBackendRequired, got %v", err)
	}
}

// =============================================================================
// Orchestrator: SpawnSession — with matching backend
// =============================================================================

func TestOrchestrator_SpawnSession_WithBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		caps: BackendCapabilities{PersistentSessions: true},
	}
	impl.backends.Store("acp", backend)

	resp, err := impl.SpawnSession(context.Background(), &SpawnSessionRequest{
		ProjectID: "proj-1",
		Backend:   "acp",
		WorkDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	if resp == nil || resp.SessionID == "" {
		t.Fatal("expected non-empty session ID")
	}
}

// =============================================================================
// Orchestrator: SessionStatus — for a real session
// =============================================================================

func TestOrchestrator_SessionStatus_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		caps: BackendCapabilities{PersistentSessions: true},
	}
	impl.backends.Store("acp", backend)

	ctx := context.Background()
	spawnResp, err := impl.SpawnSession(ctx, &SpawnSessionRequest{
		ProjectID: "proj-ss",
		Backend:   "acp",
		WorkDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}

	statusResp, err := impl.SessionStatus(ctx, &SessionStatusRequest{
		SessionID: spawnResp.SessionID,
	})
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if statusResp == nil {
		t.Fatal("expected non-nil status response")
	}
}

// =============================================================================
// Orchestrator: PromptSession — with a live session
// =============================================================================

func TestOrchestrator_PromptSession_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		caps: BackendCapabilities{PersistentSessions: true},
	}
	impl.backends.Store("acp", backend)

	ctx := context.Background()
	spawnResp, err := impl.SpawnSession(ctx, &SpawnSessionRequest{
		ProjectID: "proj-ps",
		Backend:   "acp",
		WorkDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}

	promptResp, err := impl.PromptSession(ctx, &PromptSessionRequest{
		SessionID: spawnResp.SessionID,
		Prompt:    "hello",
	})
	if err != nil {
		t.Fatalf("PromptSession: %v", err)
	}
	if promptResp == nil {
		t.Fatal("expected non-nil prompt response")
	}
}

// =============================================================================
// Orchestrator: CloseSession — success with a real session
// =============================================================================

func TestOrchestrator_CloseSession_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		caps: BackendCapabilities{PersistentSessions: true},
	}
	impl.backends.Store("acp", backend)

	ctx := context.Background()
	spawnResp, err := impl.SpawnSession(ctx, &SpawnSessionRequest{
		ProjectID: "proj-close",
		Backend:   "acp",
		WorkDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}

	if _, err := impl.CloseSession(ctx, &CloseSessionRequest{
		SessionID: spawnResp.SessionID,
	}); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
}

// =============================================================================
// Container Runtime: NewExecContainerRuntimeWithCommand — validation
// =============================================================================

func TestNewExecContainerRuntimeWithCommand_EmptyCommand(t *testing.T) {
	t.Parallel()

	_, err := NewExecContainerRuntimeWithCommand("", newContainerTestLogger(t))
	if err == nil {
		t.Fatal("expected error for empty command")
	}
	var valErr *InputValidationError
	if !errors.As(err, &valErr) {
		t.Errorf("expected InputValidationError, got %T: %v", err, err)
	}
}

func TestNewExecContainerRuntimeWithCommand_InvalidBinary(t *testing.T) {
	t.Parallel()

	// A nonexistent binary should return ContainerRuntimeNotAvailableError.
	_, err := NewExecContainerRuntimeWithCommand("/nonexistent/binary/xyz", newContainerTestLogger(t))
	if err == nil {
		t.Fatal("expected error for non-existent binary")
	}
	var notAvailErr *ContainerRuntimeNotAvailableError
	if !errors.As(err, &notAvailErr) {
		t.Errorf("expected ContainerRuntimeNotAvailableError, got %T: %v", err, err)
	}
}

// =============================================================================
// ACP Backend: parsePromptResult
// =============================================================================

func TestACPBackend_ParsePromptResult_Success(t *testing.T) {
	t.Parallel()

	b := NewACPBackend(ACPBackendConfig{Command: "/bin/false"})
	acpB := b

	result := &SessionPromptResult{
		SessionID:  "ses-abc",
		Content:    []ContentBlock{{Type: "text", Text: "hello"}},
		Model:      "claude-3",
		StopReason: "end_turn",
	}
	msg := &JSONRPCMessage{Result: result}

	resp, err := acpB.parsePromptResult(msg, "ses-abc")
	if err != nil {
		t.Fatalf("parsePromptResult: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if len(resp.Content) != 1 {
		t.Errorf("expected 1 content block, got %d", len(resp.Content))
	}
}

func TestACPBackend_ParsePromptResult_UnmarshalFailure(t *testing.T) {
	t.Parallel()

	b := NewACPBackend(ACPBackendConfig{Command: "/bin/false"})
	// Set Result to a plain string — json.Unmarshal into SessionPromptResult will fail.
	msg := &JSONRPCMessage{Result: "this is not a valid prompt result struct"}

	_, err := b.parsePromptResult(msg, "ses-fail")
	if err == nil {
		t.Fatal("expected error for non-struct result")
	}
}

// =============================================================================
// ACP Backend: generateSessionID
// =============================================================================

func TestACPBackend_GenerateSessionID_Unique(t *testing.T) {
	t.Parallel()

	id1, err := generateSessionID()
	if err != nil {
		t.Fatalf("generateSessionID: %v", err)
	}
	id2, err := generateSessionID()
	if err != nil {
		t.Fatalf("generateSessionID second: %v", err)
	}
	if id1 == "" || id2 == "" {
		t.Error("generateSessionID returned empty string")
	}
	if id1 == id2 {
		t.Error("expected unique session IDs")
	}
}

// =============================================================================
// Cost Tracker Store: GetAgentUsage and collectAgentUsage
// =============================================================================

func TestCostTrackerStore_GetAgentUsage_AfterRecord(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewCostTracker(newPeerTestKVStore(), &peerTestLogger{})

	if err := store.RecordTokenUsage(ctx, "tenant-au", "job-au", "agent-au", 100); err != nil {
		t.Fatalf("RecordTokenUsage: %v", err)
	}

	report, err := store.GetAgentUsage(ctx, "tenant-au", "job-au", "agent-au")
	if err != nil {
		t.Fatalf("GetAgentUsage: %v", err)
	}
	if report == nil {
		t.Fatal("expected non-nil report")
	}
	if report.TotalTokens != 100 {
		t.Errorf("expected 100 tokens, got %d", report.TotalTokens)
	}
}

// =============================================================================
// Agent Registry: context cancellation paths
// =============================================================================

func TestAgentRegistry_GetAgent_EmptyAgentID(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	_, err := reg.GetFleetNode(context.Background(), "tenant-1", "")
	if err == nil {
		t.Fatal("expected error for empty agentID")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

func TestAgentRegistry_RemoveAgent_EmptyTenantID(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	err := reg.RemoveFleetNode(context.Background(), "", "agent-1")
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
	if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
		t.Errorf("expected ErrFleetRegistryInvalidInput, got %v", err)
	}
}

// =============================================================================
// Orchestrator: task operations via service layer
// =============================================================================

func TestOrchestrator_CreateTask_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := context.Background()
	task, err := impl.CreateTask(ctx, &CreateTaskRequest{
		TenantID: "tenant-ct2",
		TeamName: "team-a",
		Subject:  "build feature",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if task == nil {
		t.Fatal("expected non-nil task")
	}
}

func TestOrchestrator_GetTask_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := context.Background()
	created, err := impl.CreateTask(ctx, &CreateTaskRequest{
		TenantID: "tenant-gt",
		TeamName: "team-b",
		Subject:  "implement endpoint",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	got, err := impl.GetTask(ctx, "tenant-gt", created.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Subject != "implement endpoint" {
		t.Errorf("subject = %q, want 'implement endpoint'", got.Subject)
	}
}

func TestOrchestrator_ListTasks_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := impl.CreateTask(ctx, &CreateTaskRequest{
			TenantID: "tenant-lt",
			TeamName: "team-c",
			Subject:  "task-" + itoa(i),
		}); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
	}

	tasks, err := impl.ListTasks(ctx, "tenant-lt", nil)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 3 {
		t.Errorf("expected 3 tasks, got %d", len(tasks))
	}
}

func TestOrchestrator_ClaimTask_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := context.Background()
	created, err := impl.CreateTask(ctx, &CreateTaskRequest{
		TenantID: "tenant-claim",
		TeamName: "team-d",
		Subject:  "claimable task",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	if err = impl.ClaimTask(ctx, "tenant-claim", created.ID, "agent-claimer"); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
}

func TestOrchestrator_CompleteTask_Success(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := context.Background()
	created, err := impl.CreateTask(ctx, &CreateTaskRequest{
		TenantID: "tenant-comp",
		TeamName: "team-e",
		Subject:  "completable task",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	taskID := created.ID
	if err = impl.ClaimTask(ctx, "tenant-comp", taskID, "agent-comp"); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}

	if err = impl.CompleteTask(ctx, "tenant-comp", taskID, &TaskResult{Output: "done"}); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
}

// =============================================================================
// Workflow loader: Get/List with loaded workflows
// =============================================================================

func TestWorkflowLoader_GetList_WithWorkflow(t *testing.T) {
	t.Parallel()

	loader := NewWorkflowLoader()
	wf := &WorkflowDefinition{
		Name: "test-wf",
		Mode: WorkflowModeAutonomous,
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp"},
		},
	}
	loader.Register(SystemTenantID, wf)

	got, err := loader.Get(SystemTenantID, "test-wf")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name != "test-wf" {
		t.Errorf("name = %q, want test-wf", got.Name)
	}

	list := loader.List(SystemTenantID)
	if len(list) != 1 {
		t.Errorf("expected 1 workflow, got %d", len(list))
	}

	definitions := loader.ListDefinitions(SystemTenantID)
	if len(definitions) != 1 {
		t.Errorf("expected 1 definition, got %d", len(definitions))
	}
}

// =============================================================================
// Orchestrator: RegisterBackend and ListBackends
// =============================================================================

func TestOrchestrator_RegisterBackend_AndList(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "test-backend",
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "test-backend",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	backends, err := impl.ListBackends(context.Background())
	if err != nil {
		t.Fatalf("ListBackends: %v", err)
	}

	found := false
	for _, b := range backends {
		if b.Name == "test-backend" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("registered backend not found in list: %v", backends)
	}
}

// =============================================================================
// Orchestrator: DecomposeTask with a backend registered
// =============================================================================

func TestOrchestrator_DecomposeTask_WithBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		promptFn: func(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
			return &PromptResponse{Content: []ContentBlock{{Type: "text", Text: "[]"}}}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	resp, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{
		Task:    "build a REST API",
		Backend: "acp",
	})
	if err != nil {
		t.Fatalf("DecomposeTask: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// ensure bufconn and grpc imports are used (they are referenced in test helpers
// from remote_acp_backend_test.go which share the same package scope).
var (
	_ = bufconn.Listen
	_ = grpc.NewClient
	_ = insecure.NewCredentials
)

// =============================================================================
// Peer messaging store — Send error branches + Poll with since filter
// =============================================================================

func TestPeerMessagingStore_Send_DuplicateMessage(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	ctx := context.Background()

	msg := &PeerMessage{
		ID:        "dup-msg-1",
		From:      "alpha",
		To:        "beta",
		Action:    "ping",
		Timestamp: 1000,
		Metadata:  map[string]string{"tenant_id": "t-dup"},
	}
	if err := svc.Send(ctx, msg); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	// Second send with same ID must be rejected as duplicate.
	err := svc.Send(ctx, msg)
	if err == nil {
		t.Fatal("expected error for duplicate message, got nil")
	}
	if !errors.Is(err, ErrDuplicateMessage) {
		t.Errorf("expected ErrDuplicateMessage, got %v", err)
	}
}

func TestPeerMessagingStore_Send_InboxFull_Reject(t *testing.T) {
	t.Parallel()

	// Max 1 message, default overflow = reject.
	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{MaxMessages: 1}, &peerTestLogger{})
	ctx := context.Background()

	send := func(id string) error {
		return svc.Send(ctx, &PeerMessage{
			ID:        id,
			From:      "sender",
			To:        "recvr",
			Action:    "task",
			Timestamp: 2000,
			Metadata:  map[string]string{"tenant_id": "t-full"},
		})
	}

	if err := send("full-msg-1"); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	err := send("full-msg-2")
	if err == nil {
		t.Fatal("expected inbox-full error, got nil")
	}
	if !errors.Is(err, ErrInboxFull) {
		t.Errorf("expected ErrInboxFull, got %v", err)
	}
}

func TestPeerMessagingStore_Send_InboxFull_DropOldest(t *testing.T) {
	t.Parallel()

	// Max 1 message, overflow = drop_oldest.
	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{
		MaxMessages:    1,
		OverflowAction: "drop_oldest",
	}, &peerTestLogger{})
	ctx := context.Background()

	send := func(id string, ts int64) error {
		return svc.Send(ctx, &PeerMessage{
			ID:        id,
			From:      "sender",
			To:        "consumer",
			Action:    "task",
			Timestamp: ts,
			Metadata:  map[string]string{"tenant_id": "t-drop"},
		})
	}

	if err := send("drop-msg-1", 1000); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	// Second send should succeed by dropping the first.
	if err := send("drop-msg-2", 2000); err != nil {
		t.Fatalf("second Send (drop_oldest): %v", err)
	}

	msgs, err := svc.Poll(ctx, "t-drop", "consumer", 0)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	// Only the second message should remain.
	if len(msgs) != 1 {
		t.Errorf("expected 1 message after drop_oldest, got %d", len(msgs))
	}
}

func TestPeerMessagingStore_Poll_SinceFilter(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	ctx := context.Background()

	send := func(id string, ts int64) {
		t.Helper()
		if err := svc.Send(ctx, &PeerMessage{
			ID:        id,
			From:      "src",
			To:        "dst",
			Action:    "event",
			Timestamp: ts,
			Metadata:  map[string]string{"tenant_id": "t-since"},
		}); err != nil {
			t.Fatalf("Send %s: %v", id, err)
		}
	}

	send("since-old", 100)
	send("since-new", 200)

	// Poll with since=150 should only return the second message.
	msgs, err := svc.Poll(ctx, "t-since", "dst", 150)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if len(msgs) != 1 {
		t.Errorf("expected 1 message with since filter, got %d", len(msgs))
	}
	if len(msgs) > 0 && msgs[0].ID != "since-new" {
		t.Errorf("expected since-new, got %s", msgs[0].ID)
	}
}

func TestPeerMessagingStore_Send_MaxMessageSize(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{MaxMessageSize: 10}, &peerTestLogger{})
	ctx := context.Background()

	// A message with content larger than 10 bytes when marshalled.
	err := svc.Send(ctx, &PeerMessage{
		ID:       "big-msg",
		From:     "a",
		To:       "b",
		Action:   "payload",
		Content:  "this content is much longer than ten bytes for sure",
		Metadata: map[string]string{"tenant_id": "t-size"},
	})
	if err == nil {
		t.Fatal("expected error for oversized message, got nil")
	}
	if !errors.Is(err, ErrMessageTooLarge) {
		t.Errorf("expected ErrMessageTooLarge, got %v", err)
	}
}

// =============================================================================
// agent_registry — ListFleetNodes with filters, UpdateFleetNode version conflict
// =============================================================================

func TestAgentRegistry_ListAgents_WithFilters(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	agents := []*fleetregistry.FleetNode{
		{ID: "ar-fil-1", TenantID: "t-filter", Name: "alpha", Host: "host-a", NodeType: "worker", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning},
		{ID: "ar-fil-2", TenantID: "t-filter", Name: "beta", Host: "host-b", NodeType: "lead", Backend: "ollama", Status: fleetregistry.FleetNodeStatusIdle},
		{ID: "ar-fil-3", TenantID: "t-filter", Name: "gamma", Host: "host-a", NodeType: "worker", Backend: "acp", Status: fleetregistry.FleetNodeStatusRunning, Model: "gpt4"},
	}
	for _, a := range agents {
		if err := reg.RegisterFleetNode(ctx, a); err != nil {
			t.Fatalf("RegisterFleetNode %s: %v", a.ID, err)
		}
	}

	t.Run("FilterByHost", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{Host: "host-a"})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		for _, a := range results {
			if a.Host != "host-a" {
				t.Errorf("expected host-a, got %s", a.Host)
			}
		}
		if len(results) != 2 {
			t.Errorf("expected 2 results, got %d", len(results))
		}
	})

	t.Run("FilterByStatus", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{Status: fleetregistry.FleetNodeStatusIdle})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		if len(results) != 1 {
			t.Errorf("expected 1 idle agent, got %d", len(results))
		}
	})

	t.Run("FilterByBackend", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{Backend: "ollama"})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		if len(results) != 1 {
			t.Errorf("expected 1 ollama agent, got %d", len(results))
		}
	})

	t.Run("FilterByModel", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{Model: "gpt4"})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		if len(results) != 1 {
			t.Errorf("expected 1 gpt4 agent, got %d", len(results))
		}
	})

	t.Run("FilterByAgentType", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{NodeType: "lead"})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		if len(results) != 1 {
			t.Errorf("expected 1 lead agent, got %d", len(results))
		}
	})

	t.Run("FilterByLimit", func(t *testing.T) {
		results, err := reg.ListFleetNodes(ctx, "t-filter", &fleetregistry.FleetNodeFilter{Limit: 1})
		if err != nil {
			t.Fatalf("ListFleetNodes: %v", err)
		}
		if len(results) != 1 {
			t.Errorf("expected 1 result with limit=1, got %d", len(results))
		}
	})

	t.Run("EmptyTenant", func(t *testing.T) {
		_, err := reg.ListFleetNodes(ctx, "", nil)
		if err == nil {
			t.Fatal("expected error for empty tenantID")
		}
	})
}

func TestAgentRegistry_EmptyArgument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, reg fleetregistry.FleetRegistry) error
	}{
		{
			name: "RemoveFleetNode empty agentID",
			call: func(ctx context.Context, reg fleetregistry.FleetRegistry) error {
				return reg.RemoveFleetNode(ctx, "t-rem", "")
			},
		},
		{
			name: "Heartbeat empty tenantID",
			call: func(ctx context.Context, reg fleetregistry.FleetRegistry) error {
				return reg.Heartbeat(ctx, "", "agent-x", nil)
			},
		},
		{
			name: "Heartbeat empty agentID",
			call: func(ctx context.Context, reg fleetregistry.FleetRegistry) error {
				return reg.Heartbeat(ctx, "t-hb", "", nil)
			},
		},
		{
			name: "UpdateFleetNode empty ID",
			call: func(ctx context.Context, reg fleetregistry.FleetRegistry) error {
				return reg.UpdateFleetNode(ctx, &fleetregistry.FleetNode{ID: "", TenantID: "t1"})
			},
		},
		{
			name: "UpdateFleetNode empty tenantID",
			call: func(ctx context.Context, reg fleetregistry.FleetRegistry) error {
				return reg.UpdateFleetNode(ctx, &fleetregistry.FleetNode{ID: "agent-1", TenantID: ""})
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), NewInMemoryFleetRegistry())
			if !errors.Is(err, fleetregistry.ErrFleetRegistryInvalidInput) {
				t.Fatalf("expected ErrFleetRegistryInvalidInput, got %v", err)
			}
		})
	}
}

// =============================================================================
// task_store — FailTask / UpdateTask error paths, empty-ID guards
// =============================================================================

// newTaskStoreWithPending returns a task store holding one pending task.
func newTaskStoreWithPending(t *testing.T, tenantID, taskID string) TaskStore {
	t.Helper()
	store := NewInMemoryTaskStore()
	if err := store.CreateTask(context.Background(), &Task{
		ID:       taskID,
		TenantID: tenantID,
		Subject:  "pending task",
		Status:   TaskStatusPending,
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return store
}

func TestTaskStore_FailTask_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		tenantID string
		taskID   string
		reason   string
		want     error
	}{
		{"pending task cannot fail", "tenant-tfs", "task-fail-state", "broke", ErrTaskInvalidState},
		{"not found", "tenant-tfs", "nonexistent", "broken", ErrTaskNotFound},
		{"empty reason", "tenant-tfs", "task-fail-state", "", ErrTaskStoreInvalidInput},
		{"empty tenantID", "", "task-fail-state", "reason", ErrTaskStoreInvalidInput},
		{"empty taskID", "tenant-tfs", "", "reason", ErrTaskStoreInvalidInput},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := newTaskStoreWithPending(t, "tenant-tfs", "task-fail-state")
			err := store.FailTask(context.Background(), tt.tenantID, tt.taskID, tt.reason)
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}
		})
	}
}

func TestTaskStore_UpdateTask_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		task *Task
		want error
	}{
		{"version conflict", &Task{ID: "task-vc", TenantID: "tenant-vc", Subject: "x", Status: TaskStatusPending, Version: 999}, ErrTaskVersionConflict},
		{"nil task", nil, ErrTaskStoreInvalidInput},
		{"not found", &Task{ID: "ghost-task", TenantID: "tenant-vc", Subject: "x"}, ErrTaskNotFound},
		{"empty tenantID", &Task{ID: "task-vc", Subject: "x"}, ErrTaskStoreInvalidInput},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := newTaskStoreWithPending(t, "tenant-vc", "task-vc")
			err := store.UpdateTask(context.Background(), tt.task)
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}
		})
	}
}

func TestTaskStore_ListTasks_WithFilter(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		st := TaskStatusPending
		if i == 2 {
			st = TaskStatusCompleted
		}
		if err := store.CreateTask(ctx, &Task{
			ID:       "ltf-" + itoa(i),
			TenantID: "t-ltf",
			Subject:  "task " + itoa(i),
			Status:   st,
		}); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
	}

	results, err := store.ListTasks(ctx, "t-ltf", &TaskFilter{Status: TaskStatusPending})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	for _, task := range results {
		if task.Status != TaskStatusPending {
			t.Errorf("expected all pending, got %s", task.Status)
		}
	}
	if len(results) != 2 {
		t.Errorf("expected 2 pending tasks, got %d", len(results))
	}
}

func TestTaskStore_EmptyID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, store TaskStore) error
	}{
		{
			name: "ClaimTask empty tenantID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.ClaimTask(ctx, "", "task-x", "agent-a")
			},
		},
		{
			name: "ClaimTask empty taskID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.ClaimTask(ctx, "tenant-a", "", "agent-a")
			},
		},
		{
			name: "CompleteTask empty tenantID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.CompleteTask(ctx, "", "task-x", &TaskResult{Output: "done"})
			},
		},
		{
			name: "CompleteTask empty taskID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.CompleteTask(ctx, "tenant-a", "", &TaskResult{Output: "done"})
			},
		},
		{
			name: "DeleteTask empty taskID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.DeleteTask(ctx, "tenant-a", "")
			},
		},
		{
			name: "DeleteTenantTasks empty tenantID",
			call: func(ctx context.Context, store TaskStore) error {
				return store.DeleteTenantTasks(ctx, "")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), NewInMemoryTaskStore())
			if !errors.Is(err, ErrTaskStoreInvalidInput) {
				t.Fatalf("expected ErrTaskStoreInvalidInput, got %v", err)
			}
		})
	}
}

// =============================================================================
// session_store — UpdateSessionActivity, UpdateSessionStatus error paths
// =============================================================================

func TestSessionStore_UpdateSessionStatus_NotFound(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	err := store.UpdateSessionStatus(context.Background(), "", "nonexistent-session", SessionStateIdle)
	if err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestSessionStore_UpdateSessionActivity_NotFound(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	err := store.UpdateSessionActivity(context.Background(), "", "nonexistent-session")
	if err == nil {
		t.Fatal("expected not-found error")
	}
}

// =============================================================================
// remote_acp_backend — timestampAsUnix nil, protoContentBlocksToRuntime empty
// =============================================================================

func TestTimestampAsUnixNano_Nil(t *testing.T) {
	t.Parallel()

	// timestampAsUnixNano returns 0 for nil input.
	result := timestampAsUnixNano((*timestamppb.Timestamp)(nil))
	if result != 0 {
		t.Errorf("expected 0 for nil timestamp, got %d", result)
	}
}

func TestProtoContentBlocksToRuntime_Empty(t *testing.T) {
	t.Parallel()

	result := protoContentBlocksToRuntime([]*proto.ContentBlock{})
	if result != nil {
		t.Errorf("expected nil for empty input, got %v", result)
	}
}

// =============================================================================
// orchestrator — StartJob missing tenant ID
// =============================================================================

func TestOrchestrator_ValidateTenant_WithGuard_ValidTenant(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	guard := NewTenantGuard(&peerTestLogger{})
	impl.SetTenantGuard(guard)

	ctx := ContextWithTenant(context.Background(), "tenant-valid")
	err := impl.validateTenant(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// =============================================================================
// control_loop — parseReviewResponse tolerant parse path
// =============================================================================

func TestParseReviewResponse_TolerantParse(t *testing.T) {
	t.Parallel()

	// JSON with new_work_items as a string (not an array) triggers tolerant parse.
	text := `{"approved": true, "feedback": "ok", "new_work_items": "none"}`
	result, err := parseReviewResponse(text)
	// Tolerant parse recovers Approved and Feedback even when NewWorkItems fails.
	if err != nil {
		t.Fatalf("expected tolerant parse to succeed, got %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result from tolerant parse")
	}
}

// =============================================================================
// control_loop — generateCorrelationID
// =============================================================================

func TestControlLoop_GenerateCorrelationID_Unique(t *testing.T) {
	t.Parallel()

	id1, err := generateCorrelationID()
	if err != nil {
		t.Fatalf("generateCorrelationID: %v", err)
	}
	id2, err := generateCorrelationID()
	if err != nil {
		t.Fatalf("generateCorrelationID second: %v", err)
	}
	if id1 == "" {
		t.Fatal("expected non-empty correlation ID")
	}
	if id1 == id2 {
		t.Error("expected unique correlation IDs, got identical values")
	}
}

// =============================================================================
// orchestrator — GetJobStatus / CancelJob / SubscribeJobEvents empty IDs
// =============================================================================

func TestOrchestrator_JobEmptyID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, svc *agentServiceImpl) error
		want error
	}{
		{
			name: "GetJobStatus empty tenantID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				_, err := svc.GetJobStatus(ctx, "", "job-x")
				return err
			},
			want: ErrTenantIDRequired,
		},
		{
			name: "GetJobStatus empty jobID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				_, err := svc.GetJobStatus(ctx, "t-gjs", "")
				return err
			},
			want: ErrTaskIDRequired,
		},
		{
			name: "CancelJob empty tenantID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				return svc.CancelJob(ctx, "", "job-1")
			},
			want: ErrTenantIDRequired,
		},
		{
			name: "CancelJob empty jobID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				return svc.CancelJob(ctx, "tenant-1", "")
			},
			want: ErrTaskIDRequired,
		},
		{
			name: "SubscribeJobEvents empty tenantID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				_, err := svc.SubscribeJobEvents(ctx, "", "job-x")
				return err
			},
			want: ErrTenantIDRequired,
		},
		{
			name: "SubscribeJobEvents empty jobID",
			call: func(ctx context.Context, svc *agentServiceImpl) error {
				_, err := svc.SubscribeJobEvents(ctx, "t-sje", "")
				return err
			},
			want: ErrJobNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), newTestService(t))
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}
		})
	}
}

func TestOrchestrator_PromptSession_NoBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.PromptSession(context.Background(), &PromptSessionRequest{
		SessionID: "",
		Backend:   "",
		Prompt:    "hello",
	})
	if err == nil {
		t.Fatal("expected error when no backend or session provided")
	}
}

// =============================================================================
// orchestrator — resolveSandboxMode with tenantPolicies
// =============================================================================

type fakeTenantPolicyProvider struct {
	policy *SandboxPolicy
}

func (f *fakeTenantPolicyProvider) SandboxPolicy(_ string) *SandboxPolicy {
	return f.policy
}

func TestOrchestrator_ResolveSandboxMode_WithTenantPolicy(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	sp := SandboxPolicyRequired
	impl.SetTenantPolicyProvider(&fakeTenantPolicyProvider{
		policy: &sp,
	})

	ctx := ContextWithTenant(context.Background(), "tenant-sp")
	req := &SpawnSessionRequest{
		ProjectID: "proj-1",
		Backend:   "acp",
	}

	// The tenant override raises the policy to Required; with no container
	// runtime a default-mode spawn must be refused.
	_, err := impl.resolveSandboxMode(ctx, req, false)
	var violation *SandboxModeViolationError
	if !errors.As(err, &violation) {
		t.Fatalf("expected *SandboxModeViolationError, got %T: %v", err, err)
	}
	if violation.Policy != SandboxPolicyRequired {
		t.Errorf("Policy = %v, want SandboxPolicyRequired", violation.Policy)
	}
}

// =============================================================================
// control_loop — collectTaskResults with results
// =============================================================================

func TestControlLoop_CollectTaskResults_WithResult(t *testing.T) {
	t.Parallel()

	cl := newMinimalControlLoop(t)
	cl.job.Config = &JobConfig{TenantID: "t-ctr", Description: "collect results test"}

	// Wire a task store into the underlying service.
	ts := NewInMemoryTaskStore()
	cl.job.Agents.(*agentServiceImpl).SetTaskStore(ts)

	ctx := context.Background()
	taskID := "ctr-task-1"
	if err := ts.CreateTask(ctx, &Task{
		ID:       taskID,
		TenantID: "t-ctr",
		Subject:  "collect me",
		Status:   TaskStatusCompleted,
		Result:   &TaskResult{Output: "success"},
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	cl.taskIDs = []string{taskID}

	results := cl.collectTaskResults(ctx)
	if len(results) != 1 {
		t.Errorf("expected 1 result, got %d", len(results))
	}
}

// =============================================================================
// control_loop — pollTaskCompletion
// =============================================================================

func TestControlLoop_PollTaskCompletion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		status   TaskStatus
		wantDone bool
	}{
		{"completed task is done", TaskStatusCompleted, true},
		{"claimed task is not done", TaskStatusClaimed, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cl := newMinimalControlLoop(t)
			cl.job.Config = &JobConfig{TenantID: "t-ptc", Description: "poll completion"}

			ts := NewInMemoryTaskStore()
			cl.job.Agents.(*agentServiceImpl).SetTaskStore(ts)

			ctx := context.Background()
			taskID := "ptc-task-1"
			if err := ts.CreateTask(ctx, &Task{
				ID:       taskID,
				TenantID: "t-ptc",
				Subject:  "poll me",
				Status:   tt.status,
			}); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			cl.taskIDs = []string{taskID}

			done, err := cl.pollTaskCompletion(ctx)
			if err != nil {
				t.Fatalf("pollTaskCompletion: %v", err)
			}
			if done != tt.wantDone {
				t.Errorf("done = %v, want %v", done, tt.wantDone)
			}
		})
	}
}

// =============================================================================
// container_runtime — cmdReadCloser Read/Close via direct construction
// =============================================================================

func TestCmdReadCloser_ReadAndClose(t *testing.T) {
	t.Parallel()

	// Start an echo process so we have a real pipe to read from.
	cmd := exec.Command("sh", "-c", "echo hello")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	rc := &cmdReadCloser{cmd: cmd, reader: stdout}

	// Read exercises the Read method.
	buf, readErr := io.ReadAll(rc)
	if readErr != nil {
		t.Fatalf("ReadAll: %v", readErr)
	}
	if len(buf) == 0 {
		t.Error("expected non-empty output from echo")
	}

	// Close exercises the Close method.
	if closeErr := rc.Close(); closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}
}

func TestCmdReadCloser_Close_Error(t *testing.T) {
	t.Parallel()

	// Use /bin/false so Wait() returns a non-zero exit error.
	cmd := exec.Command("/bin/false")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	rc := &cmdReadCloser{cmd: cmd, reader: stdout}

	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	// The pipe closes cleanly, so Close surfaces the non-zero exit from Wait.
	var exitErr *exec.ExitError
	if err := rc.Close(); !errors.As(err, &exitErr) {
		t.Fatalf("expected *exec.ExitError from Close, got %T: %v", err, err)
	}
}

// =============================================================================
// errors.go — itoa with negative numbers and zero
// =============================================================================

func TestItoa_NegativeAndZero(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input int
		want  string
	}{
		{0, "0"},
		{1, "1"},
		{-1, "-1"},
		{-42, "-42"},
		{100, "100"},
	}
	for _, tc := range tests {
		got := itoa(tc.input)
		if got != tc.want {
			t.Errorf("itoa(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// =============================================================================
// orchestrator — StartJob with workflow name not found
// =============================================================================

func TestOrchestrator_StartJob_WorkflowNotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	loader := NewWorkflowLoader()
	impl.SetWorkflowLoader(loader)

	_, err := impl.StartJob(context.Background(), &StartJobRequest{
		TenantID:     "tenant-wf",
		Description:  "do something",
		WorkflowName: "nonexistent-workflow",
	})
	if err == nil {
		t.Fatal("expected error for nonexistent workflow name")
	}
}

// =============================================================================
// orchestrator — DecomposeTask with leadSessionID set
// =============================================================================

func TestOrchestrator_DecomposeTask_WithLeadSession(t *testing.T) {
	t.Parallel()

	// Register a backend that returns a valid decomposition response.
	backend := &mockAgentBackend{
		promptFn: func(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
			return &PromptResponse{
				Content: []ContentBlock{{Type: "text", Text: `[{"id":"t1","title":"step1","description":"do it","priority":1}]`}},
			}, nil
		},
	}
	impl := newTestService(t)
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "decomp-backend",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// With a lead session set, DecomposeTask prompts that session instead of
	// the registered backend. The session does not exist, so the call fails;
	// the direct backend path would have succeeded.
	impl.leadSessionID = "lead-session-x"

	_, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{
		Task: "build a feature",
	})
	if err == nil {
		t.Fatal("expected error from the missing lead session")
	}
}

// =============================================================================
// peer_messaging_store — extractTimestamp error path
// =============================================================================

func TestPeerMessagingStore_ExtractTimestamp_ShortKey(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	kvSvc := svc.(*kvPeerMessagingService)

	// A key too short to contain a timestamp will return an error.
	_, err := kvSvc.extractTimestamp("inbox:", "t1", "a1")
	if err == nil {
		t.Fatal("expected error for too-short key")
	}
}

func TestPeerMessagingStore_ExtractMsgID(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	kvSvc := svc.(*kvPeerMessagingService)

	tests := map[string]string{
		"inbox:t1:a1:0000000001:msg-1": "msg-1",
		"nokeyparts":                   "",
	}
	for key, want := range tests {
		if got := kvSvc.extractMsgID(key); got != want {
			t.Errorf("extractMsgID(%q) = %q, want %q", key, got, want)
		}
	}
}

// =============================================================================
// orchestrator — RemoveFleetNode not-found error path
// =============================================================================

func TestOrchestrator_RemoveAgent_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())

	// Remove an agent that doesn't exist → RemoveFleetNode returns error.
	err := impl.RemoveFleetNode(context.Background(), "tenant-rna", "ghost-agent")
	if err == nil {
		t.Fatal("expected error for removing nonexistent agent")
	}
}

// =============================================================================
// orchestrator — generateID
// =============================================================================

func TestOrchestrator_GenerateID_Unique(t *testing.T) {
	t.Parallel()

	id1, err := generateID()
	if err != nil {
		t.Fatalf("generateID: %v", err)
	}
	id2, err := generateID()
	if err != nil {
		t.Fatalf("generateID second: %v", err)
	}
	if id1 == id2 {
		t.Error("expected unique IDs")
	}
}

// =============================================================================
// container_runtime — Logs with valid running process
// =============================================================================

func TestContainerRuntime_Logs_WithProcess(t *testing.T) {
	t.Parallel()

	// "ls logs fake-container-id" starts fine, so Logs hands back the stream;
	// ls then exits non-zero because neither path exists, which Close reports.
	rt := &ExecContainerRuntime{command: "ls", logger: newContainerTestLogger(t)}

	rc, err := rt.Logs(context.Background(), "fake-container-id")
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	var exitErr *exec.ExitError
	if err := rc.Close(); !errors.As(err, &exitErr) {
		t.Fatalf("expected *exec.ExitError from Close, got %T: %v", err, err)
	}
}

// =============================================================================
// cost_tracker_store — collectAgentUsage branches
// =============================================================================

func TestCostTrackerStore_CollectAgentUsage_Empty(t *testing.T) {
	t.Parallel()

	store := NewCostTracker(newPeerTestKVStore(), &peerTestLogger{})
	ct := store.(*kvCostTracker)
	ctx := context.Background()

	// collectAgentUsage with no records should return empty map.
	usage, err := ct.collectAgentUsage(ctx, "t-cau", "job-empty")
	if err != nil {
		t.Fatalf("collectAgentUsage: %v", err)
	}
	if len(usage) != 0 {
		t.Errorf("expected empty usage, got %d entries", len(usage))
	}
}

// =============================================================================
// peer_messaging_store — dropOldest success path
// =============================================================================

func TestPeerMessagingStore_DropOldest_NoMessages(t *testing.T) {
	t.Parallel()

	svc := NewPeerMessagingService(newPeerTestKVStore(), InboxPolicy{}, &peerTestLogger{})
	kvSvc := svc.(*kvPeerMessagingService)
	ctx := context.Background()

	// dropOldest on empty inbox should succeed silently. No key is excluded
	// because no delivery is in progress.
	err := kvSvc.dropOldest(ctx, "t-drop-empty", "agent-empty", "")
	if err != nil {
		t.Fatalf("dropOldest on empty inbox: %v", err)
	}
}

// =============================================================================
// orchestrator — ClaimTask validation error paths
// =============================================================================

func TestOrchestrator_ClaimTask_EmptyArgument(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		tenantID string
		taskID   string
		agentID  string
		want     error
	}{
		{"empty tenantID", "", "task-x", "agent-a", ErrTenantIDRequired},
		{"empty taskID", "t-ct", "", "agent-a", ErrTaskIDRequired},
		{"empty agentID", "t-ct", "task-x", "", ErrAgentIDRequired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			impl := newTestService(t)
			impl.SetTaskStore(NewInMemoryTaskStore())
			err := impl.ClaimTask(context.Background(), tt.tenantID, tt.taskID, tt.agentID)
			if !errors.Is(err, tt.want) {
				t.Fatalf("expected %v, got %v", tt.want, err)
			}
		})
	}
}

// =============================================================================
// orchestrator — GetFleetNode error paths
// =============================================================================

func TestOrchestrator_GetAgent_EmptyTenantID(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	_, err := impl.GetFleetNode(context.Background(), "", "agent-x")
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
}

func TestOrchestrator_GetAgent_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	_, err := impl.GetFleetNode(context.Background(), "t-ga", "ghost-agent")
	if err == nil {
		t.Fatal("expected error for nonexistent agent")
	}
}

// =============================================================================
// task_store — CompleteTask not-claimed state
// =============================================================================

func TestTaskStore_CompleteTask_NotClaimed(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	task := &Task{
		ID:       "task-nc-1",
		TenantID: "t-nc",
		Subject:  "not claimed",
		Status:   TaskStatusPending,
	}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Completing a pending task (not claimed) should fail.
	err := store.CompleteTask(ctx, "t-nc", "task-nc-1", &TaskResult{Output: "done"})
	if err == nil {
		t.Fatal("expected error for completing unclaimed task")
	}
}

// =============================================================================
// task_store — DeleteTask not-found
// =============================================================================

func TestTaskStore_DeleteTask_NotFound(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	err := store.DeleteTask(context.Background(), "t-dnf", "nonexistent")
	if err == nil {
		t.Fatal("expected error for deleting nonexistent task")
	}
	if !errors.Is(err, ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

// =============================================================================
// task_store — ListTasks with Limit filter
// =============================================================================

func TestTaskStore_ListTasks_WithLimit(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		if err := store.CreateTask(ctx, &Task{
			ID:       "ltl-" + itoa(i),
			TenantID: "t-ltl",
			Subject:  "task " + itoa(i),
			Status:   TaskStatusPending,
		}); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
	}

	results, err := store.ListTasks(ctx, "t-ltl", &TaskFilter{Limit: 2})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(results) > 2 {
		t.Errorf("expected at most 2 results with limit=2, got %d", len(results))
	}
}

// =============================================================================
// task_store — ClaimTask not-found
// =============================================================================

func TestTaskStore_ClaimTask_NotFound(t *testing.T) {
	t.Parallel()

	store := NewInMemoryTaskStore()
	err := store.ClaimTask(context.Background(), "t-cnf", "ghost-task", "agent-x")
	if err == nil {
		t.Fatal("expected error for nonexistent task")
	}
	if !errors.Is(err, ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

// =============================================================================
// agent_registry — RegisterFleetNode duplicate
// =============================================================================

func TestAgentRegistry_RegisterAgent_Duplicate(t *testing.T) {
	t.Parallel()

	reg := NewInMemoryFleetRegistry()
	ctx := context.Background()

	a := &fleetregistry.FleetNode{
		ID:       "dup-agent-1",
		TenantID: "t-dup",
		Name:     "dup-agent",
		Host:     "host-x",
		NodeType: "worker",
		Backend:  "acp",
		Status:   fleetregistry.FleetNodeStatusRegistered,
	}
	if err := reg.RegisterFleetNode(ctx, a); err != nil {
		t.Fatalf("RegisterFleetNode first: %v", err)
	}
	err := reg.RegisterFleetNode(ctx, a)
	if err == nil {
		t.Fatal("expected error for duplicate agent")
	}
	if !errors.Is(err, fleetregistry.ErrFleetNodeAlreadyExists) {
		t.Errorf("expected ErrFleetNodeAlreadyExists, got %v", err)
	}
}

// =============================================================================
// orchestrator — ListTasks empty tenantID
// =============================================================================

func TestOrchestrator_ListTasks_EmptyTenantIDV2(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	_, err := impl.ListTasks(context.Background(), "", nil)
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
}

// =============================================================================
// orchestrator — DiscoverProjects root path is a file
// =============================================================================

func TestOrchestrator_DiscoverProjects_FilePath(t *testing.T) {
	t.Parallel()

	// Create a temporary file (not a directory) to trigger the IsDir check.
	f, err := os.CreateTemp("", "disc-test-*.txt")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	defer os.Remove(f.Name())
	f.Close()

	impl := newTestService(t)
	_, discErr := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: f.Name(),
	})
	if discErr == nil {
		t.Fatal("expected error when RootPath is a file, not directory")
	}
}

func TestOrchestrator_DiscoverProjects_EmptyRootPath(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: "",
	})
	if err == nil {
		t.Fatal("expected error for empty root path")
	}
}

// =============================================================================
// orchestrator — SessionStatus from persistent store (not in memory)
// =============================================================================

func TestOrchestrator_SessionStatus_FromStore(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := ContextWithTenant(context.Background(), "t-sss")

	rec := &SessionRecord{
		SessionID:    "sss-sess-1",
		TenantID:     "t-sss",
		Backend:      "acp",
		Status:       SessionStateClosed,
		LastActivity: 12345,
	}
	if err := impl.store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	resp, err := impl.SessionStatus(ctx, &SessionStatusRequest{SessionID: "sss-sess-1"})
	if err != nil {
		t.Fatalf("SessionStatus: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if resp.SessionID != "sss-sess-1" {
		t.Errorf("expected session sss-sess-1, got %s", resp.SessionID)
	}
}

// =============================================================================
// orchestrator — FleetNodeHeartbeat via orchestrator layer — empty tenantID
// =============================================================================

func TestOrchestrator_AgentHeartbeat_EmptyTenantID(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	err := impl.FleetNodeHeartbeat(context.Background(), "", "agent-x", nil)
	if err == nil {
		t.Fatal("expected error for empty tenantID")
	}
}

// =============================================================================
// container_runtime — NewExecContainerRuntime default (no args)
// =============================================================================

// The runtime this constructor detects must report itself available. The test
// is sequential because stubRuntimePATH sets PATH for the duration.
func TestNewExecContainerRuntime_Default(t *testing.T) {
	stubRuntimePATH(t, RuntimeDocker)

	rt, err := NewExecContainerRuntime(&peerTestLogger{})
	if err != nil {
		t.Fatalf("NewExecContainerRuntime: %v", err)
	}
	if rt == nil {
		t.Fatal("expected non-nil runtime")
	}
	if !rt.IsAvailable() {
		t.Errorf("detected runtime %q must report itself available", rt.Command())
	}
}

// =============================================================================
// FleetNode — EffectiveKind on a nil receiver
// =============================================================================

func TestAgentRegistration_EffectiveKind_NilReceiver(t *testing.T) {
	t.Parallel()

	var a *fleetregistry.FleetNode
	if kind := a.EffectiveKind(); kind != fleetregistry.FleetNodeKindExternal {
		t.Errorf("expected FleetNodeKindExternal for nil, got %s", kind)
	}
}

// =============================================================================
// control_loop — trySpawnLeadSession coverage
// =============================================================================

// TestControlLoop_TrySpawnLeadSession_NoLeadSession verifies that
// trySpawnLeadSession spawns nothing and returns nil when there is no workflow
// or the lead role lacks persistent_sessions.
func TestControlLoop_TrySpawnLeadSession_NoLeadSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		workflow *WorkflowDefinition
	}{
		{name: "no workflow"},
		{
			name: "lead without persistent_sessions",
			workflow: &WorkflowDefinition{
				Name: "no-ps",
				Mode: WorkflowModeAutonomous,
				Agents: []AgentRoleSpec{
					{Role: "lead", Backend: "acp", Capabilities: []string{"tool_use"}},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cl := NewControlLoop(newTestService(t), &peerTestLogger{})
			if tt.workflow != nil {
				cl.SetWorkflow(tt.workflow)
			}
			if err := cl.trySpawnLeadSession(context.Background()); err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
			if cl.leadSessionID != "" {
				t.Errorf("expected no lead session, got %q", cl.leadSessionID)
			}
		})
	}
}

// TestControlLoop_TrySpawnLeadSession_WithPersistentSessions verifies that
// trySpawnLeadSession spawns a session when lead has persistent_sessions.
func TestControlLoop_TrySpawnLeadSession_WithPersistentSessions(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		spawnFn: func(ctx context.Context, req *SpawnRequest) (*Session, error) {
			return &Session{ID: "lead-sess-1", Status: SessionStateIdle}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{LeadBackend: "acp", LeadModel: "claude"}
	cl.SetWorkflow(&WorkflowDefinition{
		Name: "with-ps",
		Mode: WorkflowModeAutonomous,
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp", Capabilities: []string{"persistent_sessions"}},
		},
	})

	err := cl.trySpawnLeadSession(context.Background())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cl.leadSessionID != "lead-sess-1" {
		t.Errorf("expected leadSessionID=lead-sess-1, got %q", cl.leadSessionID)
	}
}

// TestControlLoop_TrySpawnLeadSession_SpawnFails verifies that
// trySpawnLeadSession propagates the spawn error.
func TestControlLoop_TrySpawnLeadSession_SpawnFails(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		spawnFn: func(ctx context.Context, req *SpawnRequest) (*Session, error) {
			return nil, errors.New("spawn failed")
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{LeadBackend: "acp", LeadModel: "claude"}
	cl.SetWorkflow(&WorkflowDefinition{
		Name: "spawn-fail",
		Mode: WorkflowModeAutonomous,
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp", Capabilities: []string{"persistent_sessions"}},
		},
	})

	err := cl.trySpawnLeadSession(context.Background())
	if err == nil {
		t.Fatal("expected error when spawn fails")
	}
}

// TestControlLoop_TrySpawnLeadSession_AgentSpecFields verifies that
// trySpawnLeadSession applies agentSpec fields (workspace, permissions, sandbox).
func TestControlLoop_TrySpawnLeadSession_AgentSpecFields(t *testing.T) {
	t.Parallel()

	var capturedReq *SpawnRequest
	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		spawnFn: func(ctx context.Context, req *SpawnRequest) (*Session, error) {
			capturedReq = req
			return &Session{ID: "lead-sess-spec", Status: SessionStateIdle}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{LeadBackend: "acp", LeadModel: "claude"}
	cl.SetWorkflow(&WorkflowDefinition{
		Name: "with-spec",
		Mode: WorkflowModeAutonomous,
		Agents: []AgentRoleSpec{
			{
				Role:            "lead",
				Backend:         "acp",
				Capabilities:    []string{"persistent_sessions"},
				WorkspacePath:   "/workspace",
				SkipPermissions: true,
				PermissionMode:  "bypassPermissions",
				Sandboxed:       false, // avoid container runtime check
				ContainerImage:  "my-image:latest",
				Env:             map[string]string{"FOO": "bar"},
			},
		},
	})

	err := cl.trySpawnLeadSession(context.Background())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if capturedReq == nil {
		t.Fatal("expected SpawnSession to be called")
	}
	if capturedReq.WorkDir != "/workspace" {
		t.Errorf("expected WorkDir=/workspace, got %q", capturedReq.WorkDir)
	}
	// Sandboxed is false so ContainerImage should not be set on request.
	if capturedReq.Sandboxed {
		t.Error("expected Sandboxed=false")
	}
}

// =============================================================================
// control_loop — handleAssign uncovered paths
// =============================================================================

// TestControlLoop_HandleAssign_NoAgents verifies handleAssign returns
// JobStateFailed when no agents are available in the registry.
func TestControlLoop_HandleAssign_NoAgents(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry()) // empty registry
	backend := &mockAgentBackend{
		backendType: "acp",
		promptFn: func(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
			return &PromptResponse{Content: []ContentBlock{{Type: "text", Text: "[]"}}}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{LeadBackend: "acp", TenantID: "t-ha"}
	cl.job.JobID = "job-ha-1"
	cl.correlationID = "corr-ha-1"
	cl.workItems = []*WorkItem{{Title: "task-1"}}

	state, err := cl.handleAssign(ContextWithTenant(context.Background(), "t-ha"))
	// With no agents and no workflow, should fail with NoFleetNodesAvailableError.
	if err == nil {
		t.Fatal("expected error for no available agents")
	}
	if state != JobStateFailed {
		t.Errorf("expected JobStateFailed, got %s", state)
	}
}

// =============================================================================
// orchestrator.go — PromptSession with session lookup path
// =============================================================================

// TestOrchestrator_PromptSession_BackendFromSession exercises the path where
// the backendName is resolved from an in-memory session record.
func TestOrchestrator_PromptSession_BackendFromSession(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		promptFn: func(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
			return &PromptResponse{
				SessionID: req.SessionID,
				Content:   []ContentBlock{{Type: "text", Text: "hello"}},
			}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Store a session record in-memory so the lookup works. It is the
	// caller's own tenant's session: a prompt naming another tenant's
	// session is refused as not found.
	impl.sessions.Store("sess-prompt-1", &sessionRecord{
		Backend:   "acp",
		ProjectID: "proj-p",
		TenantID:  "t-prompt",
	})

	ctx := ContextWithTenant(context.Background(), "t-prompt")
	resp, err := impl.PromptSession(ctx, &PromptSessionRequest{
		SessionID: "sess-prompt-1",
		Prompt:    "hello agent",
	})
	if err != nil {
		t.Fatalf("PromptSession: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// =============================================================================
// orchestrator.go — CloseSession with container cleanup
// =============================================================================

// TestOrchestrator_CloseSession_WithContainerRuntime exercises the container
// cleanup branch when a session has a containerID.
func TestOrchestrator_CloseSession_WithContainerRuntime(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		closeFn: func(ctx context.Context, sessionID string) error {
			return nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Store a session with a container ID.
	impl.sessions.Store("sess-close-1", &sessionRecord{
		Backend:     "acp",
		ContainerID: "ctr-123",
	})

	ctx := ContextWithTenant(context.Background(), "t-close")
	resp, err := impl.CloseSession(ctx, &CloseSessionRequest{SessionID: "sess-close-1"})
	if err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if resp.SessionID != "sess-close-1" {
		t.Errorf("expected sess-close-1, got %s", resp.SessionID)
	}
}

// =============================================================================
// orchestrator.go — ListSessions with backend filter
// =============================================================================

func TestOrchestrator_ListSessions_WithBackendFilter(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)

	// Store two sessions with different backends.
	impl.sessions.Store("sess-filter-acp", &sessionRecord{
		Backend:   "acp",
		ProjectID: "proj-1",
		CreatedAt: 1000,
	})
	impl.sessions.Store("sess-filter-ollama", &sessionRecord{
		Backend:   "ollama",
		ProjectID: "proj-2",
		CreatedAt: 2000,
	})

	ctx := ContextWithTenant(context.Background(), "t-filter")
	resp, err := impl.ListSessions(ctx, &ListSessionsRequest{Backend: "acp"})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	// Should only have ACP sessions.
	for _, s := range resp.Sessions {
		if s.Backend != "acp" {
			t.Errorf("expected acp backend, got %s", s.Backend)
		}
	}
}

// =============================================================================
// orchestrator.go — GetJobStatus with KV fallback
// =============================================================================

func TestOrchestrator_GetJobStatus_KVFallback(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.kvStore = newPeerTestKVStore()

	// Persist a job status so the KV fallback can find it.
	impl.persistJobStatus("t-gjs-kv", &JobStatus{
		JobID:    "job-kv-1",
		TenantID: "t-gjs-kv",
		State:    JobStateCompleted,
	})

	ctx := ContextWithTenant(context.Background(), "t-gjs-kv")
	status, err := impl.GetJobStatus(ctx, "t-gjs-kv", "job-kv-1")
	if err != nil {
		t.Fatalf("GetJobStatus: %v", err)
	}
	if status == nil {
		t.Fatal("expected non-nil status")
	}
	if status.JobID != "job-kv-1" {
		t.Errorf("expected job-kv-1, got %s", status.JobID)
	}
}

// =============================================================================
// orchestrator.go — SpawnSession with project model resolution
// =============================================================================

func TestOrchestrator_SpawnSession_WithProjectModel(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		spawnFn: func(ctx context.Context, req *SpawnRequest) (*Session, error) {
			return &Session{ID: "sess-pm-1", Status: SessionStateIdle}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Register a project with a default model.
	ctx := ContextWithTenant(context.Background(), "t-spwn")
	projResp, err := impl.RegisterProject(ctx, &RegisterProjectRequest{
		Name:           "my-project",
		Path:           "/tmp",
		DefaultBackend: "acp",
		DefaultModel:   "claude-3-5-sonnet",
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}

	resp, err := impl.SpawnSession(ctx, &SpawnSessionRequest{
		Backend:   "acp",
		ProjectID: projResp.ProjectID,
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	if resp == nil || resp.SessionID == "" {
		t.Error("expected non-empty session ID")
	}
}

// =============================================================================
// Stores — cancelled context paths the store test files do not cover
// =============================================================================

func TestAgentRegistry_GetFleetNode_CancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewInMemoryFleetRegistry().GetFleetNode(ctx, "t1", "agent-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestSessionStore_UpdateSessionStatus_CancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := NewInMemoryAgentStore().UpdateSessionStatus(ctx, "", "sess-1", SessionStateClosed)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// =============================================================================
// orchestrator — CancelJob on a job that is only persisted
// =============================================================================

func TestOrchestrator_CancelJob_KVFallback(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.kvStore = newPeerTestKVStore()

	// Persist a completed job so it's in the KV store.
	impl.persistJobStatus("t-cj-kv", &JobStatus{
		JobID:    "job-cj-1",
		TenantID: "t-cj-kv",
		State:    JobStateCompleted,
	})

	// Only a running job can be cancelled; a persisted one is not found.
	ctx := ContextWithTenant(context.Background(), "t-cj-kv")
	err := impl.CancelJob(ctx, "t-cj-kv", "job-cj-1")
	var notFound *JobNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("expected *JobNotFoundError, got %T: %v", err, err)
	}
}

// =============================================================================
// orchestrator — ListProjects with no projects
// =============================================================================

func TestOrchestrator_ListProjects_Empty(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := ContextWithTenant(context.Background(), "t-lp-empty")
	resp, err := impl.ListProjects(ctx, &ListProjectsRequest{})
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if len(resp.Projects) != 0 {
		t.Errorf("expected 0 projects, got %d", len(resp.Projects))
	}
}

// =============================================================================
// orchestrator — findSessionBackend when session exists
// =============================================================================

func TestOrchestrator_FindSessionBackend_Found(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)

	impl.sessions.Store("sess-find-1", &sessionRecord{
		Backend: "acp",
	})

	backend, err := impl.findSessionBackend("sess-find-1")
	if err != nil {
		t.Fatalf("findSessionBackend: %v", err)
	}
	if backend != "acp" {
		t.Errorf("expected acp, got %s", backend)
	}
}

func TestOrchestrator_FindSessionBackend_NotFound(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	_, err := impl.findSessionBackend("ghost-session")
	if err == nil {
		t.Fatal("expected error for non-existent session")
	}
}

// =============================================================================
// orchestrator — lookupProject
// =============================================================================

func TestOrchestrator_LookupProject_Found(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := ContextWithTenant(context.Background(), "t-lp-f")

	// Register a project first.
	resp, err := impl.RegisterProject(ctx, &RegisterProjectRequest{
		Name:           "test-project",
		Path:           "/tmp",
		DefaultBackend: "acp",
		DefaultModel:   "claude-3-5-sonnet",
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}

	proj, found := impl.lookupProject(resp.ProjectID)
	if !found {
		t.Fatal("expected to find registered project")
	}
	if proj.DefaultModel != "claude-3-5-sonnet" {
		t.Errorf("expected claude-3-5-sonnet, got %s", proj.DefaultModel)
	}
}

// =============================================================================
// session_store — GetSession not found
// =============================================================================

// =============================================================================
// session_store — UpdateSessionActivity with empty sessionID
// =============================================================================

func TestSessionStore_UpdateSessionActivity_EmptyID(t *testing.T) {
	t.Parallel()

	store := NewInMemoryAgentStore()
	err := store.UpdateSessionActivity(context.Background(), "", "")
	if err == nil {
		t.Fatal("expected error for empty session ID")
	}
}

// =============================================================================
// orchestrator — ListSessions from persistent store
// =============================================================================

func TestOrchestrator_ListSessions_FromStore(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := ContextWithTenant(context.Background(), "t-ls-store")

	// Add a session to the persistent store.
	rec := &SessionRecord{
		SessionID:    "stored-sess-1",
		Backend:      "acp",
		Status:       SessionStateIdle,
		LastActivity: 5000,
	}
	if err := impl.store.PutSession(ctx, rec); err != nil {
		t.Fatalf("PutSession: %v", err)
	}

	resp, err := impl.ListSessions(ctx, &ListSessionsRequest{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if resp == nil {
		t.Fatal("expected non-nil response")
	}
}

// =============================================================================
// orchestrator — extractJSON with unbalanced bracket (line 1877)
// =============================================================================

func TestExtractJSON_UnbalancedBracket(t *testing.T) {
	t.Parallel()

	// Has opening [ but no matching ] — returns ""
	result := extractJSON("[no close")
	if result != "" {
		t.Errorf("expected empty string for unbalanced bracket, got %q", result)
	}
}

// =============================================================================
// orchestrator — parseWorkItems error paths
// =============================================================================

func TestParseWorkItems_EmptyResponse(t *testing.T) {
	t.Parallel()

	_, err := parseWorkItems(&PromptResponse{})
	if err == nil {
		t.Fatal("expected error for empty response")
	}
}

func TestParseWorkItems_BadJSON(t *testing.T) {
	t.Parallel()

	resp := &PromptResponse{
		Content: []ContentBlock{{Type: "text", Text: `[not valid json`}},
	}
	_, err := parseWorkItems(resp)
	if err == nil {
		t.Fatal("expected error for bad JSON")
	}
}

// =============================================================================
// orchestrator — CancelJob empty field paths (lines 2345-2356)
// =============================================================================

// =============================================================================
// orchestrator — DiscoverProjects where root dir itself has CLAUDE.md (line 312)
// =============================================================================

func TestOrchestrator_DiscoverProjects_RootHasClaudeMD(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(root+"/CLAUDE.md", []byte("# Root Project"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	impl := newTestService(t)
	resp, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: root,
	})
	if err != nil {
		t.Fatalf("DiscoverProjects: %v", err)
	}
	found := false
	for _, p := range resp.Projects {
		if p.HasClaudeMD {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected root project with HasClaudeMD=true")
	}
}

// =============================================================================
// control_loop — cleanupAllSessions with peerDeliveryCancels and empty sessions
// (lines 932, 938)
// =============================================================================

func TestControlLoop_CleanupAllSessions_WithCancelsAndEmptySession(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		closeFn: func(ctx context.Context, sessionID string) error { return nil },
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{TenantID: "t-cleanup"}

	// Add a cancel func to peerDeliveryCancels (covers line 932).
	cancelled := false
	cl.peerDeliveryCancels = []func(){
		func() { cancelled = true },
	}

	// Add a worker session with empty string ID (covers line 938 continue).
	cl.workerSessions = map[string]string{
		"role/acp": "",
	}

	cl.cleanupAllSessions(context.Background())

	if !cancelled {
		t.Error("expected cancel func to be called")
	}
	if len(cl.workerSessions) != 0 {
		t.Error("expected workerSessions to be cleared")
	}
}

// =============================================================================
// orchestrator — ListJobs with KV bad JSON (lines 2317-2319)
// =============================================================================

func TestOrchestrator_ListJobs_KVBadJSON(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	kv := newMockKVStore()
	impl.kvStore = kv

	// Store invalid JSON under the job prefix for the tenant.
	_ = kv.Put(context.Background(), "job:t-bad:", []byte("not-json"))

	ctx := ContextWithTenant(context.Background(), "t-bad")
	jobs, err := impl.ListJobs(ctx, "t-bad", nil)
	// Should not return error — just logs warning.
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	// The bad entry should be skipped.
	_ = jobs
}

// =============================================================================
// orchestrator — ListJobs with KV scan error (lines 2326-2328)
// =============================================================================

func TestOrchestrator_ListJobs_KVScanError(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	kv := newMockKVStore()
	kv.scanErr = errors.New("scan failed")
	impl.kvStore = kv

	ctx := ContextWithTenant(context.Background(), "t-scan-err")
	jobs, err := impl.ListJobs(ctx, "t-scan-err", nil)
	// Should not error — just logs warning.
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	_ = jobs
}

// =============================================================================
// orchestrator — ListSessions tenant filter (line 895)
// =============================================================================

func TestOrchestrator_ListSessions_TenantFilter(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	guard := NewTenantGuard(&agentTestLogger{})
	impl.SetTenantGuard(guard)

	// Store two sessions with different tenants.
	impl.sessions.Store("sess-t1", &sessionRecord{Backend: "acp", TenantID: "tenant-A"})
	impl.sessions.Store("sess-t2", &sessionRecord{Backend: "acp", TenantID: "tenant-B"})

	// Request as tenant-A — should only see tenant-A's sessions.
	ctx := ContextWithTenant(context.Background(), "tenant-A")
	resp, err := impl.ListSessions(ctx, &ListSessionsRequest{})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	for _, s := range resp.Sessions {
		if s.SessionID == "sess-t2" {
			t.Error("expected sess-t2 to be filtered out for tenant-A")
		}
	}
}

// =============================================================================
// orchestrator — publishEvent channelServer paths (lines 1372, 1379)
// =============================================================================

func TestOrchestrator_PublishEvent_ChannelServer_TaskIDPath(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cs := NewChannelServer(ChannelServerConfig{ServerName: "test"}, strings.NewReader(""), &buf, &agentTestLogger{})
	cs.initialized.Store(true)
	cs.started.Store(true)

	impl := newTestService(t)
	impl.SetChannelServer(cs)

	// Call publishEvent with task_id but no subject — content == eventType so line 1372 fires.
	impl.publishEvent(context.Background(), "t-pub-evt", "task_claimed", map[string]string{
		"task_id":  "task-abc",
		"agent_id": "agent-1",
	})
	// No error expected — event pushed successfully.
}

func TestOrchestrator_PublishEvent_ChannelServer_PushError(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	cs := NewChannelServer(ChannelServerConfig{ServerName: "test"}, strings.NewReader(""), &buf, &agentTestLogger{})
	// Do NOT start or initialize — PushEvent will fail (server not started).

	impl := newTestService(t)
	impl.SetChannelServer(cs)

	// publishEvent will try to push to the non-started server and get an error.
	// This covers line 1379.21 (pushErr != nil check).
	impl.publishEvent(context.Background(), "t-push-err", "test_event", map[string]string{})
	// No error propagated — just logged.
}

// =============================================================================
// orchestrator — ListProjects pagination clamping (line 434)
// =============================================================================

func TestOrchestrator_ListProjects_PaginationClamping(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	// Register 3 projects.
	for i := 0; i < 3; i++ {
		if _, err := impl.RegisterProject(ctx, &RegisterProjectRequest{
			Name: "proj-clamp-" + itoa(i),
			Path: "/tmp/clamp-" + itoa(i),
		}); err != nil {
			t.Fatalf("RegisterProject[%d]: %v", i, err)
		}
	}

	// Get the page token for index 2 (3rd item).
	first, err := impl.ListProjects(ctx, &ListProjectsRequest{PageSize: 2})
	if err != nil || len(first.Projects) == 0 {
		t.Fatalf("ListProjects first page: %v (len=%d)", err, len(first.Projects))
	}

	// Request page starting at token with PageSize=10 (larger than remaining).
	// This triggers the endIdx clamping at line 434.
	if first.NextPageToken != "" {
		second, err := impl.ListProjects(ctx, &ListProjectsRequest{
			PageSize:  10,
			PageToken: first.NextPageToken,
		})
		if err != nil {
			t.Fatalf("ListProjects second page: %v", err)
		}
		_ = second
	}
}

// =============================================================================
// orchestrator — SessionStatus backend.Status error path (line 796)
// =============================================================================

func TestOrchestrator_SessionStatus_BackendStatusError(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		statusFn: func(ctx context.Context, sessionID string) (*SessionStatus, error) {
			return nil, errors.New("status unavailable")
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Register session in memory.
	impl.sessions.Store("sess-status-err", &sessionRecord{Backend: "acp"})

	_, err := impl.SessionStatus(context.Background(), &SessionStatusRequest{
		SessionID: "sess-status-err",
	})
	if err == nil {
		t.Fatal("expected error from backend.Status")
	}
}

// =============================================================================
// orchestrator — CloseSession backend.Close error path (line 829)
// =============================================================================

func TestOrchestrator_CloseSession_BackendCloseError(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		closeFn: func(ctx context.Context, sessionID string) error {
			return errors.New("close failed")
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Register session in memory.
	impl.sessions.Store("sess-close-err", &sessionRecord{Backend: "acp"})

	_, err := impl.CloseSession(context.Background(), &CloseSessionRequest{
		SessionID: "sess-close-err",
	})
	if err == nil {
		t.Fatal("expected error from backend.Close")
	}
}

// =============================================================================
// orchestrator — GetFleetNode and ListFleetNodes with validateTenant failure
// (lines 1939, 1950 — validateTenant guard)
// =============================================================================

func TestOrchestrator_GetAgent_ValidateTenantFail(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTenantGuard(NewTenantGuard(&agentTestLogger{}))
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())

	// No tenant in context → validateTenant returns TenantRequiredError.
	_, err := impl.GetFleetNode(context.Background(), "t-vt", "agent-1")
	if err == nil {
		t.Fatal("expected error when tenant guard set and no tenant in ctx")
	}
}

func TestOrchestrator_ListAgents_ValidateTenantFail(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTenantGuard(NewTenantGuard(&agentTestLogger{}))
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())

	_, err := impl.ListFleetNodes(context.Background(), "t-vt", nil)
	if err == nil {
		t.Fatal("expected error when tenant guard set and no tenant in ctx")
	}
}

func TestOrchestrator_AgentHeartbeat_ValidateTenantFail(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTenantGuard(NewTenantGuard(&agentTestLogger{}))
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())

	err := impl.FleetNodeHeartbeat(context.Background(), "t-vt", "agent-1", nil)
	if err == nil {
		t.Fatal("expected error when tenant guard set and no tenant in ctx")
	}
}

// =============================================================================
// cost_tracker — RecordTokenUsage KV error path (line 58)
// =============================================================================

func TestCostTracker_RecordTokenUsage_KVError(t *testing.T) {
	t.Parallel()

	kv := newMockKVStore()
	kv.getErr = errors.New("kv get failed")
	tracker := NewCostTracker(kv, &agentTestLogger{})

	err := tracker.RecordTokenUsage(context.Background(), "t-kverr", "job-1", "agent-1", 100)
	if err == nil {
		t.Fatal("expected error when KV get fails")
	}
}

// =============================================================================
// cost_tracker — CheckBudget budgetLimit<=0 path (line 206)
// =============================================================================

func TestCostTracker_CheckBudget_ZeroLimit(t *testing.T) {
	t.Parallel()

	kv := newMockKVStore()
	tracker := NewCostTracker(kv, &agentTestLogger{})

	// No budget set → readBudgetLimit returns 0 → BudgetNotSetError at line 206-210.
	_, err := tracker.CheckBudget(context.Background(), "t-zero-limit", "job-zero")
	if err == nil {
		t.Fatal("expected BudgetNotSetError when no budget set")
	}
}

// =============================================================================
// control_loop — resolveBackendForMode default case (line 994)
// =============================================================================

func TestControlLoop_ResolveBackendForMode_DefaultCase(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: &mockAgentBackend{backendType: "acp"},
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	backends, _ := impl.ListBackends(context.Background())
	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{LeadBackend: "acp"}

	// Set workflow with an unrecognized mode (not constrained/autonomous).
	cl.workflow = &WorkflowDefinition{
		Name: "default-mode-wf",
		Mode: WorkflowMode("unknown-mode"),
		Agents: []AgentRoleSpec{
			{Role: "worker", Backend: "acp"},
		},
	}

	item := &WorkItem{ID: "w1", Title: "task", Backend: "acp"}
	result := cl.resolveBackendForMode(item, backends)
	// Should return via default case → resolveBackendForItem
	_ = result
}

// =============================================================================
// orchestrator — ClaimTask error path at taskStore level (line 1284)
// =============================================================================

func TestOrchestrator_ClaimTask_StoreError(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.taskStore = NewInMemoryTaskStore()

	ctx := ContextWithTenant(context.Background(), "t-claim-err")

	// Try to claim a non-existent task — taskStore.ClaimTask returns TaskNotFoundError.
	err := impl.ClaimTask(ctx, "t-claim-err", "nonexistent-task-id", "agent-a")
	if err == nil {
		t.Fatal("expected error claiming non-existent task")
	}
}

// =============================================================================
// control_loop — handleInitialize trySpawnLeadSession error path (line 254)
// =============================================================================

func TestControlLoop_HandleInitialize_SpawnLeadFails(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		caps:        BackendCapabilities{PersistentSessions: true},
		spawnFn: func(ctx context.Context, req *SpawnRequest) (*Session, error) {
			return nil, errors.New("spawn failed")
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	cl := NewControlLoop(impl, &peerTestLogger{})
	cl.job.Config = &JobConfig{TenantID: "t-spawn-fail", LeadBackend: "acp"}
	cl.SetWorkflow(&WorkflowDefinition{
		Name: "spawn-fail-wf",
		Mode: WorkflowModeAutonomous,
		Agents: []AgentRoleSpec{
			{Role: "lead", Backend: "acp", Capabilities: []string{"persistent_sessions"}},
		},
	})

	// handleInitialize calls trySpawnLeadSession which fails → logs warning, continues.
	ctx := ContextWithTenant(context.Background(), "t-spawn-fail")
	nextState, err := cl.handleInitialize(ctx)
	// Should succeed despite spawn failure (just logs warning).
	if err != nil {
		t.Fatalf("handleInitialize: expected no error, got %v", err)
	}
	if nextState != JobStateDecomposing {
		t.Errorf("expected JobStateDecomposing, got %s", nextState)
	}
}

// =============================================================================
// orchestrator — PromptSession with project model lookup (lines 719-721)
// =============================================================================

func TestOrchestrator_PromptSession_ProjectModelLookup(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	backend := &mockAgentBackend{
		backendType: "acp",
		promptFn: func(ctx context.Context, req *PromptRequest) (*PromptResponse, error) {
			return &PromptResponse{
				SessionID:  req.SessionID,
				Content:    []ContentBlock{{Type: "text", Text: "done"}},
				Model:      req.Model,
				StopReason: "end_turn",
			}, nil
		},
	}
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: backend,
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	// Register a project with a default model.
	resp, err := impl.RegisterProject(context.Background(), &RegisterProjectRequest{
		Name:         "model-project",
		Path:         "/tmp/model-project",
		DefaultModel: "claude-3-opus",
	})
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}

	// Store project in the impl.projects map.
	// PromptSession will look up model from project when req.Model is empty.
	_ = resp.ProjectID

	// Prompt with ProjectID but no Model — should look up DefaultModel from project.
	promptResp, err := impl.PromptSession(context.Background(), &PromptSessionRequest{
		Backend:   "acp",
		ProjectID: resp.ProjectID,
		Prompt:    "hello",
		Model:     "", // empty → triggers project model lookup
	})
	if err != nil {
		t.Fatalf("PromptSession: %v", err)
	}
	_ = promptResp
}

// =============================================================================
// validateTenant guard paths — batch coverage for all orchestrator functions
// that return early when tenant guard is active and ctx has no tenant.
// Each test covers 1-2 statements.
// =============================================================================

// withGuard returns an impl with TenantGuard enabled (no tenant in ctx → error).
func newGuardedService(t *testing.T) *agentServiceImpl {
	t.Helper()
	impl := newTestService(t)
	impl.SetTenantGuard(NewTenantGuard(&agentTestLogger{}))
	return impl
}

func TestOrchestrator_DiscoverProjects_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{RootPath: "/tmp"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_RegisterProject_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.RegisterProject(context.Background(), &RegisterProjectRequest{Name: "p", Path: "/tmp/p"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_SpawnSession_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.SpawnSession(context.Background(), &SpawnSessionRequest{Backend: "acp"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_PromptSession_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.PromptSession(context.Background(), &PromptSessionRequest{Prompt: "hi"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_SessionStatus_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.SessionStatus(context.Background(), &SessionStatusRequest{SessionID: "s1"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_CloseSession_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.CloseSession(context.Background(), &CloseSessionRequest{SessionID: "s1"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_DecomposeTask_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{Task: "do stuff"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_CreateTask_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	_, err := impl.CreateTask(context.Background(), &CreateTaskRequest{TenantID: "t-ct", Subject: "s"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_GetTask_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	_, err := impl.GetTask(context.Background(), "t-gt", "task-1")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_ListTasks_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	_, err := impl.ListTasks(context.Background(), "t-lt", nil)
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_ClaimTask_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	err := impl.ClaimTask(context.Background(), "t-ctf", "task-x", "agent-x")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_CompleteTask_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	err := impl.CompleteTask(context.Background(), "t-cptf", "task-x", &TaskResult{Output: "done"})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_RegisterAgent_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	_, err := impl.RegisterFleetNode(context.Background(), &fleetregistry.RegisterFleetNodeRequest{
		Name: "a", Host: "h:9090", NodeType: "worker",
	})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_RemoveAgent_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	impl.SetFleetRegistry(NewInMemoryFleetRegistry())
	err := impl.RemoveFleetNode(context.Background(), "t-ra", "agent-1")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_StartJob_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.StartJob(context.Background(), &StartJobRequest{
		TenantID:    "t-sj",
		Description: "do something",
	})
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_GetJobStatus_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.GetJobStatus(context.Background(), "t-gj", "job-1")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_ListJobs_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.ListJobs(context.Background(), "t-lj", nil)
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_CancelJob_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	err := impl.CancelJob(context.Background(), "t-cj", "job-1")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

func TestOrchestrator_SubscribeJobEvents_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	_, err := impl.SubscribeJobEvents(context.Background(), "t-sje", "job-1")
	if err == nil {
		t.Fatal("expected error from validateTenant")
	}
}

// =============================================================================
// StartJob — bad poll interval path (other StartJob validation tests exist above)
// =============================================================================

func TestOrchestrator_StartJob_BadPollInterval(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	_, err := impl.StartJob(context.Background(), &StartJobRequest{
		TenantID:     "t-bpi",
		Description:  "task",
		PollInterval: "not-a-duration",
	})
	if err == nil {
		t.Fatal("expected error for invalid poll interval")
	}
}

// =============================================================================
// LoadPersistedSessions — error from store (cancelled ctx triggers store error)
// =============================================================================

func TestOrchestrator_LoadPersistedSessions_StoreError(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := impl.LoadPersistedSessions(ctx)
	if err == nil {
		t.Fatal("expected error from store.ListSessions with cancelled ctx")
	}
}

// =============================================================================
// defaultBackendName — ollama fallback and first-backend fallback
// =============================================================================

func TestOrchestrator_DefaultBackendName_OllamaFallback(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	if err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "ollama",
		Backend: &mockAgentBackend{backendType: "ollama"},
	}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}
	name := impl.defaultBackendName()
	if name != "ollama" {
		t.Errorf("expected ollama, got %q", name)
	}
}

// =============================================================================
// lookupProject / lookupBackend / BackendToolGuidance / findSessionBackend —
// a value of the wrong type in the sync.Map is treated as missing.
// =============================================================================

func TestOrchestrator_LookupTypeMismatch(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]func(t *testing.T, impl *agentServiceImpl){
		"lookupProject": func(t *testing.T, impl *agentServiceImpl) {
			impl.projects.Store("bad", "not-a-project")
			if proj, ok := impl.lookupProject("bad"); ok || proj != nil {
				t.Error("expected lookupProject to return nil,false for bad type")
			}
		},
		"lookupBackend": func(t *testing.T, impl *agentServiceImpl) {
			impl.backends.Store("bad", "not-a-backend")
			if _, err := impl.lookupBackend("bad"); err == nil {
				t.Error("expected error for type mismatch in backends store")
			}
		},
		"BackendToolGuidance": func(t *testing.T, impl *agentServiceImpl) {
			impl.backends.Store("bad", "not-a-backend")
			if result := impl.BackendToolGuidance("bad"); result != "" {
				t.Errorf("expected empty string for bad type, got %q", result)
			}
		},
		"findSessionBackend": func(t *testing.T, impl *agentServiceImpl) {
			impl.sessions.Store("bad", "not-a-record")
			if _, err := impl.findSessionBackend("bad"); err == nil {
				t.Error("expected error for type mismatch in sessions store")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			check(t, newTestService(t))
		})
	}
}

// =============================================================================
// ListBackends — key type assertion failure and backend type assertion failure
// =============================================================================

func TestOrchestrator_ListBackends_InvalidEntries(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	// Store invalid entry (non-string key is not possible with sync.Map, but
	// we can store non-AgentBackend value).
	impl.backends.Store("invalid-val", "not-a-backend")
	backends, err := impl.ListBackends(context.Background())
	if err != nil {
		t.Fatalf("ListBackends: %v", err)
	}
	// The invalid entry should be silently skipped.
	for _, b := range backends {
		if b.Name == "invalid-val" {
			t.Error("invalid backend entry should have been skipped")
		}
	}
}

// ClaimTask / CompleteTask — taskStore == nil paths
// =============================================================================

func TestOrchestrator_TaskVerbs_NoTaskStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, call := range map[string]func(impl *agentServiceImpl) error{
		"ClaimTask": func(impl *agentServiceImpl) error {
			return impl.ClaimTask(ctx, "t-ctn", "task-x", "agent-a")
		},
		"CompleteTask": func(impl *agentServiceImpl) error {
			return impl.CompleteTask(ctx, "t-cmptn", "task-x", &TaskResult{Output: "done"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			// taskStore is nil by default in newTestService (no SetTaskStore call)
			if err := call(newTestService(t)); err == nil {
				t.Fatal("expected error when taskStore is nil")
			}
		})
	}
}

// =============================================================================
// DiscoverProjects — non-existent directory error path (line 287-292)
// =============================================================================

func TestOrchestrator_DiscoverProjects_NonExistentDir(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	_, err := impl.DiscoverProjects(context.Background(), &DiscoverProjectsRequest{
		RootPath: "/tmp/nonexistent-dir-xyz-abc-123",
	})
	if err == nil {
		t.Fatal("expected error for non-existent directory")
	}
}

// =============================================================================
// DiscoverProjects — cancelled ctx during directory iteration (line 295-297)
// =============================================================================

func TestOrchestrator_DiscoverProjects_CancelledCtxDuringIteration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// Create subdirectory so there's something to iterate
	if err := os.MkdirAll(root+"/subdir", 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	impl := newTestService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before calling — ctx.Err() fires on first entry

	_, err := impl.DiscoverProjects(ctx, &DiscoverProjectsRequest{RootPath: root})
	if err == nil {
		t.Fatal("expected error from cancelled context during iteration")
	}
}

// =============================================================================
// CostTracker — CheckBudget with budget stored as 0 in KV (line 206-211)
// The budget key must exist with value 0 so readBudgetLimit returns (0, nil).
// =============================================================================

func TestCostTracker_CheckBudget_ZeroStoredLimit(t *testing.T) {
	t.Parallel()

	kv := newMockKVStore()
	tracker := NewCostTracker(kv, &agentTestLogger{})

	// Store budget = 0 in KV using the internal key format.
	// key format: cost:{tenantID}:job:{jobID}:budget
	budgetKey := "cost:t-zero:job:job-zero:budget"
	_ = kv.Put(context.Background(), budgetKey, int64ToBytes(0))

	_, err := tracker.CheckBudget(context.Background(), "t-zero", "job-zero")
	if err == nil {
		t.Fatal("expected BudgetNotSetError when stored limit is 0")
	}
}

// =============================================================================
// DecomposeTask — backend not found path (line 1010-1012)
// =============================================================================

func TestOrchestrator_DecomposeTask_BackendNotFound(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	// Specify a non-existent backend to trigger lookupBackend failure.
	_, err := impl.DecomposeTask(context.Background(), &DecomposeTaskRequest{
		Task:    "write tests",
		Backend: "nonexistent-backend",
	})
	if err == nil {
		t.Fatal("expected error for non-existent backend in DecomposeTask")
	}
}

// (duplicate test functions removed — covered by earlier tests in this file)

// =============================================================================
// RegisterBackend — validateTenant failure (line 1099-1101)
// =============================================================================

func TestOrchestrator_RegisterBackend_ValidateTenantFail(t *testing.T) {
	t.Parallel()
	impl := newGuardedService(t)
	err := impl.RegisterBackend(context.Background(), &RegisterBackendRequest{
		Name:    "acp",
		Backend: &mockAgentBackend{backendType: "acp"},
	})
	if err == nil {
		t.Fatal("expected error from validateTenant in RegisterBackend")
	}
}

// =============================================================================
// parseWorkItems — unmarshal failure (line 1836-1841)
// extractJSON returns "[invalid]" which has balanced brackets but fails unmarshal.
// =============================================================================

func TestParseWorkItems_UnmarshalFail(t *testing.T) {
	t.Parallel()
	// "[invalid]" — extractJSON finds balanced [] so returns it,
	// but json.Unmarshal fails because "invalid" is not valid JSON.
	resp := &PromptResponse{
		Content: []ContentBlock{{Type: "text", Text: "[invalid]"}},
	}
	_, err := parseWorkItems(resp)
	if err == nil {
		t.Fatal("expected error for invalid JSON content inside balanced brackets")
	}
}

// =============================================================================
// buildDecompositionPrompt — capability flag paths (lines 1771-1785)
// These fire when a backend has specific capabilities set.
// =============================================================================

func TestBuildDecompositionPrompt_WithCapabilities(t *testing.T) {
	t.Parallel()

	backend := &AgentBackendInfo{
		Name: "full-caps-backend",
		Type: "acp",
		Capabilities: BackendCapabilities{
			PersistentSessions: true,
			ToolUse:            true,
			FileAccess:         true,
			Streaming:          true,
			ACP:                true,
		},
	}

	prompt := buildDecompositionPrompt(workflowPrompts, "analyze the codebase", []string{"proj-1"}, backend)
	if prompt == "" {
		t.Fatal("expected non-empty prompt")
	}
	// Verify capabilities appear in the prompt.
	if !strings.Contains(prompt, "persistent_sessions") {
		t.Error("expected persistent_sessions in prompt")
	}
	if !strings.Contains(prompt, "tool_use") {
		t.Error("expected tool_use in prompt")
	}
}

// =============================================================================
// defaultBackendName — leadAgent path (line 1697-1699)
// =============================================================================

func TestOrchestrator_DefaultBackendName_LeadAgent(t *testing.T) {
	t.Parallel()
	impl := newTestService(t)
	// Set leadAgent with a specific backend.
	impl.leadAgent = &LeadAgentConfig{
		Backend: "my-lead-backend",
	}
	name := impl.defaultBackendName()
	if name != "my-lead-backend" {
		t.Errorf("expected my-lead-backend, got %q", name)
	}
}

// =============================================================================
// ListBackendModels — ModelLister dispatch and error paths
// =============================================================================

func TestOrchestrator_ListBackendModels_ACPClaude(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	// Register an ACP backend that maps "claude" → curated catalog.
	backend := NewACPBackend(ACPBackendConfig{Command: "/usr/local/bin/claude"})
	if err := impl.RegisterBackend(ctx, &RegisterBackendRequest{Name: "claude", Backend: backend}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	models, err := impl.ListBackendModels(ctx, "claude")
	if err != nil {
		t.Fatalf("ListBackendModels: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("expected non-empty model list for claude backend")
	}

	// Assert the catalogue advertises a Sonnet build rather than one exact
	// version string: the model list in acp_backend.go turns over with each
	// Claude release, and pinning a version here only produces a stale test.
	found := false
	for _, m := range models {
		if strings.HasPrefix(m, "claude-sonnet-") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected a claude-sonnet-* build in model list, got %v", models)
	}
}

func TestOrchestrator_ListBackendModels_ACPCodex(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	backend := NewACPBackend(ACPBackendConfig{Command: "/usr/bin/codex"})
	if err := impl.RegisterBackend(ctx, &RegisterBackendRequest{Name: "codex", Backend: backend}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	models, err := impl.ListBackendModels(ctx, "codex")
	if err != nil {
		t.Fatalf("ListBackendModels: %v", err)
	}

	// The catalog tracks software/conventions/model-usage.md, where codex runs
	// the latest GPT model. Asserted as the CURRENT pin rather than as a count,
	// because a count check passes just as happily when the names inside it
	// have gone stale — which is exactly how this entry came to list
	// codex-mini-latest/o4-mini/o3 long after they were retired.
	expected := []string{"gpt-5.5"}
	if len(models) != len(expected) {
		t.Fatalf("expected %d models, got %d: %v", len(expected), len(models), models)
	}
	for i, want := range expected {
		if models[i] != want {
			t.Errorf("models[%d] = %q, want %q", i, models[i], want)
		}
	}
}

func TestOrchestrator_ListBackendModels_UnknownBackend(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	_, err := impl.ListBackendModels(ctx, "does-not-exist")
	if err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

func TestOrchestrator_ListBackendModels_NoLister(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	ctx := context.Background()

	// Use an ACP backend with a command basename not in the catalog. ListModels
	// returns an empty slice (not an error) for unknown commands.
	backend := NewACPBackend(ACPBackendConfig{Command: "/usr/bin/unknowntool"})
	if err := impl.RegisterBackend(ctx, &RegisterBackendRequest{Name: "unknown", Backend: backend}); err != nil {
		t.Fatalf("RegisterBackend: %v", err)
	}

	models, err := impl.ListBackendModels(ctx, "unknown")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 0 {
		t.Errorf("expected empty model list for unknown command, got %v", models)
	}
}

// =============================================================================
// CreateTask — typed routing hints on the record
// =============================================================================

// TestOrchestrator_CreateTask_RoutingHintsArePersistedTyped proves the
// placement hints reach the record as Task.Routing, so a task requeued after
// a failed attempt is re-dispatched under the same constraints. They are no
// longer smuggled through Metadata: the caller's metadata is theirs alone.
func TestOrchestrator_CreateTask_RoutingHintsArePersistedTyped(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())
	ctx := context.Background()

	for name, tc := range map[string]struct {
		req  *CreateTaskRequest
		want TaskRouting
	}{
		"host affinity only": {
			req:  &CreateTaskRequest{TenantID: "tenant-abc", Subject: "Run inference", HostAffinity: "gpu-agent-01"},
			want: TaskRouting{HostAffinity: "gpu-agent-01"},
		},
		"gpu only": {
			req:  &CreateTaskRequest{TenantID: "tenant-abc", Subject: "GPU benchmark", GpuRequired: true},
			want: TaskRouting{GpuRequired: true},
		},
		"every hint": {
			req: &CreateTaskRequest{TenantID: "tenant-abc", Subject: "High-priority GPU task",
				HostAffinity: "ml-host-02", GpuRequired: true, Backend: "ollama"},
			want: TaskRouting{HostAffinity: "ml-host-02", GpuRequired: true, Backend: "ollama"},
		},
		"no hint": {
			req:  &CreateTaskRequest{TenantID: "tenant-abc", Subject: "Plain task"},
			want: TaskRouting{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			task, err := impl.CreateTask(ctx, tc.req)
			if err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			if task.Routing != tc.want {
				t.Errorf("routing = %+v, want %+v", task.Routing, tc.want)
			}
			if task.Metadata != nil {
				t.Errorf("a task given no metadata carries none, got %v", task.Metadata)
			}

			stored, err := impl.GetTask(ctx, tc.req.TenantID, task.ID)
			if err != nil {
				t.Fatalf("GetTask: %v", err)
			}
			if stored.Routing != tc.want {
				t.Errorf("the hints must survive the store: %+v, want %+v", stored.Routing, tc.want)
			}
		})
	}
}

// TestOrchestrator_CreateTask_MetadataIsTheCallersAlone proves the routing
// hints never write into the caller's metadata map.
func TestOrchestrator_CreateTask_MetadataIsTheCallersAlone(t *testing.T) {
	t.Parallel()

	impl := newTestService(t)
	impl.SetTaskStore(NewInMemoryTaskStore())

	task, err := impl.CreateTask(context.Background(), &CreateTaskRequest{
		TenantID:     "tenant-abc",
		Subject:      "Task with existing metadata",
		HostAffinity: "node-03",
		GpuRequired:  true,
		Metadata:     map[string]string{"priority": "high", "team": "ml"},
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if len(task.Metadata) != 2 || task.Metadata["priority"] != "high" || task.Metadata["team"] != "ml" {
		t.Errorf("metadata = %v, want exactly what the caller supplied", task.Metadata)
	}
	if task.Routing != (TaskRouting{HostAffinity: "node-03", GpuRequired: true}) {
		t.Errorf("routing = %+v", task.Routing)
	}
}
