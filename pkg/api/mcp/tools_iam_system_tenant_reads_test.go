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

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestIAMTools_SystemTenantReadsNoTenantData pins that the system principal
// reads no tenant's IAM data through the MCP IAM read tools: each naming
// another tenant is refused before the IAM service is reached.
func TestIAMTools_SystemTenantReadsNoTenantData(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{
		"quicbaas_iam_user_list",
		"quicbaas_iam_user_get",
		"quicbaas_iam_role_list",
		"quicbaas_iam_role_get",
		"quicbaas_iam_policy_list",
		"quicbaas_iam_policy_get",
		"quicbaas_iam_policy_test",
		"quicbaas_iam_app_list",
		"quicbaas_iam_audit_query",
		"quicbaas_iam_audit_get",
		"quicbaas_iam_federation_getprovider",
		"quicbaas_iam_federation_listproviders",
		"quicbaas_iam_federation_getuserlinks",
		"quicbaas_iam_gdpr_consent_get",
		"quicbaas_iam_gdpr_consent_list",
	} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			_, err := scopeIAMTenant(tenantctx.WithSystem(context.Background()), tool,
				map[string]interface{}{"tenant_id": "acme", "user_id": "1", "role_id": "r1", "name": "p1"})

			var cross *tenantctx.CrossTenantError
			require.ErrorAs(t, err, &cross)
		})
	}
}
