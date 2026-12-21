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

package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// tenantWitnessAgentService records the tenant each orchestration service call
// finds in its context, then delegates to the plain fake.
type tenantWitnessAgentService struct {
	*fakeAgentService

	log  orchestration.SessionEventLog
	seen []string
	// seenStorage records the tenantctx binding, the key the tenant-routed
	// store reads first (pkg/server/tenant_kvstore.go tenantFromAnyContext).
	// That store is unexported in another module, so this key is the
	// observable proof of which store a call lands on.
	seenStorage []string
}

func (w *tenantWitnessAgentService) witness(ctx context.Context) {
	w.seen = append(w.seen, orchestration.TenantFromContext(ctx))
	storage, _ := tenantctx.Lookup(ctx)
	w.seenStorage = append(w.seenStorage, storage)
}

func (w *tenantWitnessAgentService) CreateTask(ctx context.Context, req *orchestration.CreateTaskRequest) (*orchestration.Task, error) {
	w.witness(ctx)
	return w.fakeAgentService.CreateTask(ctx, req)
}

func (w *tenantWitnessAgentService) GetTask(ctx context.Context, tenantID, taskID string) (*orchestration.Task, error) {
	w.witness(ctx)
	return w.fakeAgentService.GetTask(ctx, tenantID, taskID)
}

func (w *tenantWitnessAgentService) ListTasksPage(ctx context.Context, tenantID string, filter *orchestration.TaskFilter, page *orchestration.Page) (*orchestration.PageResult[*orchestration.Task], error) {
	w.witness(ctx)
	return w.fakeAgentService.ListTasksPage(ctx, tenantID, filter, page)
}

func (w *tenantWitnessAgentService) ClaimTask(ctx context.Context, tenantID, taskID, agentID string) error {
	w.witness(ctx)
	return w.fakeAgentService.ClaimTask(ctx, tenantID, taskID, agentID)
}

func (w *tenantWitnessAgentService) BlockTask(ctx context.Context, tenantID, taskID string, kind orchestration.TaskBlockKind, reason string) error {
	w.witness(ctx)
	return w.fakeAgentService.BlockTask(ctx, tenantID, taskID, kind, reason)
}

func (w *tenantWitnessAgentService) ReadmitTask(ctx context.Context, tenantID, taskID string) error {
	w.witness(ctx)
	return w.fakeAgentService.ReadmitTask(ctx, tenantID, taskID)
}

func (w *tenantWitnessAgentService) DeleteTask(ctx context.Context, tenantID, taskID string) error {
	w.witness(ctx)
	return w.fakeAgentService.DeleteTask(ctx, tenantID, taskID)
}

func (w *tenantWitnessAgentService) CompleteTask(ctx context.Context, tenantID, taskID string, result *orchestration.TaskResult) error {
	w.witness(ctx)
	return w.fakeAgentService.CompleteTask(ctx, tenantID, taskID, result)
}

func (w *tenantWitnessAgentService) SubmitTaskArtifacts(ctx context.Context, tenantID, taskID string, artifacts []orchestration.Artifact) error {
	w.witness(ctx)
	return w.fakeAgentService.SubmitTaskArtifacts(ctx, tenantID, taskID, artifacts)
}

func (w *tenantWitnessAgentService) GetTaskArtifact(ctx context.Context, tenantID, taskID, name string) (*orchestration.Artifact, error) {
	w.witness(ctx)
	return w.fakeAgentService.GetTaskArtifact(ctx, tenantID, taskID, name)
}

func (w *tenantWitnessAgentService) ListTaskArtifacts(ctx context.Context, tenantID, taskID string) ([]orchestration.Artifact, error) {
	w.witness(ctx)
	return w.fakeAgentService.ListTaskArtifacts(ctx, tenantID, taskID)
}

func (w *tenantWitnessAgentService) StartJob(ctx context.Context, req *orchestration.StartJobRequest) (*orchestration.StartJobResponse, error) {
	w.witness(ctx)
	return w.fakeAgentService.StartJob(ctx, req)
}

func (w *tenantWitnessAgentService) GetJobStatus(ctx context.Context, tenantID, jobID string) (*orchestration.JobStatus, error) {
	w.witness(ctx)
	return w.fakeAgentService.GetJobStatus(ctx, tenantID, jobID)
}

