//go:build mcp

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

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Generating backup codes and requesting a data export carry a tenant's
// secrets or data out of it: the system administrator may not run them in
// another tenant, on MCP as on REST (go-quicbaas#2945).

// TestMCPTenantDataOut_ToolsHoldNoTenantsCreate pins that neither tool is
// reachable through tenants:create, the operator's provisioning grant.
func TestMCPTenantDataOut_ToolsHoldNoTenantsCreate(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"quicbaas_mfa_backup_codes_generate", "quicbaas_iam_gdpr_export_request"} {
		resource, action, ok := getToolQRDBPermission(tool)
		if ok && resource == "tenants" {
			t.Errorf("tool %q resolves to %s:%s; the operator's grant must not reach it", tool, resource, action)
		}
		assert.False(t, IsPublicTool(tool), "tool %q must not be public", tool)
	}
}

// TestMCPGenerateBackupCodes_SystemCallerInAnotherTenantIsRefused: the system
// caller naming a tenant is refused with the typed cross-tenant error, and the
// tenant's own caller resolves to its tenant.
func TestMCPGenerateBackupCodes_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	t.Parallel()
	args := map[string]interface{}{"tenant_id": "acme", "user_id": "60001"}

	_, err := mfaTenant(tenantctx.WithSystem(context.Background()), args)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Equal(t, "acme", cross.TargetTenant)

	got, err := mfaTenant(tenantctx.WithTenant(context.Background(), "acme"), args)
	require.NoError(t, err)
	assert.Equal(t, "acme", got)
}

// TestMCPRequestExport_SystemCallerInAnotherTenantIsRefused: the export
// request's tenant_id is scoped before the GDPR manager; the system caller
// naming a tenant is refused and the tenant's own caller keeps its tenant.
func TestMCPRequestExport_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	t.Parallel()
	const tool = "quicbaas_iam_gdpr_export_request"
	args := map[string]interface{}{"tenant_id": "acme", "user_id": "71"}

	_, err := scopeIAMTenant(tenantctx.WithSystem(context.Background()), tool, args)
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	assert.Equal(t, "acme", cross.TargetTenant)

	scoped, err := scopeIAMTenant(tenantctx.WithTenant(context.Background(), "acme"), tool, args)
	require.NoError(t, err)
	assert.Equal(t, "acme", scoped["tenant_id"])
}
