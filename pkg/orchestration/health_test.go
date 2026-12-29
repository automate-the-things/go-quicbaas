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
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// =============================================================================
// Mock AgentService for Health Monitor Tests
// =============================================================================

// healthMockAgentService is a minimal mock of AgentService used by health
// monitor tests. Only ListSessions, SessionStatus, and HealthCheck are
// exercised; other methods return zero values.
type healthMockAgentService struct {
	listSessionsFn  func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error)
	sessionStatusFn func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error)
}

func (m *healthMockAgentService) DiscoverProjects(ctx context.Context, req *DiscoverProjectsRequest) (*DiscoverProjectsResponse, error) {
	return &DiscoverProjectsResponse{}, nil
}

func (m *healthMockAgentService) RegisterProject(ctx context.Context, req *RegisterProjectRequest) (*RegisterProjectResponse, error) {
	return &RegisterProjectResponse{}, nil
}

func (m *healthMockAgentService) ListProjects(ctx context.Context, req *ListProjectsRequest) (*ListProjectsResponse, error) {
	return &ListProjectsResponse{}, nil
}

func (m *healthMockAgentService) SpawnSession(ctx context.Context, req *SpawnSessionRequest) (*SpawnSessionResponse, error) {
	return &SpawnSessionResponse{}, nil
}

func (m *healthMockAgentService) PromptSession(ctx context.Context, req *PromptSessionRequest) (*PromptSessionResponse, error) {
	return &PromptSessionResponse{}, nil
}

func (m *healthMockAgentService) SessionStatus(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
	if m.sessionStatusFn != nil {
		return m.sessionStatusFn(ctx, req)
	}
	return &SessionStatusResponse{
		SessionID: req.SessionID,
		State:     SessionStateActive,
	}, nil
}

func (m *healthMockAgentService) CloseSession(ctx context.Context, req *CloseSessionRequest) (*CloseSessionResponse, error) {
	return &CloseSessionResponse{}, nil
}

func (m *healthMockAgentService) ListSessions(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
	if m.listSessionsFn != nil {
		return m.listSessionsFn(ctx, req)
	}
	return &ListSessionsResponse{}, nil
}

func (m *healthMockAgentService) DecomposeTask(ctx context.Context, req *DecomposeTaskRequest) (*DecomposeTaskResponse, error) {
	return &DecomposeTaskResponse{}, nil
}

func (m *healthMockAgentService) ListBackends(ctx context.Context) ([]*AgentBackendInfo, error) {
	return nil, nil
}

func (m *healthMockAgentService) RegisterBackend(ctx context.Context, req *RegisterBackendRequest) error {
	return nil
}

func (m *healthMockAgentService) RegisterAPIInferenceBackend(_ context.Context, _ *RegisterAPIInferenceBackendRequest) error {
	return nil
}

func (m *healthMockAgentService) CreateTask(_ context.Context, _ *CreateTaskRequest) (*Task, error) {
	return &Task{}, nil
}

func (m *healthMockAgentService) GetTask(_ context.Context, _, _ string) (*Task, error) {
	return &Task{}, nil
}

func (m *healthMockAgentService) ListTasks(_ context.Context, _ string, _ *TaskFilter) ([]*Task, error) {
	return nil, nil
}

func (m *healthMockAgentService) ClaimTask(_ context.Context, _, _, _ string) error {
	return nil
}

func (m *healthMockAgentService) CompleteTask(_ context.Context, _, _ string, _ *TaskResult) error {
	return nil
}

func (m *healthMockAgentService) BlockTask(_ context.Context, _, _ string, _ TaskBlockKind, _ string) error {
	return nil
}

func (m *healthMockAgentService) ReadmitTask(_ context.Context, _, _ string) error {
	return nil
}

func (*healthMockAgentService) CloseBlockedTask(_ context.Context, _, _ string, _ *TaskResult) error {
	return nil
}

func (m *healthMockAgentService) BumpTaskReviewRoundBudget(_ context.Context, _, _ string) (int, error) {
	return 0, nil
}

func (m *healthMockAgentService) DeleteTask(_ context.Context, _, _ string) error {
	return nil
}

func (m *healthMockAgentService) RegisterFleetNode(_ context.Context, _ *fleetregistry.RegisterFleetNodeRequest) (*fleetregistry.RegisterFleetNodeResponse, error) {
	return &fleetregistry.RegisterFleetNodeResponse{}, nil
}

func (m *healthMockAgentService) GetFleetNode(_ context.Context, _, _ string) (*fleetregistry.FleetNode, error) {
	return &fleetregistry.FleetNode{}, nil
}

