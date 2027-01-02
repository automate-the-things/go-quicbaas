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
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// rolesAssignDeniedError is the denial the recording authorizer returns.
type rolesAssignDeniedError struct{}

func (e *rolesAssignDeniedError) Error() string { return "permission denied" }

// rolesAssignAuthorizer records the permissions it is asked for and the
// tenant bound to the context, and allows only when allow is set.
type rolesAssignAuthorizer struct {
	allow  bool
	asked  []string
	tenant string
}

func (a *rolesAssignAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	a.asked = append(a.asked, resource+":"+action)
	if tenant, ok := qrdbsdk.TenantFromContext(ctx); ok {
		a.tenant = tenant
	}
	if !a.allow {
		return &rolesAssignDeniedError{}
	}
	return nil
}

// rolesAssignFixture is a registry whose IAM service counts the writes that
// reach it.
type rolesAssignFixture struct {
	reg    *ToolRegistry
	writes int
}

func newRolesAssignFixture() *rolesAssignFixture {
	f := &rolesAssignFixture{}
	mock := &mockIAMService{
		createUserFunc: func(_ context.Context, req *service.IAMCreateUserRequest) (*service.IAMCreateUserResponse, error) {
			f.writes++
			return &service.IAMCreateUserResponse{User: &iam.User{ID: 1, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
		},
		updateUserFunc: func(_ context.Context, req *service.IAMUpdateUserRequest) (*service.IAMUpdateUserResponse, error) {
			f.writes++
			return &service.IAMUpdateUserResponse{User: &iam.User{ID: req.UserID, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
		},
	}
	f.reg = newIAMTestRegistry(mock)
	return f
}

func resolveTo(authz qrdbsdk.Authorizer) func() qrdbsdk.Authorizer {
	return func() qrdbsdk.Authorizer { return authz }
}

func callerContext() context.Context {
	return withCaller(context.Background())
}

// withCaller binds an authenticated caller identity to ctx.
func withCaller(ctx context.Context) context.Context {
	return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "mallory", TenantID: "acme"})
}

// TestMCP_UserWriteWithRolesRequiresRolesAssign proves a user create or update
// carrying roles asks for roles:assign in the target tenant and is refused
// without it, before the write: a caller holding only users:update must not
// write the Admin role into its own account.
func TestMCP_UserWriteWithRolesRequiresRolesAssign(t *testing.T) {
	tests := []struct {
		name string
		call func(r *ToolRegistry, ctx context.Context) (interface{}, error)
	}{
		{"create", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
			return r.executeIAMUserCreate(ctx, map[string]interface{}{
				"tenant_id": "acme", "email": "m@acme.test", "roles": []interface{}{"admin"},
			})
		}},
		{"update", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
			return r.executeIAMUserUpdate(ctx, map[string]interface{}{
				"tenant_id": "acme", "user_id": "1", "roles": []interface{}{"admin"},
			})
		}},
		{"update with an empty roles list", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
			return r.executeIAMUserUpdate(ctx, map[string]interface{}{
				"tenant_id": "acme", "user_id": "1", "roles": []interface{}{},
			})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name+" denied", func(t *testing.T) {
			f := newRolesAssignFixture()
			authz := &rolesAssignAuthorizer{}
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(authz))

			_, err := tc.call(f.reg, callerContext())
			var denied *RoleAssignmentDeniedError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, []string{"roles:assign"}, authz.asked)
			assert.Equal(t, "acme", authz.tenant)
			assert.Zero(t, f.writes, "a denied role assignment reached the store")
		})
		t.Run(tc.name+" allowed", func(t *testing.T) {
			f := newRolesAssignFixture()
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(&rolesAssignAuthorizer{allow: true}))

			_, err := tc.call(f.reg, callerContext())
			require.NoError(t, err)
			assert.Equal(t, 1, f.writes)
		})
		t.Run(tc.name+" fails closed", func(t *testing.T) {
			f := newRolesAssignFixture()

			_, err := tc.call(f.reg, callerContext())
			var denied *RoleAssignmentDeniedError
			require.ErrorAs(t, err, &denied, "no authorizer must refuse, not allow")
			assert.Zero(t, f.writes)

			f.reg.SetRoleAssignmentAuthorizer(resolveTo(&rolesAssignAuthorizer{allow: true}))
			_, err = tc.call(f.reg, context.Background())
			require.ErrorAs(t, err, &denied, "no identity must refuse")
			assert.Zero(t, f.writes)
		})
	}
}

