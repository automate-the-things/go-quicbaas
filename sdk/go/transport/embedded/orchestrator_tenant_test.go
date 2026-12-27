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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// An embedded caller that carries an identity but names no tenant acts for
// its identity's tenant, not for the platform: naming another tenant in an
// orchestrator request is refused, and naming its own tenant reaches the
// service bound to that tenant.
func TestEmbeddedOrchestrator_IdentityOnlyCallerStaysInItsTenant(t *testing.T) {
	// Both ways an in-process caller carries its tenant: the go-quicbaas
	// subject, and a bare go-qrdb identity (qrdbsdk.WithIdentity) that no
	// go-quicbaas key mirrors. Neither may act for another tenant.
	callers := []struct {
		name string
		ctx  func() context.Context
	}{
		{"subject", func() context.Context {
			return auth.SubjectIntoContext(context.Background(), interfaces.Subject{
				ID: "alice", Username: "alice", TenantID: "acme", Authenticated: true,
			})
		}},
		{"qrdb identity", func() context.Context {
			return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
				Subject: "alice", TenantID: "acme",
			})
		}},
	}
	methods := []struct {
		method string
		req    func(tenantID string) any
	}{
		{"CreateTask", func(id string) any { return &orchestratorSDK.CreateTaskRequest{TenantID: id} }},
		{"ListTasks", func(id string) any { return &orchestratorSDK.ListTasksRequest{TenantID: id} }},
		{"GetTask", func(id string) any { return &orchestratorSDK.GetTaskRequest{TenantID: id, TaskID: "t1"} }},
		{"DeleteTask", func(id string) any { return &orchestratorSDK.DeleteTaskRequest{TenantID: id, TaskID: "t1"} }},
		{"StartJob", func(id string) any { return &orchestratorSDK.StartJobRequest{TenantID: id} }},
		{"CancelJob", func(id string) any { return &orchestratorSDK.CancelJobRequest{TenantID: id, JobID: "j1"} }},
		{"GetSessionConversation", func(id string) any {
			return &orchestratorSDK.GetSessionConversationRequest{TenantID: id, SessionID: "s1"}
		}},
	}
	cases := []struct {
		name      string
		requested string
		want      string // the tenant on both keys; "" means refused
	}{
		{"another tenant refused", "other", ""},
		{"system tenant refused", tenantctx.SystemTenantID, ""},
		{"own tenant", "acme", "acme"},
		{"no tenant named", "", "acme"},
	}

	for _, caller := range callers {
		for _, m := range methods {
			for _, c := range cases {
				t.Run(caller.name+"/"+m.method+"/"+c.name, func(t *testing.T) {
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

					_, err = tr.Request(caller.ctx(), "quicbaas.Orchestrator", m.method, m.req(c.requested))
					if c.want == "" {
						require.Error(t, err, "an acme caller reached tenant %q", c.requested)
						var qbErr *sdkerrors.QBError
						require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
						assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
						var crossTenant *tenantctx.CrossTenantError
						assert.True(t, errors.As(err, &crossTenant), "want a cross-tenant refusal, got %v", err)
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
}

// An authenticated subject that carries no tenant is refused through
// Transport.Request whatever tenant it names, also when the transport has a
// default tenant: neither the default nor the in-process platform delegation
// stands in for the tenant its credential lacks, and the service is never
// reached.
func TestEmbeddedOrchestrator_TenantlessSubjectIsRefused(t *testing.T) {
	for _, defaultTenant := range []string{"", "acme"} {
		for _, requested := range []string{"", "acme", "other", tenantctx.SystemTenantID} {
			t.Run("default="+defaultTenant+"/requested="+requested, func(t *testing.T) {
				witness := &tenantWitnessAgentService{
					fakeAgentService: &fakeAgentService{},
					log:              orchestration.NewMemorySessionEventLog(),
				}
				opts := []Option{}
				if defaultTenant != "" {
					opts = append(opts, WithDefaultTenant(defaultTenant))
				}
				tr, err := New(&orchMock{
					mockQuicBaaS: &mockQuicBaaS{},
					agent:        witness,
					proj:         &fakeProjectService{},
					admin:        &fakeFleetAdminService{},
				}, opts...)
				require.NoError(t, err)

				ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
					ID: "ghost", Username: "ghost", Authenticated: true,
				})
				_, err = tr.Request(ctx, "quicbaas.Orchestrator", "ListTasks",
					&orchestratorSDK.ListTasksRequest{TenantID: requested})
				require.Error(t, err, "a tenantless subject reached tenant %q", requested)
				var qbErr *sdkerrors.QBError
				require.True(t, errors.As(err, &qbErr), "want a QBError, got %T: %v", err, err)
				assert.Equal(t, sdkerrors.CodeForbidden, qbErr.Code)
				assert.Empty(t, witness.seen, "a tenantless subject reached the service")
			})
		}
	}
}

// workflowTenantRecorder records the tenant every workflow registry call
// reaches the service with.
type workflowTenantRecorder struct {
	*fakeAgentService
	seen []string
}

func (w *workflowTenantRecorder) record(ctx context.Context) {
	w.seen = append(w.seen, orchestration.TenantFromContext(ctx))
}

func (w *workflowTenantRecorder) RegisterWorkflow(ctx context.Context, def *orchestration.WorkflowDefinition) error {
	w.record(ctx)
	return nil
}

func (w *workflowTenantRecorder) UpdateWorkflow(ctx context.Context, def *orchestration.WorkflowDefinition) error {
	w.record(ctx)
	return nil
}

func (w *workflowTenantRecorder) DeleteWorkflow(ctx context.Context, name string) error {
	w.record(ctx)
	return nil
}

func (w *workflowTenantRecorder) GetWorkflow(ctx context.Context, name string) (*orchestration.WorkflowDefinition, error) {
	w.record(ctx)
	return &orchestration.WorkflowDefinition{Name: name}, nil
}

// The workflow registry verbs resolve the request's tenant against the
// caller: an acme caller cannot register, change, read or delete another
// tenant's workflow, and one that names no tenant, or its own, reaches acme.
func TestEmbeddedOrchestrator_WorkflowRegistryStaysInTheCallersTenant(t *testing.T) {
	def := &orchestratorSDK.WorkflowDefinition{Name: "wf"}
	methods := []struct {
		method string
		req    func(tenantID string) any
	}{
		{"CreateWorkflow", func(id string) any { return &orchestratorSDK.CreateWorkflowRequest{TenantID: id, Definition: def} }},
		{"UpdateWorkflow", func(id string) any {
			return &orchestratorSDK.UpdateWorkflowRequest{TenantID: id, Name: "wf", Definition: def}
		}},
		{"GetWorkflow", func(id string) any { return &orchestratorSDK.GetWorkflowRequest{TenantID: id, Name: "wf"} }},
		{"DeleteWorkflow", func(id string) any { return &orchestratorSDK.DeleteWorkflowRequest{TenantID: id, Name: "wf"} }},
	}
	for _, m := range methods {
		for _, c := range []struct{ requested, want string }{
			{"other", ""}, {tenantctx.SystemTenantID, ""}, {"acme", "acme"}, {"", "acme"},
		} {
			t.Run(m.method+"/requested="+c.requested, func(t *testing.T) {
				rec := &workflowTenantRecorder{fakeAgentService: &fakeAgentService{}}
				tr, err := New(&orchMock{
					mockQuicBaaS: &mockQuicBaaS{},
					agent:        rec,
					proj:         &fakeProjectService{},
					admin:        &fakeFleetAdminService{},
				})
				require.NoError(t, err)
				ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
					ID: "alice", Username: "alice", TenantID: "acme", Authenticated: true,
				})
				_, err = tr.Request(ctx, "quicbaas.Orchestrator", m.method, m.req(c.requested))
				if c.want == "" {
					require.Error(t, err)
					var crossTenant *tenantctx.CrossTenantError
					assert.True(t, errors.As(err, &crossTenant), "want a cross-tenant refusal, got %v", err)
					assert.Empty(t, rec.seen, "a refused call reached the workflow registry")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, []string{c.want}, rec.seen)
			})
		}
	}
}