func (m *healthMockAgentService) ListFleetNodes(_ context.Context, _ string, _ *fleetregistry.FleetNodeFilter) ([]*fleetregistry.FleetNode, error) {
	return nil, nil
}

func (m *healthMockAgentService) RemoveFleetNode(_ context.Context, _, _ string) error {
	return nil
}

func (m *healthMockAgentService) FleetNodeHeartbeat(_ context.Context, _, _ string, _ *fleetregistry.FleetNodeObservation) error {
	return nil
}

func (m *healthMockAgentService) HealthCheck(ctx context.Context) (*HealthCheckReport, error) {
	monitor := NewAgentHealthMonitor(m, &agentTestLogger{})
	return monitor.CheckAll(ctx), nil
}

func (m *healthMockAgentService) StartJob(_ context.Context, _ *StartJobRequest) (*StartJobResponse, error) {
	return nil, nil
}

func (m *healthMockAgentService) GetJobStatus(_ context.Context, _, _ string) (*JobStatus, error) {
	return nil, nil
}

func (m *healthMockAgentService) ListJobs(_ context.Context, _ string, _ *JobFilter) ([]*JobStatus, error) {
	return nil, nil
}

func (m *healthMockAgentService) CancelJob(_ context.Context, _, _ string) error {
	return nil
}

func (m *healthMockAgentService) SubscribeJobEvents(_ context.Context, _, _ string) (<-chan *JobEvent, error) {
	return nil, nil
}

func (m *healthMockAgentService) BackendToolGuidance(_ string) string {
	return ""
}

func (m *healthMockAgentService) ListBackendModels(_ context.Context, _ string) ([]string, error) {
	return []string{}, nil
}

// Infer is a no-op stub satisfying the AgentService interface.
func (m *healthMockAgentService) Infer(_ context.Context, _ *InferRequest) (<-chan *InferChunk, error) {
	ch := make(chan *InferChunk)
	close(ch)
	return ch, nil
}

func (m *healthMockAgentService) ListWorkflows(_ context.Context) ([]*WorkflowDefinition, error) {
	return []*WorkflowDefinition{}, nil
}

func (m *healthMockAgentService) GetWorkflow(_ context.Context, name string) (*WorkflowDefinition, error) {
	return nil, &WorkflowNotFoundError{Name: name}
}

func (m *healthMockAgentService) RegisterWorkflow(_ context.Context, def *WorkflowDefinition) error {
	return nil
}

func (m *healthMockAgentService) UpdateWorkflow(_ context.Context, def *WorkflowDefinition) error {
	return nil
}

func (m *healthMockAgentService) DeleteWorkflow(_ context.Context, name string) error {
	return nil
}

func (m *healthMockAgentService) SubmitTaskArtifacts(_ context.Context, _, _ string, _ []Artifact) error {
	return nil
}

func (m *healthMockAgentService) GetTaskArtifact(_ context.Context, _, _, _ string) (*Artifact, error) {
	return nil, nil
}

func (m *healthMockAgentService) ListTaskArtifacts(_ context.Context, _, _ string) ([]Artifact, error) {
	return nil, nil
}

func (m *healthMockAgentService) SpawnChildJob(_ context.Context, _ *SpawnChildJobRequest) (*SpawnChildJobResponse, error) {
	return nil, nil
}

// Compile-time interface check.
var _ AgentService = (*healthMockAgentService)(nil)

// =============================================================================
// Constructor Tests
// =============================================================================

func TestNewAgentHealthMonitor(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{}
	logger := &agentTestLogger{}

	monitor := NewAgentHealthMonitor(svc, logger)
	if monitor == nil {
		t.Fatal("expected non-nil monitor")
	}
	if monitor.interval != DefaultHealthCheckInterval {
		t.Errorf("expected interval %v, got %v", DefaultHealthCheckInterval, monitor.interval)
	}
	if monitor.timeout != DefaultHealthCheckTimeout {
		t.Errorf("expected timeout %v, got %v", DefaultHealthCheckTimeout, monitor.timeout)
	}
	if monitor.running.Load() {
		t.Error("expected monitor to not be running initially")
	}
}

func TestNewAgentHealthMonitor_FieldsSet(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{}
	logger := &agentTestLogger{}

	monitor := NewAgentHealthMonitor(svc, logger)
	if monitor.service != AgentService(svc) {
		t.Error("expected service to be set")
	}
	if monitor.logger != logger {
		t.Error("expected logger to be set")
	}
	if monitor.done == nil {
		t.Error("expected done channel to be initialized")
	}
}

