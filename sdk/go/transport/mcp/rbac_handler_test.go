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

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rbac"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The replies of the server's own tools are decoded in pkg/api/mcp, which
// this package cannot import. These tests cover the exact arguments each
// tool receives and the replies the decoder refuses.

func TestRBACHandler_VerbsSendToolArguments(t *testing.T) {
	outcome := map[string]interface{}{"Success": false, "Message": "unchanged"}
	tests := []struct {
		method string
		tool   string
		req    interface{}
		args   map[string]interface{}
		result map[string]interface{}
		want   interface{}
	}{
		{
			method: "CreateRole", tool: "qrdb_role_create",
			req:    &rbac.CreateRoleRequest{RoleName: "ops", Permissions: []string{"kv:read"}},
			args:   map[string]interface{}{"roleName": "ops", "permissions": []interface{}{"kv:read"}},
			result: map[string]interface{}{"RoleID": "r1", "Timestamp": 42},
			want:   &rbac.CreateRoleResponse{RoleID: "r1", Timestamp: 42},
		},
		{
			method: "DeleteRole", tool: "qrdb_role_delete",
			req:    &rbac.DeleteRoleRequest{RoleName: "ops"},
			args:   map[string]interface{}{"roleName": "ops"},
			result: outcome,
			want:   &rbac.DeleteRoleResponse{Message: "unchanged"},
		},
		{
			method: "ListRoles", tool: "qrdb_role_list",
			req:    &rbac.ListRolesRequest{},
			args:   map[string]interface{}{},
			result: map[string]interface{}{"Roles": nil, "TotalCount": 0},
			want:   &rbac.ListRolesResponse{Roles: []*rbac.RoleInfo{}},
		},
		{
			method: "AssignRole", tool: "qrdb_role_assign",
			req:    &rbac.AssignRoleRequest{Username: "alice", RoleName: "ops"},
			args:   map[string]interface{}{"username": "alice", "roleName": "ops"},
			result: outcome,
			want:   &rbac.AssignRoleResponse{Message: "unchanged"},
		},
		{
			method: "RevokeRole", tool: "quicbaas_role_revoke",
			req:    &rbac.RevokeRoleRequest{Username: "alice", RoleName: "ops"},
			args:   map[string]interface{}{"username": "alice", "roleName": "ops"},
			result: outcome,
			want:   &rbac.RevokeRoleResponse{Message: "unchanged"},
		},
	}
	require.Len(t, tests, len(roleVerbs))

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			called := false
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tt.tool,
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					called = true
					if len(tt.args) == 0 {
						assert.Empty(t, args)
						return
					}
					assert.Equal(t, tt.args, args)
				},
				result: tt.result,
			})
			defer cleanup()

			got, err := tr.Request(context.Background(), "quicbaas.RBAC", tt.method, tt.req)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.True(t, called, "the tool was not called")
		})
	}
}

func TestRBACHandler_CreateRoleWithoutPermissions(t *testing.T) {
	args, err := rbacToolArguments("CreateRole", &rbac.CreateRoleRequest{RoleName: "ops"})
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{"roleName": "ops"}, args)
}

func TestRBACHandler_RefusesUnusableRequest(t *testing.T) {
	for method := range roleVerbs {
		t.Run(method, func(t *testing.T) {
			for _, req := range []interface{}{nil, "ops", struct{}{}} {
				_, err := rbacToolArguments(method, req)
				require.Error(t, err)
				assert.Equal(t, errors.CodeInvalidInput, errors.Code(err))
			}
		})
	}
	_, err := rbacToolArguments("DeleteRole", (*rbac.DeleteRoleRequest)(nil))
	require.Error(t, err)
	assert.Equal(t, errors.CodeInvalidInput, errors.Code(err))
}

func TestRBACHandler_ListRolesRefusesWindow(t *testing.T) {
	for _, req := range []*rbac.ListRolesRequest{{Limit: 10}, {Offset: 10}} {
		_, err := rbacToolArguments("ListRoles", req)
		require.Error(t, err)
		assert.Equal(t, errors.CodeUnimplemented, errors.Code(err))
	}
}

func TestRBACHandler_UnknownMethod(t *testing.T) {
	_, err := rbacToolArguments("CreateUser", nil)
	require.Error(t, err)
	assert.Equal(t, errors.CodeUnimplemented, errors.Code(err))

	_, err = rbacToolResponse("CreateUser", nil)
	require.Error(t, err)
	assert.Equal(t, errors.CodeUnimplemented, errors.Code(err))
}

