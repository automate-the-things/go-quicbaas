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

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/appcredtest"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// iamRESTParityTenantScopedTools are the federation and gdpr tools that read a
// tenant_id argument: they must be in iamTenantScopedTools, or a tenant admin
// could name another tenant.
var iamRESTParityTenantScopedTools = []string{
	"quicbaas_iam_federation_createprovider",
	"quicbaas_iam_federation_getprovider",
	"quicbaas_iam_federation_listproviders",
	"quicbaas_iam_federation_updateprovider",
	"quicbaas_iam_federation_deleteprovider",
	"quicbaas_iam_federation_linkaccount",
	"quicbaas_iam_federation_getuserlinks",
	"quicbaas_iam_federation_unlinkaccount",
	"quicbaas_iam_gdpr_consent_grant",
	"quicbaas_iam_gdpr_consent_withdraw",
	"quicbaas_iam_gdpr_consent_get",
	"quicbaas_iam_gdpr_consent_list",
	"quicbaas_iam_gdpr_export_request",
	"quicbaas_iam_gdpr_deletion_request",
	"quicbaas_iam_policy_create",
	"quicbaas_iam_policy_get",
	"quicbaas_iam_policy_list",
	"quicbaas_iam_policy_update",
	"quicbaas_iam_policy_delete",
	"quicbaas_iam_policy_test",
	"quicbaas_iam_policy_validate",
}

// TestIAMRESTParityMCPPermissions pins the IAM federation, gdpr and policy
// tools to exactly the grant of their REST route
// (pkg/api/rest/routes_permissions_generated.go), by owner ruling. The gRPC
// twins are pinned in pkg/api/grpc/authz_iam_rest_parity_test.go.
func TestIAMRESTParityMCPPermissions(t *testing.T) {
	want := map[string]qrdbToolResource{
		"quicbaas_iam_federation_getprovider":    {"identity_providers", "read"},
		"quicbaas_iam_federation_listproviders":  {"identity_providers", "list"},
		"quicbaas_iam_federation_deleteprovider": {"identity_providers", "delete"},
		"quicbaas_iam_federation_linkaccount":    {"federation", "link"},
		"quicbaas_iam_federation_getuserlinks":   {"users", "read"},
		"quicbaas_iam_federation_unlinkaccount":  {"users", "update"},
		"quicbaas_iam_gdpr_consent_grant":        {"users", "update"},
		"quicbaas_iam_gdpr_consent_withdraw":     {"users", "update"},
		"quicbaas_iam_gdpr_consent_get":          {"users", "read"},
		"quicbaas_iam_gdpr_consent_list":         {"users", "read"},
		// quicbaas_iam_gdpr_export_request is a deliberate exception to REST
		// parity (POST .../gdpr/export takes users:read): the request
		// starts export generation in the background with no further check,
		// so it stays dead with export_generate (TestIAMRESTParityMCPStillDead).
		"quicbaas_iam_gdpr_deletion_request": {"users", "delete"},
		"quicbaas_iam_gdpr_export_status":    {"tenants", "read"},
		"quicbaas_iam_gdpr_deletion_cancel":  {"users", "delete"},
		"quicbaas_iam_gdpr_deletion_status":  {"users", "read"},
		"quicbaas_iam_app_register":          {"apps", "create"},
		"quicbaas_iam_app_get":               {"apps", "read"},
		"quicbaas_iam_app_list":              {"apps", "list"},
		"quicbaas_iam_app_update":            {"apps", "update"},
		"quicbaas_iam_app_delete":            {"apps", "delete"},
		"quicbaas_iam_policy_create":         {"iam_policies", "create"},
		"quicbaas_iam_policy_get":            {"iam_policies", "read"},
		"quicbaas_iam_policy_list":           {"iam_policies", "list"},
		"quicbaas_iam_policy_update":         {"iam_policies", "update"},
		"quicbaas_iam_policy_delete":         {"iam_policies", "delete"},
		"quicbaas_iam_policy_test":           {"iam_policies", "test"},
		"quicbaas_iam_policy_validate":       {"iam_policies", "test"},
	}

	for tool, expected := range want {
		got, ok := qrdbToolExactMapping[tool]
		if !ok {
			t.Errorf("tool %q has no permission mapping: the authz gate is default-deny, "+
				"so every call is refused", tool)
			continue
		}
		if got != expected {
			t.Errorf("tool %q is gated %v, but its REST route takes %v; "+
				"the grant must not depend on which transport carried the call",
				tool, got, expected)
		}
	}
}