// =============================================================================
// CheckAll Tests
// =============================================================================

func TestAgentHealthMonitor_CheckAll_AllHealthy(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{
				Sessions: []*SessionInfo{
					{SessionID: "sess-1", Backend: "mock", State: SessionStateActive, CreatedAt: 1000},
					{SessionID: "sess-2", Backend: "mock", State: SessionStateIdle, CreatedAt: 2000},
				},
				Timestamp: time.Now().UnixNano(),
			}, nil
		},
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			return &SessionStatusResponse{
				SessionID: req.SessionID,
				State:     SessionStateActive,
			}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	report := monitor.CheckAll(context.Background())

	if report.TotalSessions != 2 {
		t.Fatalf("expected 2 total sessions, got %d", report.TotalSessions)
	}
	if report.Healthy != 2 {
		t.Errorf("expected 2 healthy, got %d", report.Healthy)
	}
	if report.Unhealthy != 0 {
		t.Errorf("expected 0 unhealthy, got %d", report.Unhealthy)
	}
	if report.Closed != 0 {
		t.Errorf("expected 0 closed, got %d", report.Closed)
	}
	if len(report.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(report.Results))
	}
	for _, r := range report.Results {
		if !r.Healthy {
			t.Errorf("expected session %s to be healthy", r.SessionID)
		}
	}
}

func TestAgentHealthMonitor_CheckAll_SomeUnhealthy(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{
				Sessions: []*SessionInfo{
					{SessionID: "sess-healthy", Backend: "mock", State: SessionStateActive, CreatedAt: 1000},
					{SessionID: "sess-error", Backend: "mock", State: SessionStateActive, CreatedAt: 2000},
					{SessionID: "sess-closed", Backend: "mock", State: SessionStateActive, CreatedAt: 3000},
				},
				Timestamp: time.Now().UnixNano(),
			}, nil
		},
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			switch req.SessionID {
			case "sess-healthy":
				return &SessionStatusResponse{
					SessionID: req.SessionID,
					State:     SessionStateActive,
				}, nil
			case "sess-error":
				return &SessionStatusResponse{
					SessionID: req.SessionID,
					State:     SessionStateError,
				}, nil
			case "sess-closed":
				return &SessionStatusResponse{
					SessionID: req.SessionID,
					State:     SessionStateClosed,
				}, nil
			default:
				return nil, &SessionNotFoundError{SessionID: req.SessionID}
			}
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	report := monitor.CheckAll(context.Background())

	if report.TotalSessions != 3 {
		t.Fatalf("expected 3 total sessions, got %d", report.TotalSessions)
	}
	if report.Healthy != 1 {
		t.Errorf("expected 1 healthy, got %d", report.Healthy)
	}
	if report.Unhealthy != 1 {
		t.Errorf("expected 1 unhealthy, got %d", report.Unhealthy)
	}
	if report.Closed != 1 {
		t.Errorf("expected 1 closed, got %d", report.Closed)
	}
}

func TestAgentHealthMonitor_CheckAll_NoSessions(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{
				Sessions:  []*SessionInfo{},
				Timestamp: time.Now().UnixNano(),
			}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	report := monitor.CheckAll(context.Background())

	if report.TotalSessions != 0 {
		t.Errorf("expected 0 total sessions, got %d", report.TotalSessions)
	}
	if report.Healthy != 0 {
		t.Errorf("expected 0 healthy, got %d", report.Healthy)
	}
	if report.Unhealthy != 0 {
		t.Errorf("expected 0 unhealthy, got %d", report.Unhealthy)
	}
	if len(report.Results) != 0 {
		t.Errorf("expected 0 results, got %d", len(report.Results))
	}
}

func TestAgentHealthMonitor_CheckAll_ListSessionsError(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return nil, &AgentServiceError{
				Sentinel: ErrAgentServiceUnavailable,
				Message:  "connection refused",
			}
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	report := monitor.CheckAll(context.Background())

	if report.TotalSessions != 0 {
		t.Errorf("expected 0 total sessions on error, got %d", report.TotalSessions)
	}
	if report.Timestamp == 0 {
		t.Error("expected non-zero timestamp even on error")
	}
}