func (w *tenantWitnessAgentService) ListJobsPage(ctx context.Context, tenantID string, filter *orchestration.JobFilter, page *orchestration.Page) (*orchestration.PageResult[*orchestration.JobStatus], error) {
	w.witness(ctx)
	return w.fakeAgentService.ListJobsPage(ctx, tenantID, filter, page)
}

func (w *tenantWitnessAgentService) CancelJob(ctx context.Context, tenantID, jobID string) error {
	w.witness(ctx)
	return w.fakeAgentService.CancelJob(ctx, tenantID, jobID)
}

// SessionEventLog satisfies orchestration.SessionLogAccessor, which
// GetSessionConversation needs; the returned log records the tenant too.
func (w *tenantWitnessAgentService) SessionEventLog() orchestration.SessionEventLog {
	return &tenantWitnessLog{SessionEventLog: w.log, owner: w}
}

// tenantWitnessLog records the tenant in the context of each GetMeta and
// delegates to the wrapped log.
type tenantWitnessLog struct {
	orchestration.SessionEventLog

	owner *tenantWitnessAgentService
}

func (l *tenantWitnessLog) GetMeta(ctx context.Context, tenantID, sessionID string) (*orchestration.SessionMeta, error) {
	l.owner.witness(ctx)
	return l.SessionEventLog.GetMeta(ctx, tenantID, sessionID)
}

// TestEmbeddedOrchestrator_StampsTheTenantIntoTheContext proves every embedded
// orchestrator handler whose request carries a tenant reaches the orchestration
// service with that tenant in the context. The SDK client hands in a bare
// context, and the tenant-routed KV resolves its backend from the context, so a
// handler that passes the bare context reads and writes the wrong store.
//
// AttentionList and AttentionResolve stamp the tenant the same way but have no
// row: they reach the concrete *service.SDLCService, which the mock returns nil.
func TestEmbeddedOrchestrator_StampsTheTenantIntoTheContext(t *testing.T) {
	const tenantID = "acme"

	rows := []struct {
		method string
		req    any
	}{
		{"GetSessionConversation", &orchestratorSDK.GetSessionConversationRequest{TenantID: tenantID, SessionID: "s1"}},
		{"CreateTask", &orchestratorSDK.CreateTaskRequest{TenantID: tenantID}},
		{"GetTask", &orchestratorSDK.GetTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"ListTasks", &orchestratorSDK.ListTasksRequest{TenantID: tenantID}},
		{"ClaimTask", &orchestratorSDK.ClaimTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"BlockTask", &orchestratorSDK.BlockTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"ReadmitTask", &orchestratorSDK.ReadmitTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"DeleteTask", &orchestratorSDK.DeleteTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"CompleteTask", &orchestratorSDK.CompleteTaskRequest{TenantID: tenantID, TaskID: "t1"}},
		{"SubmitTaskArtifacts", &orchestratorSDK.SubmitTaskArtifactsRequest{TenantID: tenantID, TaskID: "t1"}},
		{"GetTaskArtifact", &orchestratorSDK.GetTaskArtifactRequest{TenantID: tenantID, TaskID: "t1", Name: "a1"}},
		{"ListTaskArtifacts", &orchestratorSDK.ListTaskArtifactsRequest{TenantID: tenantID, TaskID: "t1"}},
		{"StartJob", &orchestratorSDK.StartJobRequest{TenantID: tenantID}},
		{"GetJobStatus", &orchestratorSDK.GetJobStatusRequest{TenantID: tenantID, JobID: "j1"}},
		{"ListJobs", &orchestratorSDK.ListJobsRequest{TenantID: tenantID}},
		{"CancelJob", &orchestratorSDK.CancelJobRequest{TenantID: tenantID, JobID: "j1"}},
	}

	for _, row := range rows {
		t.Run(row.method, func(t *testing.T) {
			witness := &tenantWitnessAgentService{
				fakeAgentService: &fakeAgentService{},
				log:              orchestration.NewMemorySessionEventLog(),
			}
			tr, err := New(&orchMock{
				mockQuicBaaS: &mockQuicBaaS{},
				agent:        witness,
				proj:         &fakeProjectService{},
				admin:        &fakeFleetAdminService{},
			})
			require.NoError(t, err)

			// A BARE context, which is what the SDK client actually hands in.
			_, err = tr.Request(context.Background(), "quicbaas.Orchestrator", row.method, row.req)
			require.NoError(t, err)

			require.NotEmpty(t, witness.seen, "the service was never called")
			for i, got := range witness.seen {
				assert.Equal(t, tenantID, got,
					"%s call %d reached the service with tenant %q in context, want %q: a tenant-routed "+
						"store resolves the backend from the context, so this call lands on the wrong store",
					row.method, i, got, tenantID)
			}
			// tenantctx is the key tenantFromAnyContext reads first: a call
			// that binds only the orchestration key passes the service guard
			// but writes into the system store.
			for i, got := range witness.seenStorage {
				assert.Equal(t, tenantID, got,
					"%s call %d reached the service with storage tenant %q, want %q",
					row.method, i, got, tenantID)
			}
		})
	}
}