func TestRBACHandler_RefusesUnusableReply(t *testing.T) {
	type object = map[string]interface{}
	tests := []struct {
		name   string
		method string
		resp   interface{}
	}{
		{"create without id", "CreateRole", object{"Timestamp": float64(1)}},
		{"create without time", "CreateRole", object{"RoleID": "r1"}},
		{"create null", "CreateRole", nil},
		{"delete without outcome", "DeleteRole", object{"Message": "ok"}},
		{"assign outcome is text", "AssignRole", object{"Success": "true"}},
		{"revoke null", "RevokeRole", nil},
		{"revoke list", "RevokeRole", []interface{}{}},
		{"list without count", "ListRoles", object{"Roles": []interface{}{}}},
		{"list without roles", "ListRoles", object{"TotalCount": float64(0)}},
		{"list roles is text", "ListRoles", object{"TotalCount": float64(1), "Roles": "ops"}},
		{"list role is text", "ListRoles", object{"TotalCount": float64(1), "Roles": []interface{}{"ops"}}},
		{"list role without name", "ListRoles", object{"TotalCount": float64(1), "Roles": []interface{}{object{"RoleID": "r1"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := rbacToolResponse(tt.method, tt.resp)
			require.Error(t, err)
			assert.Nil(t, got)
			assert.Equal(t, errors.CodeInternal, errors.Code(err))
		})
	}
}

// TestRBACHandler_KeepsExactIntegers sends a nanosecond time no float64 holds
// through the transport.
func TestRBACHandler_KeepsExactIntegers(t *testing.T) {
	const nanos int64 = 1760000000000000001
	tests := []struct {
		method string
		tool   string
		req    interface{}
		result map[string]interface{}
		want   interface{}
	}{
		{
			method: "CreateRole", tool: "qrdb_role_create",
			req:    &rbac.CreateRoleRequest{RoleName: "ops"},
			result: map[string]interface{}{"RoleID": "r1", "Timestamp": nanos},
			want:   &rbac.CreateRoleResponse{RoleID: "r1", Timestamp: nanos},
		},
		{
			method: "ListRoles", tool: "qrdb_role_list",
			req: &rbac.ListRolesRequest{},
			result: map[string]interface{}{"TotalCount": 1, "Roles": []interface{}{
				map[string]interface{}{"RoleID": "r1", "RoleName": "ops", "Permissions": []string{"kv:read"}, "CreatedAt": nanos},
			}},
			want: &rbac.ListRolesResponse{TotalCount: 1, Roles: []*rbac.RoleInfo{
				{RoleID: "r1", RoleName: "ops", Permissions: []string{"kv:read"}, CreatedAt: nanos},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: tt.tool, result: tt.result})
			defer cleanup()
			got, err := tr.Request(context.Background(), "quicbaas.RBAC", tt.method, tt.req)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestRBACHandler_RefusesWrongTypes sends replies that have every field, one
// of them with a value of the wrong type.
func TestRBACHandler_RefusesWrongTypes(t *testing.T) {
	type object = map[string]interface{}
	list := func(count interface{}, role object) object {
		return object{"TotalCount": count, "Roles": []interface{}{role}}
	}
	create := func(id, timestamp interface{}) object { return object{"RoleID": id, "Timestamp": timestamp} }
	role := func(id, permissions, createdAt interface{}) object {
		return object{"RoleID": id, "RoleName": "ops", "Permissions": permissions, "CreatedAt": createdAt}
	}
	tests := []struct {
		name   string
		method string
		tool   string
		req    interface{}
		result object
	}{
		{"create id is a number", "CreateRole", "qrdb_role_create", &rbac.CreateRoleRequest{RoleName: "ops"}, create(7, 42)},
		{"create id is a boolean", "CreateRole", "qrdb_role_create", &rbac.CreateRoleRequest{RoleName: "ops"}, create(true, 42)},
		{"create time is text", "CreateRole", "qrdb_role_create", &rbac.CreateRoleRequest{RoleName: "ops"}, create("r1", "42")},
		{"create time is a fraction", "CreateRole", "qrdb_role_create", &rbac.CreateRoleRequest{RoleName: "ops"}, create("r1", 42.5)},
		{"create time is above int64", "CreateRole", "qrdb_role_create", &rbac.CreateRoleRequest{RoleName: "ops"}, create("r1", uint64(1)<<63)},
		{"list count is a fraction", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1.5, role("r1", nil, 42))},
		{"list count is negative", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(-1, role("r1", nil, 42))},
		{"list id is a number", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1, role(7, nil, 42))},
		{"list time is text", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1, role("r1", nil, "42"))},
		{"list time is above int64", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1, role("r1", nil, uint64(1)<<63))},
		{"list permissions is text", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1, role("r1", "kv:read", 42))},
		{"list permission is a number", "ListRoles", "qrdb_role_list", &rbac.ListRolesRequest{}, list(1, role("r1", []interface{}{"kv:read", 7}, 42))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: tt.tool, result: tt.result})
			defer cleanup()
			got, err := tr.Request(context.Background(), "quicbaas.RBAC", tt.method, tt.req)
			require.Error(t, err)
			assert.Nil(t, got)
			assert.Equal(t, errors.CodeInternal, errors.Code(err))
		})
	}
}

func TestIsMCPRBACService(t *testing.T) {
	assert.True(t, isMCPRBACService("quicbaas.RBAC"))
	assert.True(t, isMCPRBACService("RBAC"))
	assert.False(t, isMCPRBACService("quicbaas.IAM.Role"))
	assert.False(t, isMCPRBACService(""))
}