func TestAgentHealthMonitor_CheckAll_StatusError(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{
				Sessions: []*SessionInfo{
					{SessionID: "sess-dead", Backend: "mock", State: SessionStateActive, CreatedAt: 1000},
				},
				Timestamp: time.Now().UnixNano(),
			}, nil
		},
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			return nil, &SessionNotFoundError{SessionID: req.SessionID}
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	report := monitor.CheckAll(context.Background())

	if report.Unhealthy != 1 {
		t.Errorf("expected 1 unhealthy, got %d", report.Unhealthy)
	}
	if len(report.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(report.Results))
	}
	if report.Results[0].Healthy {
		t.Error("expected session to be unhealthy")
	}
	if report.Results[0].Error == "" {
		t.Error("expected error message to be set")
	}
	if report.Results[0].State != SessionStateError {
		t.Errorf("expected error state, got %q", report.Results[0].State)
	}
}

// =============================================================================
// CheckSession Tests
// =============================================================================

func TestAgentHealthMonitor_CheckSession(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			return &SessionStatusResponse{
				SessionID: req.SessionID,
				State:     SessionStateIdle,
				Uptime:    3600,
			}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	result, err := monitor.CheckSession(context.Background(), "sess-1")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !result.Healthy {
		t.Error("expected session to be healthy")
	}
	if result.State != SessionStateIdle {
		t.Errorf("expected idle state, got %q", result.State)
	}
	if result.SessionID != "sess-1" {
		t.Errorf("expected session ID 'sess-1', got %q", result.SessionID)
	}
}

func TestAgentHealthMonitor_CheckSession_Error(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			return nil, &SessionNotFoundError{SessionID: req.SessionID}
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	result, err := monitor.CheckSession(context.Background(), "sess-gone")
	if err != nil {
		t.Fatalf("expected no error (error is in result), got %v", err)
	}
	if result.Healthy {
		t.Error("expected session to be unhealthy")
	}
	if result.State != SessionStateError {
		t.Errorf("expected error state, got %q", result.State)
	}
	if result.Error == "" {
		t.Error("expected error message in result")
	}
}

func TestAgentHealthMonitor_CheckSession_EmptyID(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{}
	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})

	_, err := monitor.CheckSession(context.Background(), "")
	if err == nil {
		t.Fatal("expected error for empty session ID")
	}
	if !errors.Is(err, ErrSessionIDRequired) {
		t.Fatalf("expected ErrSessionIDRequired, got %v", err)
	}
}

func TestAgentHealthMonitor_CheckSession_ClosedState(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		sessionStatusFn: func(ctx context.Context, req *SessionStatusRequest) (*SessionStatusResponse, error) {
			return &SessionStatusResponse{
				SessionID: req.SessionID,
				State:     SessionStateClosed,
			}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	result, err := monitor.CheckSession(context.Background(), "sess-closed")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result.Healthy {
		t.Error("expected closed session to be unhealthy")
	}
	if result.State != SessionStateClosed {
		t.Errorf("expected closed state, got %q", result.State)
	}
}

// =============================================================================
// Start/Stop Tests
// =============================================================================

// waitForHealthCondition polls cond until it is true or timeout elapses, using a
// ticker rather than time.Sleep (per project conventions) so the monitor tests are
// deterministic instead of assuming a fixed wall-clock window under parallel load.
func waitForHealthCondition(t *testing.T, timeout time.Duration, msg string, cond func() bool) {
	t.Helper()
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(timeout)
	for {
		if cond() {
			return
		}
		select {
		case <-deadline:
			t.Fatal(msg)
		case <-tick.C:
		}
	}
}

func TestAgentHealthMonitor_StartStop(t *testing.T) {
	t.Parallel()

	var checkCount atomic.Int64

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			checkCount.Add(1)
			return &ListSessionsResponse{
				Sessions:  []*SessionInfo{},
				Timestamp: time.Now().UnixNano(),
			}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	monitor.interval = 10 * time.Millisecond

	ctx := context.Background()
	if err := monitor.Start(ctx); err != nil {
		t.Fatalf("expected no error starting monitor, got %v", err)
	}

	if !monitor.running.Load() {
		t.Error("expected monitor to be running after Start")
	}

	// Wait until at least 2 ticks have run (deterministic, no fixed sleep).
	waitForHealthCondition(t, 5*time.Second, "expected at least 2 health checks", func() bool {
		return checkCount.Load() >= 2
	})

	if err := monitor.Stop(); err != nil {
		t.Fatalf("expected no error stopping monitor, got %v", err)
	}

	if monitor.running.Load() {
		t.Error("expected monitor to not be running after Stop")
	}
}

func TestAgentHealthMonitor_StartStop_AlreadyRunning(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	monitor.interval = 100 * time.Millisecond

	ctx := context.Background()
	if err := monitor.Start(ctx); err != nil {
		t.Fatalf("expected no error on first start, got %v", err)
	}
	defer monitor.Stop()

	// Second start should return error
	err := monitor.Start(ctx)
	if err == nil {
		t.Fatal("expected error on double start")
	}
	if !errors.Is(err, ErrHealthMonitorAlreadyRunning) {
		t.Fatalf("expected ErrHealthMonitorAlreadyRunning, got %v", err)
	}
}

func TestAgentHealthMonitor_Stop_NotRunning(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{}
	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})

	err := monitor.Stop()
	if err == nil {
		t.Fatal("expected error stopping non-running monitor")
	}
	if !errors.Is(err, ErrHealthMonitorNotRunning) {
		t.Fatalf("expected ErrHealthMonitorNotRunning, got %v", err)
	}
}

