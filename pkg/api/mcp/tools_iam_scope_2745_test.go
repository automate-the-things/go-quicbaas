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
	stderrors "errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestIAMTools_IdentityAndWebAuthnToolsAreTenantScoped pins go-quicbaas#2745:
// the identity-link and WebAuthn credential tools take tenant_id from the
// caller, so a tenant's caller naming another tenant is refused before the
// handler runs, and an omitted tenant_id resolves to the caller's own.
func TestIAMTools_IdentityAndWebAuthnToolsAreTenantScoped(t *testing.T) {
	tools := []string{
		"quicbaas_iam_identity_linkidentity",
		"quicbaas_iam_identity_unlinkidentity",
		"quicbaas_iam_identity_listuseridentities",
		"quicbaas_iam_webauthn_credentials_list",
		"quicbaas_iam_webauthn_credential_delete",
		"quicbaas_iam_webauthn_credentials_delete_all",
	}
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			_, err := scopeIAMTenant(ctx, tool, map[string]interface{}{"tenant_id": "globex", "user_id": "1"})
			var cross *tenantctx.CrossTenantError
			require.True(t, stderrors.As(err, &cross), "want a CrossTenantError, got %v", err)

			reg := newIAMTestRegistry(&mockIAMService{})
			_, err = reg.executeIAMTool(ctx, tool, map[string]interface{}{"tenant_id": "globex", "user_id": "1"})
			require.True(t, stderrors.As(err, &cross), "executeIAMTool must refuse first, got %v", err)

			scoped, err := scopeIAMTenant(ctx, tool, map[string]interface{}{"user_id": "1"})
			require.NoError(t, err)
			assert.Equal(t, "acme", scoped["tenant_id"])
		})
	}
}

// TestIAMTools_AdminAssignmentToolsAreSystemOnly pins go-quicbaas#2745:
// delegated admin assignments span tenants, so a tenant's caller is refused
// every assignment tool, whatever tenant it names; a system caller passes.
func TestIAMTools_AdminAssignmentToolsAreSystemOnly(t *testing.T) {
	tools := []string{
		"quicbaas_iam_admin_assignment_create",
		"quicbaas_iam_admin_assignment_get",
		"quicbaas_iam_admin_assignment_update",
		"quicbaas_iam_admin_assignment_delete",
		"quicbaas_iam_admin_assignment_list",
		"quicbaas_iam_admin_check_permission",
	}
	tenantCtx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tool := range tools {
		t.Run(tool, func(t *testing.T) {
			reg := newIAMTestRegistry(&mockIAMService{})
			_, err := reg.executeIAMTool(tenantCtx, tool, map[string]interface{}{
				"user_id": "1", "admin_role": "super_admin", "tenant_ids": []interface{}{"globex"},
			})
			var cross *tenantctx.CrossTenantError
			require.True(t, stderrors.As(err, &cross), "want a CrossTenantError, got %v", err)

			assert.NoError(t, checkIAMSystemOnly(tenantctx.WithSystem(context.Background()), tool))
			var missing *tenantctx.MissingTenantError
			assert.True(t, stderrors.As(checkIAMSystemOnly(context.Background(), tool), &missing))
		})
	}
	assert.NoError(t, checkIAMSystemOnly(tenantCtx, "quicbaas_iam_user_get"), "a tenant tool is not system-only")
}

// TestIAMTools_UserRolesNeedRolesAssign pins go-quicbaas#2745 on MCP: a user
// create naming roles and any user update changing roles need roles:assign
// in the target tenant, as on REST and gRPC; a write naming no roles asks
// for nothing more.
func TestIAMTools_UserRolesNeedRolesAssign(t *testing.T) {
	cases := []struct {
		name     string
		update   bool
		args     map[string]interface{}
		authz    *grantRecordingAuthorizer
		allowed  bool
		decision bool
	}{
		{name: "create with roles, denied", args: map[string]interface{}{"roles": []interface{}{"admin"}}, authz: &grantRecordingAuthorizer{}, decision: true},
		{name: "create with roles, no authorizer", args: map[string]interface{}{"roles": []interface{}{"admin"}}},
		{name: "create with roles, granted", args: map[string]interface{}{"roles": []interface{}{"admin"}}, authz: &grantRecordingAuthorizer{grantRolesAssign: true}, allowed: true, decision: true},
		{name: "create without roles", args: map[string]interface{}{}, authz: &grantRecordingAuthorizer{}, allowed: true},
		{name: "update with roles, denied", update: true, args: map[string]interface{}{"roles": []interface{}{"admin"}}, authz: &grantRecordingAuthorizer{}, decision: true},
		{name: "update emptying roles, denied", update: true, args: map[string]interface{}{"roles": []interface{}{}}, authz: &grantRecordingAuthorizer{}, decision: true},
		{name: "update with roles, no authorizer", update: true, args: map[string]interface{}{"roles": []interface{}{"admin"}}},
		{name: "update with roles, granted", update: true, args: map[string]interface{}{"roles": []interface{}{"admin"}}, authz: &grantRecordingAuthorizer{grantRolesAssign: true}, allowed: true, decision: true},
		{name: "update without roles", update: true, args: map[string]interface{}{"name": "Renamed"}, authz: &grantRecordingAuthorizer{}, allowed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			mock := &mockIAMService{
				createUserFunc: func(_ context.Context, req *service.IAMCreateUserRequest) (*service.IAMCreateUserResponse, error) {
					reached = true
					return &service.IAMCreateUserResponse{User: &iam.User{ID: 1, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
				},
				updateUserFunc: func(_ context.Context, req *service.IAMUpdateUserRequest) (*service.IAMUpdateUserResponse, error) {
					reached = true
					return &service.IAMUpdateUserResponse{User: &iam.User{ID: req.UserID, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
				},
			}
			reg := newIAMTestRegistry(mock)
			if tc.authz != nil {
				reg.grantAuthorizer = tc.authz
			}
			ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), "acme"),
				&qrdbsdk.Identity{Subject: "admin", TenantID: "acme"})
			args := map[string]interface{}{"tenant_id": "acme", "email": "u@example.com", "user_id": "1"}
			for k, v := range tc.args {
				args[k] = v
			}

			var err error
			if tc.update {
				_, err = reg.executeIAMTool(ctx, "quicbaas_iam_user_update", args)
			} else {
				_, err = reg.executeIAMTool(ctx, "quicbaas_iam_user_create", args)
			}

			if tc.allowed {
				require.NoError(t, err)
				assert.True(t, reached, "an allowed write reaches the service")
			} else {
				require.Error(t, err)
				assert.False(t, reached, "a refused write never reaches the service")
			}
			if tc.authz == nil {
				var unavailable *CallerGrantAuthorizerUnavailableError
				assert.True(t, stderrors.As(err, &unavailable), "want CallerGrantAuthorizerUnavailableError, got %v", err)
				return
			}
			if tc.decision {
				assert.Contains(t, tc.authz.made(), grantDecision{resource: "roles", action: "assign", tenant: "acme"})
			} else {
				assert.Empty(t, tc.authz.made(), "a write naming no roles asks for nothing more")
			}
		})
	}
}
