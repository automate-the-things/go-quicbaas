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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// ceilingRouteGrants are the roles:assign and roles:unassign grants a user
// write naming roles asks before the ceiling; the tests hold them so what they
// observe is the ceiling alone.
var ceilingRouteGrants = []string{"roles:assign", "roles:unassign"}

// ceilingFixture is a registry whose IAM service knows a "reader" role
// granting kv:get and an "admin" role granting kv:get and users:delete, and
// counts the writes that reach it.
type ceilingFixture struct {
	reg    *ToolRegistry
	writes int
}

func newCeilingFixture() *ceilingFixture {
	f := &ceilingFixture{}
	roles := map[string]*iam.Role{
		"reader": {ID: "reader", TenantID: "acme", Permissions: []string{"kv:get"}},
		"admin":  {ID: "admin", TenantID: "acme", Permissions: []string{"kv:get", "users:delete"}},
	}
	mock := &mockIAMService{
		getRoleFunc: func(_ context.Context, req *service.IAMGetRoleRequest) (*service.IAMGetRoleResponse, error) {
			role, ok := roles[req.RoleID]
			if !ok {
				return nil, iam.ErrRoleNotFound
			}
			return &service.IAMGetRoleResponse{Role: role, Timestamp: time.Now()}, nil
		},
		createRoleFunc: func(_ context.Context, req *service.IAMCreateRoleRequest) (*service.IAMCreateRoleResponse, error) {
			f.writes++
			return &service.IAMCreateRoleResponse{Role: &iam.Role{ID: req.ID, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
		},
		updateRoleFunc: func(_ context.Context, req *service.IAMUpdateRoleRequest) (*service.IAMUpdateRoleResponse, error) {
			f.writes++
			return &service.IAMUpdateRoleResponse{Role: &iam.Role{ID: req.RoleID, TenantID: req.TenantID}, Timestamp: time.Now()}, nil
		},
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

// ceilingGrants returns an authorizer holding the route grants plus held.
func ceilingGrants(held ...string) *grantAuthorizer {
	a := &grantAuthorizer{grants: map[string]bool{}}
	for _, p := range append(append([]string(nil), ceilingRouteGrants...), held...) {
		a.grants[p] = true
	}
	return a
}

// ceilingCalls are the four role writes the ceiling bounds, each defining or
// assigning kv:get and users:delete.
var ceilingCalls = []struct {
	name string
	call func(r *ToolRegistry, ctx context.Context) (interface{}, error)
}{
	{"role create", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
		return r.executeIAMRoleCreate(ctx, map[string]interface{}{
			"tenant_id": "acme", "id": "r1", "name": "R1", "permissions": []interface{}{"kv:get", "users:delete"},
		})
	}},
	{"role update", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
		return r.executeIAMRoleUpdate(ctx, map[string]interface{}{
			"tenant_id": "acme", "role_id": "r1", "permissions": []interface{}{"kv:get", "users:delete"},
		})
	}},
	{"user create", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
		return r.executeIAMUserCreate(ctx, map[string]interface{}{
			"tenant_id": "acme", "email": "m@acme.test", "roles": []interface{}{"reader", "admin"},
		})
	}},
	{"user update", func(r *ToolRegistry, ctx context.Context) (interface{}, error) {
		return r.executeIAMUserUpdate(ctx, map[string]interface{}{
			"tenant_id": "acme", "user_id": "1", "roles": []interface{}{"admin"},
		})
	}},
}

func requireCeilingForbidden(t *testing.T, call func(r *ToolRegistry, ctx context.Context) (interface{}, error)) {
	t.Helper()
	f := newCeilingFixture()
	f.reg.SetRoleAssignmentAuthorizer(resolveTo(ceilingGrants("kv:get")))

	_, err := call(f.reg, callerContext())
	var denied *RoleCeilingDeniedError
	require.ErrorAs(t, err, &denied)
	var refused *iam.RoleCeilingError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, mcptransport.MCPPermissionDenied, toolErrorCode(err))
	assert.NotContains(t, err.Error(), "users:delete", "the refusal must name no permission")
	assert.NotContains(t, err.Error(), "delete", "the refusal must name no permission")
	assert.Zero(t, f.writes, "a refused role write reached the service")
}

func TestMCP_RoleCeiling_RoleCreateRefusedAboveGrants(t *testing.T) {
	requireCeilingForbidden(t, ceilingCalls[0].call)
}

func TestMCP_RoleCeiling_RoleUpdateRefusedAboveGrants(t *testing.T) {
	requireCeilingForbidden(t, ceilingCalls[1].call)
}

func TestMCP_RoleCeiling_UserCreateWithRolesRefusedAboveGrants(t *testing.T) {
	requireCeilingForbidden(t, ceilingCalls[2].call)
}

func TestMCP_RoleCeiling_UserUpdateWithRolesRefusedAboveGrants(t *testing.T) {
	requireCeilingForbidden(t, ceilingCalls[3].call)
}

func TestMCP_RoleCeiling_HeldPermissionsAllowed(t *testing.T) {
	for _, tc := range ceilingCalls {
		t.Run(tc.name, func(t *testing.T) {
			f := newCeilingFixture()
			authz := ceilingGrants("kv:get", "users:delete")
			f.reg.SetRoleAssignmentAuthorizer(resolveTo(authz))

			_, err := tc.call(f.reg, callerContext())
			require.NoError(t, err)
			assert.Equal(t, 1, f.writes)
			assert.Contains(t, authz.asked, "users:delete", "the ceiling must be asked")
		})
	}
}

func TestMCP_RoleCeiling_NoIdentityUnauthorized(t *testing.T) {
	f := newCeilingFixture()
	f.reg.SetRoleAssignmentAuthorizer(resolveTo(ceilingGrants("kv:get", "users:delete")))

	_, err := ceilingCalls[0].call(f.reg, context.Background())
	var denied *RoleCeilingDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, mcptransport.MCPAuthenticationRequired, toolErrorCode(err))
	assert.Zero(t, f.writes)
}

func TestMCP_RoleCeiling_NoAuthorizerUnavailable(t *testing.T) {
	f := newCeilingFixture()

	_, err := ceilingCalls[1].call(f.reg, callerContext())
	var denied *RoleCeilingDeniedError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, mcptransport.MCPServiceUnavailable, toolErrorCode(err))
	assert.Zero(t, f.writes, "no authorizer must refuse, not allow")
}
