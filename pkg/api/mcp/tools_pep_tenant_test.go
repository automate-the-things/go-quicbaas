//go:build mcp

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

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// recordingPEPAuthorizer allows every decision and records each subject it
// is asked about, so a test can tell whether a check reached the engine and
// in which tenant.
type recordingPEPAuthorizer struct{ subjects []iam.Subject }

func (a *recordingPEPAuthorizer) Authorize(_ context.Context, subject *iam.Subject, _, _ string) error {
	a.subjects = append(a.subjects, *subject)
	return nil
}

func newRecordingPEPRegistry(t *testing.T) (*ToolRegistry, *recordingPEPAuthorizer) {
	t.Helper()
	authz := &recordingPEPAuthorizer{}
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        iam.NewMemoryStorage(),
		RBACAuthorizer: authz,
	})
	return &ToolRegistry{service: &pepMockService{engine: engine}, logger: newTestLogger(t)}, authz
}

func pepCheckArgs(tenantID string) map[string]interface{} {
	args := map[string]interface{}{
		"principal": "user-1", "action": "read", "resource": "docs",
	}
	if tenantID != "" {
		args["tenant_id"] = tenantID
	}
	return args
}

// pepTool runs one of the two PEP tools. For the batch tool the caller's own
// tenant check comes first and the named one second, with stop_on_deny off.
type pepTool struct {
	name string
	run  func(r *ToolRegistry, ctx context.Context, own, named string) (interface{}, error)
}

var pepTools = []pepTool{
	{name: "single", run: func(r *ToolRegistry, ctx context.Context, _, named string) (interface{}, error) {
		args := pepCheckArgs(named)
		if named == "" {
			args["tenant_id"] = "acme"
		}
		return r.executePEPCheck(ctx, args)
	}},
	{name: "batch", run: func(r *ToolRegistry, ctx context.Context, own, named string) (interface{}, error) {
		return r.executePEPCheckBatch(ctx, map[string]interface{}{
			"checks":       []interface{}{pepCheckArgs(own), pepCheckArgs(named)},
			"stop_on_deny": false,
		})
	}},
}

func TestPEPCheckTools_RefuseAnotherTenant(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")
	system := tenantctx.WithSystem(context.Background())
	tests := []struct {
		name  string
		ctx   context.Context
		own   string
		named string
	}{
		{name: "tenant caller names another tenant", ctx: acme, own: "acme", named: "globex"},
		{name: "tenant caller names the system tenant", ctx: acme, own: "acme", named: iam.SystemTenantID},
		{name: "system caller names a tenant", ctx: system, own: iam.SystemTenantID, named: "acme"},
	}
	for _, tool := range pepTools {
		for _, tc := range tests {
			t.Run(tool.name+"/"+tc.name, func(t *testing.T) {
				reg, authz := newRecordingPEPRegistry(t)
				result, err := tool.run(reg, tc.ctx, tc.own, tc.named)
				require.Error(t, err)
				assert.Nil(t, result)
				var cross *tenantctx.CrossTenantError
				require.True(t, errors.As(err, &cross), "want a CrossTenantError, got %v", err)
				assert.Equal(t, tc.named, cross.TargetTenant)
				assert.Empty(t, authz.subjects, "no check may reach the engine")
			})
		}
		t.Run(tool.name+"/no tenant bound", func(t *testing.T) {
			reg, authz := newRecordingPEPRegistry(t)
			result, err := tool.run(reg, context.Background(), "acme", "acme")
			require.Error(t, err)
			assert.Nil(t, result)
			var missing *tenantctx.MissingTenantError
			require.True(t, errors.As(err, &missing), "want a MissingTenantError, got %v", err)
			assert.Empty(t, authz.subjects, "no check may reach the engine")
		})
	}
}

func TestPEPCheckTools_AnswerForTheCallersTenant(t *testing.T) {
	acme := tenantctx.WithTenant(context.Background(), "acme")

	t.Run("single names the caller's tenant", func(t *testing.T) {
		reg, authz := newRecordingPEPRegistry(t)
		result, err := reg.executePEPCheck(acme, pepCheckArgs("acme"))
		require.NoError(t, err)
		resultMap, ok := result.(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, true, resultMap["allowed"])
		require.Len(t, authz.subjects, 1)
		assert.Equal(t, "acme", authz.subjects[0].TenantID)
	})

	t.Run("batch names the caller's tenant or none", func(t *testing.T) {
		reg, authz := newRecordingPEPRegistry(t)
		result, err := reg.executePEPCheckBatch(acme, map[string]interface{}{
			"checks": []interface{}{pepCheckArgs("acme"), pepCheckArgs("")},
		})
		require.NoError(t, err)
		resultMap, ok := result.(map[string]interface{})
		require.True(t, ok)
		assert.Equal(t, float64(2), resultMap["count"])
		results, ok := resultMap["results"].([]interface{})
		require.True(t, ok)
		for _, res := range results {
			item, ok := res.(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, true, item["allowed"])
		}
		require.Len(t, authz.subjects, 2)
		for _, subject := range authz.subjects {
			assert.Equal(t, "acme", subject.TenantID)
		}
	})

	system := tenantctx.WithSystem(context.Background())
	for _, tool := range pepTools {
		t.Run(tool.name+" system caller names the system tenant", func(t *testing.T) {
			reg, authz := newRecordingPEPRegistry(t)
			result, err := tool.run(reg, system, iam.SystemTenantID, iam.SystemTenantID)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.NotEmpty(t, authz.subjects)
			for _, subject := range authz.subjects {
				assert.Equal(t, iam.SystemTenantID, subject.TenantID)
			}
		})
	}
}