// TestIAMRESTParityMCPAuthzmap pins the policy and identity-provider tools to
// the grant pkg/authzmap gives their REST route and gRPC method, so a tenant
// administrator who holds iam_policies:* and identity_providers:* is admitted on
// MCP as on REST and gRPC, and a change to the shared table reaches MCP too.
func TestIAMRESTParityMCPAuthzmap(t *testing.T) {
	for tool, op := range map[string]authzmap.Operation{
		"quicbaas_iam_federation_getprovider":    authzmap.ProviderRead,
		"quicbaas_iam_federation_listproviders":  authzmap.ProviderList,
		"quicbaas_iam_federation_deleteprovider": authzmap.ProviderDelete,
		"quicbaas_iam_app_register":              authzmap.AppCreate,
		"quicbaas_iam_app_get":                   authzmap.AppRead,
		"quicbaas_iam_app_list":                  authzmap.AppList,
		"quicbaas_iam_app_update":                authzmap.AppUpdate,
		"quicbaas_iam_app_delete":                authzmap.AppDelete,
		"quicbaas_iam_policy_create":             authzmap.PolicyCreate,
		"quicbaas_iam_policy_get":                authzmap.PolicyRead,
		"quicbaas_iam_policy_list":               authzmap.PolicyList,
		"quicbaas_iam_policy_update":             authzmap.PolicyUpdate,
		"quicbaas_iam_policy_delete":             authzmap.PolicyDelete,
		"quicbaas_iam_policy_test":               authzmap.PolicyTest,
		"quicbaas_iam_policy_validate":           authzmap.PolicyValidate,
	} {
		p, ok := authzmap.For(op)
		if !ok {
			t.Fatalf("authzmap has no permission for %s", op)
		}
		if got := qrdbToolExactMapping[tool]; got != (qrdbToolResource{p.Resource, p.Action}) {
			t.Errorf("tool %q is gated %v, but authzmap gives %s %s:%s", tool, got, op, p.Resource, p.Action)
		}
	}
}

// TestLinkAccountMCP_PermissionTable pins who may create an account link over
// MCP: the holder of federation:link alone, whether the target is the
// caller's own account or another. The tool's own permission is put to an
// authorizer that grants a fixed set, and an admitted call is executed.
func TestLinkAccountMCP_PermissionTable(t *testing.T) {
	const tool = "quicbaas_iam_federation_linkaccount"
	callers := []struct {
		name    string
		granted string
		allowed bool
	}{
		{"user", "users:read", false},
		{"user manager", "users:update", false},
		{"administrator", string(quicbaaspermission.FederationLink), true},
		{"tenants:create only", "tenants:create", false},
	}
	targets := map[string]string{"own account": "30001", "another account": "30002"}
	for _, caller := range callers {
		for target, userID := range targets {
			t.Run(caller.name+"/"+target, func(t *testing.T) {
				linked := 0
				reg := newFederationRegistry(t, &mockFederationManager{
					linkAccountFn: func(context.Context, uint64, string, string, string) error { linked++; return nil },
				})
				identity := &qrdbsdk.Identity{Subject: "30001", TenantID: "acme"}
				ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), "acme"), identity)

				resource, action, ok := getToolQRDBPermission(tool)
				require.True(t, ok, "the tool has no permission")
				authz := &grantAuthorizer{grants: map[string]bool{caller.granted: true}}
				err := authz.Authorize(ctx, identity, resource, action)
				if err == nil {
					_, err = reg.executeIAMTool(ctx, tool, map[string]interface{}{
						"tenant_id": "acme", "user_id": userID, "provider_id": "okta", "external_token": "tok",
					})
				}

				assert.Equal(t, []string{string(quicbaaspermission.FederationLink)}, authz.asked)
				if caller.allowed {
					require.NoError(t, err)
					assert.Equal(t, 1, linked, "the administrator's link reaches the manager")
					return
				}
				var denied *qrdbsdk.PermissionDeniedError
				require.ErrorAs(t, err, &denied)
				assert.Zero(t, linked, "a refused caller must not reach the manager")
			})
		}
	}
}