func TestAgentHealthMonitor_StartStop_ContextCancellation(t *testing.T) {
	t.Parallel()

	var checkCount atomic.Int64

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			checkCount.Add(1)
			return &ListSessionsResponse{}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	monitor.interval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	if err := monitor.Start(ctx); err != nil {
		t.Fatalf("expected no error starting monitor, got %v", err)
	}

	// Wait until it has ticked at least once.
	waitForHealthCondition(t, 5*time.Second, "expected monitor to tick before cancel", func() bool {
		return checkCount.Load() >= 1
	})

	// Cancel the context, which should stop the goroutine.
	cancel()

	// Wait for the goroutine to observe cancellation and clear running.
	waitForHealthCondition(t, 5*time.Second, "expected monitor to stop running after context cancellation", func() bool {
		return !monitor.running.Load()
	})
}

func TestAgentHealthMonitor_Restart(t *testing.T) {
	t.Parallel()

	svc := &healthMockAgentService{
		listSessionsFn: func(ctx context.Context, req *ListSessionsRequest) (*ListSessionsResponse, error) {
			return &ListSessionsResponse{}, nil
		},
	}

	monitor := NewAgentHealthMonitor(svc, &agentTestLogger{})
	monitor.interval = 10 * time.Millisecond

	ctx := context.Background()

	// Start and stop. running is set synchronously by Start, so Stop needs no
	// fixed delay; the monitor goroutine exits on the stop signal.
	if err := monitor.Start(ctx); err != nil {
		t.Fatalf("first start failed: %v", err)
	}
	if err := monitor.Stop(); err != nil {
		t.Fatalf("first stop failed: %v", err)
	}

	// Restart should succeed.
	if err := monitor.Start(ctx); err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if err := monitor.Stop(); err != nil {
		t.Fatalf("second stop failed: %v", err)
	}
}

// PromptSessionAsync mirrors the production contract: the turn is acknowledged
// immediately and its output would flow to the session event log.
func (m *healthMockAgentService) PromptSessionAsync(ctx context.Context, req *PromptSessionRequest) (*PromptTurnAck, error) {
	return &PromptTurnAck{
		SessionID: req.SessionID,
		TurnID:    "turn-test",
		Status:    TurnStatusAccepted,
		Sequence:  1,
	}, nil
}

// The ListPage methods answer the paged listings by running the real
// ApplyPage over what this double already returns, so a transport test
// exercises the shipped paging contract rather than a second copy of it.
func (m *healthMockAgentService) ListJobsPage(ctx context.Context, tenantID string, filter *JobFilter, page *Page) (*PageResult[*JobStatus], error) {
	jobs, err := m.ListJobs(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	return ApplyPage(jobs, page, JobPageSpec())
}

func (m *healthMockAgentService) ListTasksPage(ctx context.Context, tenantID string, filter *TaskFilter, page *Page) (*PageResult[*Task], error) {
	tasks, err := m.ListTasks(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	return ApplyPage(tasks, page, TaskPageSpec())
}

func (m *healthMockAgentService) ListFleetNodesPage(ctx context.Context, tenantID string, filter *fleetregistry.FleetNodeFilter, page *Page) (*PageResult[*fleetregistry.FleetNode], error) {
	agents, err := m.ListFleetNodes(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	return ApplyPage(agents, page, FleetNodePageSpec())
}

func (m *healthMockAgentService) ListWorkflowsPage(ctx context.Context, filter *WorkflowFilter, page *Page) (*PageResult[*WorkflowDefinition], error) {
	workflows, err := m.ListWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	return ApplyPage(workflows, page, WorkflowPageSpec())
}