// TestMCP_UserWriteWithoutRolesSkipsRolesAssign proves a write that carries no
// roles needs only the tool's own permission. A create that names none is then
// refused for the role it lacks, not for a permission.
func TestMCP_UserWriteWithoutRolesSkipsRolesAssign(t *testing.T) {
	f := newRolesAssignFixture()
	authz := &rolesAssignAuthorizer{}
	f.reg.SetRoleAssignmentAuthorizer(resolveTo(authz))

	_, err := f.reg.executeIAMUserCreate(callerContext(), map[string]interface{}{"tenant_id": "acme", "email": "m@acme.test"})
	var noRole *iam.NoNamedRoleError
	require.ErrorAs(t, err, &noRole)
	_, err = f.reg.executeIAMUserUpdate(callerContext(), map[string]interface{}{"tenant_id": "acme", "user_id": "1", "name": "M"})
	require.NoError(t, err)
	assert.Empty(t, authz.asked)
	assert.Equal(t, 1, f.writes, "only the update reaches the service")
}

// TestUserCreate_NoRoleRefused proves the tool refuses a create that names no
// role with the typed error every transport uses, before the service runs.
func TestUserCreate_NoRoleRefused(t *testing.T) {
	tests := []struct {
		name string
		args map[string]interface{}
	}{
		{"absent list", map[string]interface{}{}},
		{"empty list", map[string]interface{}{"roles": []interface{}{}}},
		{"empty name", map[string]interface{}{"roles": []interface{}{""}}},
		{"blank names", map[string]interface{}{"roles": []interface{}{" ", "\t"}}},
		{"no string in the list", map[string]interface{}{"roles": []interface{}{float64(7)}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newRolesAssignFixture()
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(&rolesAssignAuthorizer{allow: true}))
			tc.args["tenant_id"] = "acme"
			tc.args["email"] = "m@acme.test"

			_, err := f.reg.executeIAMUserCreate(callerContext(), tc.args)
			var noRole *iam.NoNamedRoleError
			require.ErrorAs(t, err, &noRole)
			assert.Contains(t, err.Error(), "an account with no role is permitted nothing")
			assert.Equal(t, mcptransport.MCPInvalidInput, toolErrorCode(err))
			assert.Zero(t, f.writes, "a refused create reached the service")
		})
	}
}

// grantAuthorizer allows exactly the permissions in grants and records what
// it was asked; a missing grant is go-qrdb's PDP denial.
type grantAuthorizer struct {
	grants map[string]bool
	asked  []string
}

func (a *grantAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	if a.grants[perm] {
		return nil
	}
	return &qrdbsdk.PermissionDeniedError{}
}

// TestMCP_IAMUserWriteArgumentGrants proves attributes, lifecycle changes and
// a replacing role list each ask their grant, and a refusal leaves the
// service uncalled and classifies as permission denied.
func TestMCP_IAMUserWriteArgumentGrants(t *testing.T) {
	tests := []struct {
		name   string
		grants []string
		create bool
		args   map[string]interface{}
	}{
		{"update attributes without roles:assign", nil, false,
			map[string]interface{}{"attributes": map[string]interface{}{"dept": "x"}}},
		{"update lifecycle active without users:enable", []string{"users:disable"}, false,
			map[string]interface{}{"lifecycle": "active"}},
		{"update disabling lifecycle without users:disable", []string{"users:enable"}, false,
			map[string]interface{}{"lifecycle": "suspended"}},
		{"update roles without roles:unassign", []string{"roles:assign"}, false,
			map[string]interface{}{"roles": []interface{}{"admin"}}},
		{"update empty roles without roles:unassign", []string{"roles:assign"}, false,
			map[string]interface{}{"roles": []interface{}{}}},
		{"create attributes without roles:assign", nil, true,
			map[string]interface{}{"email": "m@acme.test", "attributes": map[string]interface{}{"dept": "x"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newRolesAssignFixture()
			authz := &grantAuthorizer{grants: map[string]bool{}}
			for _, g := range tc.grants {
				authz.grants[g] = true
			}
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(authz))
			tc.args["tenant_id"] = "acme"
			var err error
			if tc.create {
				_, err = f.reg.executeIAMUserCreate(callerContext(), tc.args)
			} else {
				tc.args["user_id"] = "1"
				_, err = f.reg.executeIAMUserUpdate(callerContext(), tc.args)
			}
			var denied *RoleAssignmentDeniedError
			require.ErrorAs(t, err, &denied)
			assert.Zero(t, f.writes, "a refused user write reached the service")
			assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
		})
	}
}

