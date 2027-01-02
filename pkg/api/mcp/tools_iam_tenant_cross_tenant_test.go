//go:build mcp

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// reachedTenantService records whether a tenant get, update or delete reached
// the IAM service.
func reachedTenantService(reached *bool) *mockIAMService {
	return &mockIAMService{
		getTenantFunc: func(_ context.Context, req *service.GetTenantRequest) (*service.GetTenantResponse, error) {
			*reached = true
			return &service.GetTenantResponse{}, nil
		},
		updateTenantFunc: func(context.Context, string, iam.UpdateTenantOptions) (*iam.Tenant, error) {
			*reached = true
			return &iam.Tenant{}, nil
		},
		deleteTenantFunc: func(_ context.Context, req *service.DeleteTenantRequest) (*service.DeleteTenantResponse, error) {
			*reached = true
			return &service.DeleteTenantResponse{Deleted: true}, nil
		},
	}
}

var tenantByIDTools = []struct {
	tool string
	args map[string]interface{}
}{
	{"quicbaas_iam_tenant_get", map[string]interface{}{}},
	{"quicbaas_iam_tenant_update", map[string]interface{}{"name": "Renamed"}},
	{"quicbaas_iam_tenant_delete", map[string]interface{}{}},
}

func tenantToolArgs(base map[string]interface{}, id string) map[string]interface{} {
	args := map[string]interface{}{"id": id}
	for k, v := range base {
		args[k] = v
	}
	return args
}

func TestIAMTools_CrossTenant_TenantByIDNamesOnlyTheCallersTenant(t *testing.T) {
	t.Parallel()
	for _, tc := range tenantByIDTools {
		t.Run(tc.tool+"/another tenant is refused", func(t *testing.T) {
			reached := false
			reg := newIAMTestRegistry(reachedTenantService(&reached))

			_, err := reg.executeIAMTool(tenantctx.WithTenant(context.Background(), "acme"), tc.tool,
				tenantToolArgs(tc.args, "globex"))

			var cross *tenantctx.CrossTenantError
			require.ErrorAs(t, err, &cross)
			assert.Equal(t, "acme", cross.CallerTenant)
			assert.Equal(t, "globex", cross.TargetTenant)
			assert.False(t, reached)
		})

		t.Run(tc.tool+"/the caller's own tenant passes", func(t *testing.T) {
			reached := false
			reg := newIAMTestRegistry(reachedTenantService(&reached))

			_, err := reg.executeIAMTool(tenantctx.WithTenant(context.Background(), "acme"), tc.tool,
				tenantToolArgs(tc.args, "acme"))

			require.NoError(t, err)
			assert.True(t, reached)
		})

		t.Run(tc.tool+"/a system caller names any tenant", func(t *testing.T) {
			reached := false
			reg := newIAMTestRegistry(reachedTenantService(&reached))

			_, err := reg.executeIAMTool(tenantctx.WithSystem(context.Background()), tc.tool,
				tenantToolArgs(tc.args, "globex"))

			require.NoError(t, err)
			assert.True(t, reached)
		})
	}
}
