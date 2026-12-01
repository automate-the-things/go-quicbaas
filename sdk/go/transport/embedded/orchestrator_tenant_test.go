package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		requested string
		want      string // the tenant on both keys; "" means refused
	}{
		{"another tenant refused", "beta", ""},
		{"system tenant refused", tenantctx.SystemTenantID, ""},
		{"own tenant", "acme", "acme"},
		{"no tenant named", "", "acme"},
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

				ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
					ID: "alice", Username: "alice", TenantID: "acme", Authenticated: true,
				})
				_, err = tr.Request(ctx, "quicbaas.Orchestrator", m.method, m.req(c.requested))
				if c.want == "" {
					require.Error(t, err, "an acme identity reached tenant %q", c.requested)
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