// TestIAMTransportParityMCPUserDeleteAndRotateSecret pins the user delete and
// app secret rotation tools to the grant their REST route and gRPC twin take
// (#2865): users:delete for user delete, and tenants:update for secret
// rotation, the self-scoped grant a tenant's Admin holds (a tenant-level grant
// is not in pkg/authzmap). The resolved permission and the served spec carry
// it.
func TestIAMTransportParityMCPUserDeleteAndRotateSecret(t *testing.T) {
	want := map[string]qrdbToolResource{
		// DELETE .../users/{user_id}; gRPC IAMService/DeleteUser.
		"quicbaas_iam_user_delete": {"users", "delete"},
		// POST .../apps/{client_id}/rotate-secret; gRPC RotateAppSecret.
		"quicbaas_iam_app_rotate_secret": {"tenants", "update"},
	}
	served := map[string]bool{}
	for _, spec := range ModuleTools() {
		expected, ok := want[spec.Name]
		if !ok {
			continue
		}
		served[spec.Name] = true
		if spec.Public || spec.Resource != expected.resource || spec.Action != expected.action {
			t.Errorf("served spec for %q is public=%v %s:%s, want %s:%s",
				spec.Name, spec.Public, spec.Resource, spec.Action, expected.resource, expected.action)
		}
	}
	for tool, expected := range want {
		resource, action, ok := getToolQRDBPermission(tool)
		if !ok || resource != expected.resource || action != expected.action {
			t.Errorf("tool %q resolves to %s:%s (ok=%v), want %s:%s; "+
				"the grant must not depend on which transport carried the call",
				tool, resource, action, ok, expected.resource, expected.action)
		}
		if IsPublicTool(tool) {
			t.Errorf("tool %q must not be public", tool)
		}
		if !served[tool] {
			t.Errorf("tool %q not enumerated by ModuleTools", tool)
		}
	}
}

// rotateSecretRoleServicer backs a REAL rbac.RBACAuthorizer with a fixed
// permission set (nil embed, only ResolvePermissions overridden).
type rotateSecretRoleServicer struct {
	role.RoleServicer
	granted []permission.Permission
}

func (r *rotateSecretRoleServicer) ResolvePermissions(context.Context, []string) ([]permission.Permission, error) {
	return r.granted, nil
}

// builtInAdminPermissions is what the built-in Admin role of tenantID holds.
func builtInAdminPermissions(t *testing.T, tenantID string) []permission.Permission {
	t.Helper()
	for _, r := range role.BuiltInRoles(tenantID) {
		if r.Name == qrdbsdk.RoleNameAdmin {
			return r.Permissions
		}
	}
	t.Fatalf("tenant %s has no built-in %s role", tenantID, qrdbsdk.RoleNameAdmin)
	return nil
}

// TestIAMAppRotateSecretMCPDecision asks go-qrdb's own authorizer about the
// rotation tool's permission (#2890): a tenant's Admin is admitted in its own
// tenant, a caller that holds only apps:update is refused, and a caller of
// another tenant is refused.
func TestIAMAppRotateSecretMCPDecision(t *testing.T) {
	const (
		ownTenant   = "acme"
		otherTenant = "globex"
	)
	resource, action, ok := getToolQRDBPermission("quicbaas_iam_app_rotate_secret")
	require.True(t, ok, "the rotation tool has no permission")

	decide := func(granted []permission.Permission, identityTenant, targetTenant string) error {
		authorizer := rbac.New(&rotateSecretRoleServicer{granted: granted})
		identity := &qrdbauth.Identity{Subject: "rotator", TenantID: identityTenant, Roles: []string{qrdbsdk.RoleNameAdmin}}
		ctx := tenant.WithTenantID(context.Background(), targetTenant)
		return authorizer.Authorize(ctx, identity, resource, action)
	}

	t.Run("tenant_admin_own_tenant_admitted", func(t *testing.T) {
		assert.NoError(t, decide(builtInAdminPermissions(t, ownTenant), ownTenant, ownTenant),
			"a tenant's Admin must rotate the secret of its own app (%s:%s)", resource, action)
	})
	t.Run("apps_update_only_refused", func(t *testing.T) {
		assert.Error(t, decide([]permission.Permission{permission.Permission("apps:update")}, ownTenant, ownTenant),
			"apps:update alone must not rotate a client secret")
	})
	t.Run("other_tenant_refused", func(t *testing.T) {
		err := decide(builtInAdminPermissions(t, ownTenant), ownTenant, otherTenant)
		require.Error(t, err, "a tenant's Admin naming another tenant must be refused")
		assert.Contains(t, err.Error(), "not in target tenant")
	})
}

