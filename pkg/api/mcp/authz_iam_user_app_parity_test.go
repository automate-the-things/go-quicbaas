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

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// iamUserAppParityGrants is the grant of each tool whose REST route and gRPC
// twin take the stricter grant (#2865): user delete takes tenants:delete
// (DELETE .../users/{user_id}, IAMService and QRDBService DeleteUser), and
// app secret rotation takes tenants:create (POST
// .../apps/{client_id}/rotate-secret, IAMService RotateAppSecret). The gRPC
// side is pinned in pkg/api/grpc/authz_iam_rest_parity_test.go.
var iamUserAppParityGrants = map[string]qrdbToolResource{
	"quicbaas_iam_user_delete":       {"tenants", "delete"},
	"quicbaas_iam_app_rotate_secret": {"tenants", "create"},
}

func TestIAMUserAppParityMCPPermissions(t *testing.T) {
	for tool, want := range iamUserAppParityGrants {
		resource, action, ok := getToolQRDBPermission(tool)
		require.True(t, ok, "tool %q has no permission mapping", tool)
		assert.Equal(t, want, qrdbToolResource{resource, action},
			"tool %q must take the grant its REST route and gRPC twin take", tool)
	}
}

// authorizeToolInTenant runs go-qrdb's real RBAC authorizer for tool's route
// permission against a tenant-a principal holding only granted.
func authorizeToolInTenant(t *testing.T, tool string, granted permission.Permission) error {
	t.Helper()
	quicbaaspermission.Register()
	resource, action, ok := getToolQRDBPermission(tool)
	require.True(t, ok, "tool %q has no route permission", tool)

	authorizer := rbac.New(&secretsVaultRoleServicer{granted: granted})
	identity := &qrdbauth.Identity{Subject: "iam-caller", TenantID: "tenant-a", Roles: []string{"admin"}}
	ctx := tenant.WithTenantID(context.Background(), "tenant-a")
	return authorizer.Authorize(ctx, identity, resource, action)
}

// TestIAMUserDeleteMCPRefusedForUsersDelete pins that users:delete, the
// grant MCP used to take, no longer passes the route, while tenants:delete
// does in the caller's own tenant.
func TestIAMUserDeleteMCPRefusedForUsersDelete(t *testing.T) {
	assert.Error(t, authorizeToolInTenant(t, "quicbaas_iam_user_delete", "users:delete"))
	assert.NoError(t, authorizeToolInTenant(t, "quicbaas_iam_user_delete", "tenants:delete"))
}

// TestIAMAppRotateSecretMCPRefusedForTenantsUpdate pins that a tenant Admin,
// who holds tenants:update but not the cross-tenant tenants:create, is
// refused secret rotation on MCP as on REST and gRPC.
func TestIAMAppRotateSecretMCPRefusedForTenantsUpdate(t *testing.T) {
	assert.Error(t, authorizeToolInTenant(t, "quicbaas_iam_app_rotate_secret", "tenants:update"))
}