func TestEmbeddedOrchestrator_BindsTheStorageTenant(t *testing.T) {
	methods := []struct {
		method string
		req    func(tenantID string) any
	}{
		{"CreateTask", func(id string) any { return &orchestratorSDK.CreateTaskRequest{TenantID: id} }},
		{"ListTasks", func(id string) any { return &orchestratorSDK.ListTasksRequest{TenantID: id} }},
		{"CancelJob", func(id string) any { return &orchestratorSDK.CancelJobRequest{TenantID: id, JobID: "j1"} }},
	}
	cases := []struct {
		name      string
		ctx       context.Context
		requested string
		want      string // the tenant on both keys; "" means refused
	}{
		{"transport tenant", transport.ContextWithTenant(context.Background(), "acme"), "", "acme"},
		{"cross-tenant refused", tenantctx.WithTenant(context.Background(), "beta"), "acme", ""},
		{"bare context is system", context.Background(), "", tenantctx.SystemTenantID},
	}

	for _, m := range methods {
		for _, c := range cases {
			t.Run(m.method+"/"+c.name, func(t *testing.T) {
				witness := &tenantWitnessAgentService{
					fakeAgentService: &fakeAgentService{},
					log:              orchestration.NewMemorySessionEventLog(),
				}
				tr, err := New(&orchMock{
					mockQuicBaaS: &mockQuicBaaS{},
					agent:        witness,
					proj:         &fakeProjectService{},
					admin:        &fakeFleetAdminService{},
				})
				require.NoError(t, err)

				_, err = tr.Request(c.ctx, "quicbaas.Orchestrator", m.method, m.req(c.requested))
				if c.want == "" {
					require.Error(t, err)
					var qbErr *sdkerrors.QBError
					require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
					assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
					assert.Empty(t, witness.seen, "a refused cross-tenant call reached the service")
					return
				}
				require.NoError(t, err)
				require.NotEmpty(t, witness.seen, "the service was never called")
				for i := range witness.seen {
					assert.Equal(t, c.want, witness.seen[i], "orchestration tenant, call %d", i)
					assert.Equal(t, c.want, witness.seenStorage[i], "storage tenant, call %d", i)
				}
			})
		}
	}
}


func (w *tenantWitnessAgentService) ListWorkflowsPage(ctx context.Context, filter *orchestration.WorkflowFilter, page *orchestration.Page) (*orchestration.PageResult[*orchestration.WorkflowDefinition], error) {
	w.witness(ctx)
	return w.fakeAgentService.ListWorkflowsPage(ctx, filter, page)
}

