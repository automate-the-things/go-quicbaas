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
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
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
		"quicbaas_iam_federation_getprovider":    {"tenants", "read"},
		"quicbaas_iam_federation_listproviders":  {"tenants", "read"},
		"quicbaas_iam_federation_deleteprovider": {"tenants", "delete"},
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
		// GET .../gdpr/export/{export_id}; the tool's handler also asks
		// tenants:read (TestExecuteIAMGDPRExportStatus_NeedsTenantsRead).
		"quicbaas_iam_gdpr_export_status":   {"users", "read"},
		"quicbaas_iam_gdpr_deletion_cancel": {"users", "delete"},
		"quicbaas_iam_gdpr_deletion_status": {"users", "read"},
		"quicbaas_iam_policy_create":        {"tenants", "create"},
		"quicbaas_iam_policy_get":           {"tenants", "read"},
		"quicbaas_iam_policy_list":          {"tenants", "read"},
		"quicbaas_iam_policy_update":        {"tenants", "create"},
		"quicbaas_iam_policy_delete":        {"tenants", "delete"},
		"quicbaas_iam_policy_test":          {"tenants", "create"},
		"quicbaas_iam_policy_validate":      {"tenants", "create"},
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
// rotation, which changes an application and creates nothing. The resolved
// permission and the served spec carry it, and go-qrdb's authorizer admits a
// tenant identity holding it and refuses one holding any other tenants grant.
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

	resource, action, _ := getToolQRDBPermission("quicbaas_iam_app_rotate_secret")
	for held, admitted := range map[permission.Permission]bool{
		"tenants:update": true,
		"tenants:create": false,
		"tenants:read":   false,
		"tenants:delete": false,
	} {
		authorizer := rbac.New(&secretsVaultRoleServicer{granted: held})
		identity := &qrdbauth.Identity{Subject: "app-admin", TenantID: "tenant-a", Roles: []string{"admin"}}
		err := authorizer.Authorize(tenant.WithTenantID(context.Background(), "tenant-a"), identity, resource, action)
		if (err == nil) != admitted {
			t.Errorf("rotation by a tenant identity holding %s: err = %v, want admitted = %v", held, err, admitted)
		}
	}
}

// TestIAMTransportParityMCPAppUpdateTakesTenantsCreate pins the app update
// tool to the grant of REST PUT .../apps/{client_id} and gRPC UpdateApp. An
// update can replace the certificates a client logs in with, so a principal
// that holds only tenants:update is refused at the gate, and one that holds
// tenants:create passes it.
func TestIAMTransportParityMCPAppUpdateTakesTenantsCreate(t *testing.T) {
	const tool = "quicbaas_iam_app_update"
	for _, caller := range []struct {
		granted string
		allowed bool
	}{
		{granted: "tenants:update", allowed: false},
		{granted: "tenants:create", allowed: true},
	} {
		t.Run(caller.granted, func(t *testing.T) {
			resource, action, ok := getToolQRDBPermission(tool)
			require.True(t, ok, "the tool has no permission")
			identity := &qrdbsdk.Identity{Subject: "30001", TenantID: "acme"}
			authz := &grantAuthorizer{grants: map[string]bool{caller.granted: true}}
			err := authz.Authorize(context.Background(), identity, resource, action)
			assert.Equal(t, []string{"tenants:create"}, authz.asked)
			if caller.allowed {
				require.NoError(t, err)
				return
			}
			var denied *qrdbsdk.PermissionDeniedError
			require.ErrorAs(t, err, &denied)
		})
	}
	for _, spec := range ModuleTools() {
		if spec.Name == tool && (spec.Resource != "tenants" || spec.Action != "create") {
			t.Errorf("served spec for %q is %s:%s, want tenants:create", tool, spec.Resource, spec.Action)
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