// TestMCP_UserUpdateCredentialFieldsNeedTenantsDelete proves an MCP user
// update that sets email, username or auth_methods (even an empty list, which clears
// the restriction) asks tenants:delete, as gRPC does: a caller holding only
// users:update is refused before the write, and the tenant-admin grant
// admits it.
func TestMCP_UserUpdateCredentialFieldsNeedTenantsDelete(t *testing.T) {
	cases := []struct {
		name string
		args map[string]interface{}
	}{
		{"email", map[string]interface{}{"email": "victim-new@acme.test"}},
		{"username", map[string]interface{}{"username": "victim-renamed"}},
		{"empty auth_methods", map[string]interface{}{"auth_methods": []interface{}{}}},
		{"auth_methods", map[string]interface{}{"auth_methods": []interface{}{"password"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name+" refused with users:update only", func(t *testing.T) {
			f := newRolesAssignFixture()
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{grants: map[string]bool{"users:update": true}}))
			args := map[string]interface{}{"tenant_id": "acme", "user_id": "1"}
			for k, v := range tc.args {
				args[k] = v
			}
			_, err := f.reg.executeIAMUserUpdate(callerContext(), args)
			var denied *RoleAssignmentDeniedError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, "tenants:delete", denied.Permission)
			assert.Zero(t, f.writes, "a refused credential update reached the service")
			assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
		})
		t.Run(tc.name+" admitted with tenants:delete", func(t *testing.T) {
			f := newRolesAssignFixture()
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{grants: map[string]bool{
				"users:update": true, "tenants:delete": true,
			}}))
			args := map[string]interface{}{"tenant_id": "acme", "user_id": "1"}
			for k, v := range tc.args {
				args[k] = v
			}
			_, err := f.reg.executeIAMUserUpdate(callerContext(), args)
			require.NoError(t, err)
			assert.Equal(t, 1, f.writes)
		})
	}
}

// scopedGrantAuthorizer is grantAuthorizer under go-qrdb's declared tenancy
// scopes: a cross-tenant permission counts only for a system-tenant identity,
// whatever is granted.
type scopedGrantAuthorizer struct {
	grantAuthorizer
	t *testing.T
}

func (a *scopedGrantAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := a.grantAuthorizer.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	resolver, err := permscope.New()
	require.NoError(a.t, err)
	scope, err := resolver.Scope(ctx, qrdbsdk.Permission(resource+":"+action))
	require.NoError(a.t, err)
	if scope == qrdbsdk.PermissionScopeCross && identity.TenantID != qrdbsdk.SystemTenantID {
		return &qrdbsdk.PermissionDeniedError{}
	}
	return nil
}

// TestMCP_UserUpdateEmailUnderRealScopes: the tenant's administrator changes
// the email of an account in its tenant; a profile editor, a holder of
// tenants:create without tenants:delete and the administrator of another
// tenant are refused before the write.
func TestMCP_UserUpdateEmailUnderRealScopes(t *testing.T) {
	admin := map[string]bool{"users:update": true, "tenants:create": true, "tenants:delete": true}
	call := func(t *testing.T, tenant string, authz qrdbsdk.Authorizer) (int, error) {
		t.Helper()
		f := newRolesAssignFixture()
		f.reg.SetRoleAssignmentAuthorizer(resolveTo(authz))
		ctx := qrdbsdk.WithIdentity(tenantctx.WithTenant(context.Background(), tenant),
			&qrdbsdk.Identity{Subject: "admin", TenantID: tenant})
		_, err := f.reg.executeIAMTool(ctx, "quicbaas_iam_user_update", map[string]interface{}{
			"tenant_id": "acme", "user_id": "1", "email": "new@acme.test",
		})
		return f.writes, err
	}
	scoped := func(grants map[string]bool) qrdbsdk.Authorizer {
		return &scopedGrantAuthorizer{grantAuthorizer: grantAuthorizer{grants: grants}, t: t}
	}

	t.Run("tenant administrator", func(t *testing.T) {
		writes, err := call(t, "acme", scoped(admin))
		require.NoError(t, err)
		assert.Equal(t, 1, writes)
	})
	for name, authz := range map[string]qrdbsdk.Authorizer{
		"users:update only": scoped(map[string]bool{"users:update": true}),
		"tenants:create without tenants:delete": &grantAuthorizer{grants: map[string]bool{
			"users:update": true, "tenants:create": true,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			writes, err := call(t, "acme", authz)
			var denied *RoleAssignmentDeniedError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, "tenants:delete", denied.Permission)
			assert.Zero(t, writes)
		})
	}
	t.Run("administrator of another tenant", func(t *testing.T) {
		writes, err := call(t, "globex", scoped(admin))
		var cross *tenantctx.CrossTenantError
		require.ErrorAs(t, err, &cross)
		assert.Equal(t, "acme", cross.TargetTenant)
		assert.Zero(t, writes)
	})
}

// TestMCP_RoleAssignDenialClassification proves a PDP denial is permission
// denied, not an internal error, and a missing authorizer is not reported as
// a permission denial.
func TestMCP_RoleAssignDenialClassification(t *testing.T) {
	args := func() map[string]interface{} {
		return map[string]interface{}{"tenant_id": "acme", "user_id": "1", "roles": []interface{}{"admin"}}
	}
	f := newRolesAssignFixture()
	f.reg.SetRoleAssignmentAuthorizer(resolveTo(&grantAuthorizer{}))
	_, err := f.reg.executeIAMUserUpdate(callerContext(), args())
	assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
	assert.NotEqual(t, mcptransport.JSONRPCInternalError, toolErrorCode(err))

	f = newRolesAssignFixture()
	_, err = f.reg.executeIAMUserUpdate(callerContext(), args())
	require.Error(t, err)
	assert.NotEqual(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
}