// ListWorkflows applies the caller-tenant check Get and Update apply: a caller
// naming another tenant is refused before the registry is read, so no other
// tenant's workflows, or the projects they name, are listed.
func TestEmbeddedOrchestrator_ListWorkflowsChecksTheCallerTenant(t *testing.T) {
	cases := []struct {
		name      string
		ctx       context.Context
		requested string
		want      string // "" means refused
	}{
		{"own tenant", tenantctx.WithTenant(context.Background(), "acme"), "acme", "acme"},
		{"transport tenant", transport.ContextWithTenant(context.Background(), "acme"), "", "acme"},
		{"cross-tenant refused", tenantctx.WithTenant(context.Background(), "beta"), "acme", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			witness := &tenantWitnessAgentService{
				fakeAgentService: &fakeAgentService{},
				log:              orchestration.NewMemorySessionEventLog(),
			}
			tr, err := New(&orchMock{
				mockQuicBaaS: &mockQuicBaaS{},
				agent:        witness,
				proj:         &fakeProjectService{},
				admin:        &fakeFleetAdminService{},
			})
			require.NoError(t, err)

			_, err = tr.Request(c.ctx, "quicbaas.Orchestrator", "ListWorkflows",
				&orchestratorSDK.ListWorkflowsRequest{TenantID: c.requested})
			if c.want == "" {
				require.Error(t, err)
				var qbErr *sdkerrors.QBError
				require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
				assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
				assert.Empty(t, witness.seen, "a refused cross-tenant list reached the registry")
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, witness.seen, "the registry was never read")
			for i := range witness.seen {
				assert.Equal(t, c.want, witness.seen[i], "orchestration tenant, call %d", i)
				assert.Equal(t, c.want, witness.seenStorage[i], "storage tenant, call %d", i)
			}
		})
	}
}

// TestOrchestratorTenantContext_OnlyNoBindingIsSystem pins that only a context
// with no tenant bound at all acts as the system caller: any other
// tenant-resolution error is returned, never turned into the platform caller
// that may name any tenant.
func TestOrchestratorTenantContext_OnlyNoBindingIsSystem(t *testing.T) {
	const op = "orchestrator.test"
	swapResolver := func(t *testing.T, fn func(context.Context, string) (string, error)) {
		t.Helper()
		orig := orchestratorCallerTenant
		orchestratorCallerTenant = fn
		t.Cleanup(func() { orchestratorCallerTenant = orig })
	}

	t.Run("a resolver error with a binding present is returned", func(t *testing.T) {
		swapResolver(t, func(ctx context.Context, op string) (string, error) {
			return "", &pkgerrors.QBError{Code: pkgerrors.ErrForbidden, Op: op,
				Err: &tenantctx.CrossTenantError{Operation: op, CallerTenant: "beta", TargetTenant: "acme"}}
		})
		ctx := tenantctx.WithTenant(context.Background(), "beta")
		got, err := orchestratorTenantContext(ctx, op, "acme")
		require.Error(t, err)
		var cross *tenantctx.CrossTenantError
		assert.True(t, errors.As(err, &cross), "want a CrossTenantError, got %T: %v", err, err)
		bound, ok := tenantctx.Lookup(got)
		assert.True(t, ok)
		assert.Equal(t, "beta", bound, "no system or acme binding may be made")
		assert.NotEqual(t, "acme", orchestration.TenantFromContext(got))
		assert.NotEqual(t, tenantctx.SystemTenantID, orchestration.TenantFromContext(got))
	})

	t.Run("a resolver error that is not a missing tenant is returned", func(t *testing.T) {
		failure := errors.New("resolver failed")
		swapResolver(t, func(context.Context, string) (string, error) { return "", failure })
		got, err := orchestratorTenantContext(context.Background(), op, "acme")
		require.ErrorIs(t, err, failure)
		_, ok := tenantctx.Lookup(got)
		assert.False(t, ok, "no binding may be made")
	})

	t.Run("a bare context is the system caller", func(t *testing.T) {
		got, err := orchestratorTenantContext(context.Background(), op, "acme")
		require.NoError(t, err)
		bound, ok := tenantctx.Lookup(got)
		require.True(t, ok)
		assert.Equal(t, "acme", bound)
		assert.Equal(t, "acme", orchestration.TenantFromContext(got))
	})

	t.Run("a bound context keeps its tenant", func(t *testing.T) {
		got, err := orchestratorTenantContext(tenantctx.WithTenant(context.Background(), "beta"), op, "")
		require.NoError(t, err)
		bound, ok := tenantctx.Lookup(got)
		require.True(t, ok)
		assert.Equal(t, "beta", bound)
		assert.Equal(t, "beta", orchestration.TenantFromContext(got))
	})
}
