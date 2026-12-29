//go:build mcp

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestExecuteIAMPolicyTest_SubjectTenantConfined checks that a policy test
// answers only for a subject of the caller's tenant: a foreign tenant in the
// subject's tenant_id or in its legacy tenant field is refused before
// evaluation, and an empty or own tenant evaluates as the caller's tenant.
func TestExecuteIAMPolicyTest_SubjectTenantConfined(t *testing.T) {
	policy := map[string]interface{}{
		"name":    "p1",
		"version": "2024-01-01",
		"statements": []interface{}{map[string]interface{}{
			"effect": "allow", "actions": []interface{}{"read"}, "resources": []interface{}{"data"},
		}},
	}
	cases := []struct {
		name       string
		subject    map[string]interface{}
		wantRefuse bool
	}{
		{"foreign tenant_id", map[string]interface{}{"id": "u1", "tenant_id": "t2"}, true},
		{"foreign legacy tenant", map[string]interface{}{"id": "u1", "tenant_id": "t1", "tenant": "t2"}, true},
		{"foreign legacy tenant alone", map[string]interface{}{"id": "u1", "tenant": "t2"}, true},
		{"own tenant", map[string]interface{}{"id": "u1", "tenant_id": "t1", "tenant": "t1"}, false},
		{"no tenant", map[string]interface{}{"id": "u1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var evaluated *service.TestPolicyRequest
			reg := newIAMTestRegistry(&mockIAMService{
				testPolicyFunc: func(_ context.Context, req *service.TestPolicyRequest) (*service.TestPolicyResponse, error) {
					evaluated = req
					return &service.TestPolicyResponse{}, nil
				},
			})
			ctx := tenantctx.WithTenant(context.Background(), "t1")
			_, err := reg.executeIAMPolicyTest(ctx, map[string]interface{}{
				"tenant_id": "t1",
				"policy":    policy,
				"check":     map[string]interface{}{"subject": tc.subject, "action": "read", "resource": "data"},
			})
			if tc.wantRefuse {
				require.Error(t, err)
				var cross *tenantctx.CrossTenantError
				assert.ErrorAs(t, err, &cross)
				assert.Nil(t, evaluated, "a refused subject is never evaluated")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, evaluated)
			assert.Equal(t, "t1", evaluated.Check.Subject.TenantID)
			assert.Equal(t, "t1", evaluated.Check.Subject.Tenant)
		})
	}
}