// TestIAMTransportParityMCPAppUpdateTakesTenantsCreate pins who may replace
// the certificates a client logs in with through the app update tool. The tool
// is gated apps:update, as REST PUT .../apps/{client_id} and gRPC UpdateApp
// are, and a change of the client's credential also takes tenants:create: a
// caller that holds only apps:update and tenants:update is refused and the
// application stays as it was.
func TestIAMTransportParityMCPAppUpdateTakesTenantsCreate(t *testing.T) {
	const tool = "quicbaas_iam_app_update"
	for _, change := range appcredtest.Changes(t) {
		for role, allowed := range map[string]bool{appcredtest.AllowedRole: true, appcredtest.RefusedRole: false} {
			t.Run(change.Field+"/"+role, func(t *testing.T) {
				client := appcredtest.New(t)
				before := client.Stored(t)
				reg := newIAMTestRegistry(&mockIAMService{
					updateAppFunc: func(ctx context.Context, req *service.UpdateAppRequest) (*service.UpdateAppResponse, error) {
						updated, err := client.Apps.UpdateAppInTenant(ctx, appcredtest.Tenant, req.ClientID, req.Options())
						if err != nil {
							return nil, err
						}
						return &service.UpdateAppResponse{App: updated}, nil
					},
				})

				_, err := reg.executeIAMTool(appcredtest.Caller(context.Background(), role), tool, map[string]interface{}{
					"client_id": client.ClientID, change.Field: change.Value,
				})
				if allowed {
					require.NoError(t, err)
					assert.Equal(t, change.Value, change.Read(client.Stored(t)))
					return
				}
				var refused *iam.AppCredentialGrantError
				require.ErrorAs(t, err, &refused)
				assert.Equal(t, "tenants:create", refused.Permission)
				assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
				assert.Equal(t, before, client.Stored(t), "a refused update must not land")
			})
		}
	}
	for _, spec := range ModuleTools() {
		if spec.Name == tool && (spec.Public || spec.Resource != "apps" || spec.Action != "update") {
			t.Errorf("served spec for %q is public=%v %s:%s, want apps:update", tool, spec.Public, spec.Resource, spec.Action)
		}
	}
}

// TestIAMRESTParityMCPTenantScoped pins the cross-tenant guard on every
// mapped federation, gdpr and policy tool that reads tenant_id.
func TestIAMRESTParityMCPTenantScoped(t *testing.T) {
	for _, tool := range iamRESTParityTenantScopedTools {
		if _, ok := iamTenantScopedTools[tool]; !ok {
			t.Errorf("tool %q reads tenant_id but is not in iamTenantScopedTools: "+
				"a tenant admin could name another tenant", tool)
		}
	}
}

// TestIAMRESTParityMCPStillDead pins the login handshake, the provider create
// and update tools and the erasure tools as declared dead: unmapped, and not public.
func TestIAMRESTParityMCPStillDead(t *testing.T) {
	for _, tool := range []string{
		"quicbaas_iam_federation_beginlogin",
		"quicbaas_iam_federation_handlecallback",
		// Accept provider settings the REST provider routes never set.
		"quicbaas_iam_federation_createprovider",
		"quicbaas_iam_federation_updateprovider",
		"quicbaas_iam_gdpr_deletion_process",
		"quicbaas_iam_gdpr_export_generate",
		// Starts export generation in the background with no further check.
		"quicbaas_iam_gdpr_export_request",
	} {
		if _, ok := qrdbToolExactMapping[tool]; ok {
			t.Errorf("tool %q must carry no grant", tool)
		}
		if !isDeclaredUnmappedTool(tool) {
			t.Errorf("tool %q must stay declared dead", tool)
		}
		if publicTools[tool] {
			t.Errorf("tool %q must not be public", tool)
		}
	}
}

// TestIAMMCPExportRequestRefusedForTenantsCreate pins that the export-request
// tool carries no permission, neither exact nor by prefix, and is not public,
// so the default-deny gate refuses it even for a caller holding
// tenants:create, the grant the REST export route took before
// go-quicbaas#2945: the request would start export generation in the
// background with no further check.
func TestIAMMCPExportRequestRefusedForTenantsCreate(t *testing.T) {
	const tool = "quicbaas_iam_gdpr_export_request"
	if resource, action, ok := getToolQRDBPermission(tool); ok {
		t.Fatalf("tool %q resolves to %s:%s; a tenants:create caller could start export generation",
			tool, resource, action)
	}
	if IsPublicTool(tool) {
		t.Fatalf("tool %q must not be public", tool)
	}
	found := false
	for _, spec := range ModuleTools() {
		if spec.Name != tool {
			continue
		}
		found = true
		if spec.Public || spec.Resource != "" || spec.Action != "" {
			t.Errorf("served spec for %q must carry no permission and not be public (fail-closed), got public=%v %s:%s",
				tool, spec.Public, spec.Resource, spec.Action)
		}
	}
	if !found {
		t.Errorf("tool %q not enumerated by ModuleTools", tool)
	}
}
