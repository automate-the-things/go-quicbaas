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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

func bearerContext(token string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
}

// TestAuthorizeGRPCArguments_UserWriteWithRolesRequiresRolesAssign proves an
// IAM user create or update carrying roles needs roles:assign on top of the
// method's own permission, and that one without roles does not.
func TestAuthorizeGRPCArguments_UserWriteWithRolesRequiresRolesAssign(t *testing.T) {
	tests := []struct {
		name   string
		method string
		req    interface{}
	}{
		{"create", iampb.IAMService_CreateUser_FullMethodName, &iampb.CreateUserRequest{Roles: []string{"admin"}}},
		{"update", iampb.IAMService_UpdateUser_FullMethodName, &iampb.UpdateUserRequest{Roles: []string{"admin"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name+" without roles:assign is denied", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true, "users:create": true}}
			err := authorizeGRPCArguments(bearerContext("tok"), tc.method, tc.req, authz, authzInterceptorConfig{rbac: allowRBAC{}})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
		t.Run(tc.name+" with roles:assign and roles:unassign is allowed", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"roles:assign": true, "roles:unassign": true}}
			require.NoError(t, authorizeGRPCArguments(bearerContext("tok"), tc.method, tc.req, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
		})
		t.Run(tc.name+" without a token is unauthenticated", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"roles:assign": true}}
			err := authorizeGRPCArguments(context.Background(), tc.method, tc.req, authz, authzInterceptorConfig{rbac: allowRBAC{}})
			assert.Equal(t, codes.Unauthenticated, status.Code(err))
		})
	}
}

// TestAuthorizeGRPCArguments_UpdateUserRolesRequireRolesUnassign: an update's
// role list replaces the user's roles, so it can remove roles and needs
// roles:unassign besides roles:assign. Create removes nothing.
func TestAuthorizeGRPCArguments_UpdateUserRolesRequireRolesUnassign(t *testing.T) {
	authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true, "users:create": true, "roles:assign": true}}

	err := authorizeGRPCArguments(bearerContext("tok"), iampb.IAMService_UpdateUser_FullMethodName,
		&iampb.UpdateUserRequest{Roles: []string{"admin"}}, authz, authzInterceptorConfig{rbac: allowRBAC{}})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))

	require.NoError(t, authorizeGRPCArguments(bearerContext("tok"), iampb.IAMService_CreateUser_FullMethodName,
		&iampb.CreateUserRequest{Roles: []string{"admin"}}, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
}

// TestAuthorizeGRPCArguments_NoExtraPermission proves a request without roles,
// and a method with no argument rule, ask the authorizer for nothing.
func TestAuthorizeGRPCArguments_NoExtraPermission(t *testing.T) {
	authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{}}
	ctx := bearerContext("tok")

	require.NoError(t, authorizeGRPCArguments(ctx, iampb.IAMService_CreateUser_FullMethodName, &iampb.CreateUserRequest{}, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
	require.NoError(t, authorizeGRPCArguments(ctx, iampb.IAMService_UpdateUser_FullMethodName, &iampb.UpdateUserRequest{Roles: []string{}}, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
	require.NoError(t, authorizeGRPCArguments(ctx, "/quicbaas.iam.v1.IAMService/GetUser", &iampb.CreateUserRequest{Roles: []string{"admin"}}, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
	perms, err := grpcArgumentPermissionsFor(iampb.IAMService_CreateUser_FullMethodName, struct{}{})
	assert.Nil(t, perms)
	assert.Error(t, err, "a request the table cannot read fails closed")
}

// argumentPermissions returns the permissions of an argument-table func that
// must read its request.
func argumentPermissions(t *testing.T) func([]string, error) []string {
	return func(perms []string, err error) []string {
		t.Helper()
		require.NoError(t, err)
		return perms
	}
}

// TestUnaryAuthorizationInterceptor_UserWriteMappedAndRolesAssignReached
// proves IAMService CreateUser and UpdateUser are mapped to the grants their
// REST twins require, so the interceptor reaches the roles:assign argument
// check instead of default-denying the method (go-quicbaas#2064).
func TestUnaryAuthorizationInterceptor_UserWriteMappedAndRolesAssignReached(t *testing.T) {
	assert.Equal(t, methodPermission{"users", "create"}, grpcMethodPermissions[iampb.IAMService_CreateUser_FullMethodName])
	assert.Equal(t, methodPermission{"users", "update"}, grpcMethodPermissions[iampb.IAMService_UpdateUser_FullMethodName])

	tests := []struct {
		name    string
		scp     map[string]bool
		req     interface{}
		allowed bool
	}{
		{"users:create without roles:assign is refused", map[string]bool{"users:create": true}, &iampb.CreateUserRequest{Roles: []string{"admin"}}, false},
		{"users:create with roles:assign is allowed", map[string]bool{"users:create": true, "roles:assign": true}, &iampb.CreateUserRequest{Roles: []string{"admin"}}, true},
		{"users:create without roles in the request is allowed", map[string]bool{"users:create": true}, &iampb.CreateUserRequest{}, true},
	}
	info := &grpc.UnaryServerInfo{FullMethod: iampb.IAMService_CreateUser_FullMethodName}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
			authz := &scopeSetAuthorizer{token: "tok", scp: tc.scp}

			_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(bearerContext("tok"), tc.req, info, handler)
			assert.Equal(t, tc.allowed, called)
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
	}
}

// TestAuthorizeGRPCArguments_UpdateUserLifecycleRequiresEnableOrDisable pins
// the lifecycle rule: moving a user to active needs users:enable, to any
// other lifecycle users:disable, besides users:update.
func TestAuthorizeGRPCArguments_UpdateUserLifecycleRequiresEnableOrDisable(t *testing.T) {
	method := iampb.IAMService_UpdateUser_FullMethodName
	tests := []struct {
		name    string
		scp     map[string]bool
		req     *iampb.UpdateUserRequest
		allowed bool
	}{
		{"active with users:update only is refused", map[string]bool{"users:update": true}, &iampb.UpdateUserRequest{Lifecycle: "active"}, false},
		{"active with users:enable is allowed", map[string]bool{"users:update": true, "users:enable": true}, &iampb.UpdateUserRequest{Lifecycle: "active"}, true},
		{"suspended with users:enable only is refused", map[string]bool{"users:update": true, "users:enable": true}, &iampb.UpdateUserRequest{Lifecycle: "suspended"}, false},
		{"suspended with users:disable is allowed", map[string]bool{"users:update": true, "users:enable": true, "users:disable": true}, &iampb.UpdateUserRequest{Lifecycle: "suspended"}, true},
		{"no lifecycle and no roles needs users:update only", map[string]bool{"users:update": true}, &iampb.UpdateUserRequest{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: tc.scp}
			err := authorizeGRPCArguments(bearerContext("tok"), method, tc.req, authz, authzInterceptorConfig{rbac: allowRBAC{}})
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
	}

	t.Run("interceptor refuses active with users:update only", func(t *testing.T) {
		called := false
		handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
		authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true}}
		info := &grpc.UnaryServerInfo{FullMethod: method}

		_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(bearerContext("tok"), &iampb.UpdateUserRequest{Lifecycle: "active"}, info, handler)
		assert.False(t, called, "the handler ran without users:enable")
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})
}

func TestAuthorizeGRPCArguments_UpdateUserAttributesRequireRolesAssign(t *testing.T) {
	method := iampb.IAMService_UpdateUser_FullMethodName
	attrsOnly := &iampb.UpdateUserRequest{Attributes: map[string]string{"department": "finance"}}

	t.Run("attributes with users:update only is denied", func(t *testing.T) {
		authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true}}
		err := authorizeGRPCArguments(bearerContext("tok"), method, attrsOnly, authz, authzInterceptorConfig{rbac: allowRBAC{}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})
	t.Run("attributes with roles:assign is allowed", func(t *testing.T) {
		authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true, "roles:assign": true}}
		require.NoError(t, authorizeGRPCArguments(bearerContext("tok"), method, attrsOnly, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
	})
	t.Run("roles and attributes ask roles:assign once, then roles:unassign", func(t *testing.T) {
		req := &iampb.UpdateUserRequest{Roles: []string{"admin"}, Attributes: map[string]string{"department": "finance"}}
		assert.Equal(t, []string{roleAssignmentPermission, roleUnassignmentPermission}, argumentPermissions(t)(requireUserUpdateArguments(req)))
	})
	t.Run("attributes-only asks roles:assign", func(t *testing.T) {
		assert.Equal(t, []string{roleAssignmentPermission}, argumentPermissions(t)(requireUserUpdateArguments(attrsOnly)))
	})
}

// TestAuthorizeGRPCArguments_UpdateUserEmailOrAuthMethodsRequireTenantsDelete
// pins the REST twin: changing a user's email or auth methods needs
// tenants:delete besides users:update, with no self exemption.
func TestAuthorizeGRPCArguments_UpdateUserEmailOrAuthMethodsRequireTenantsDelete(t *testing.T) {
	method := iampb.IAMService_UpdateUser_FullMethodName
	reqs := map[string]*iampb.UpdateUserRequest{
		"email":                {Email: "new@example.com"},
		"username":             {Username: "renamed"},
		"auth methods":         {AuthMethods: &iampb.AuthMethodsUpdate{Values: []string{"password"}}},
		"auth methods cleared": {AuthMethods: &iampb.AuthMethodsUpdate{}},
	}
	for name, req := range reqs {
		t.Run(name+" with users:update only is denied", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true}}
			err := authorizeGRPCArguments(bearerContext("tok"), method, req, authz, authzInterceptorConfig{rbac: allowRBAC{}})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
		t.Run(name+" with tenants:create but not tenants:delete is denied", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true, "tenants:create": true}}
			err := authorizeGRPCArguments(bearerContext("tok"), method, req, authz, authzInterceptorConfig{rbac: allowRBAC{}})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
		t.Run(name+" with tenants:delete is allowed", func(t *testing.T) {
			authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:update": true, "tenants:delete": true}}
			require.NoError(t, authorizeGRPCArguments(bearerContext("tok"), method, req, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
		})
		t.Run(name+" asks tenants:delete", func(t *testing.T) {
			assert.Equal(t, []string{"tenants:delete"}, argumentPermissions(t)(requireUserUpdateArguments(req)))
		})
	}
	t.Run("an update with no email and no auth methods asks nothing extra", func(t *testing.T) {
		assert.Empty(t, argumentPermissions(t)(requireUserUpdateArguments(&iampb.UpdateUserRequest{UserId: "7"})))
	})
}

func TestAuthorizeGRPCArguments_CreateUserAttributesRequireRolesAssign(t *testing.T) {
	method := iampb.IAMService_CreateUser_FullMethodName
	attrsOnly := &iampb.CreateUserRequest{Attributes: map[string]string{"department": "finance"}}

	t.Run("attributes with users:create only is denied", func(t *testing.T) {
		authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:create": true}}
		err := authorizeGRPCArguments(bearerContext("tok"), method, attrsOnly, authz, authzInterceptorConfig{rbac: allowRBAC{}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})
	t.Run("attributes with roles:assign is allowed", func(t *testing.T) {
		authz := &scopeSetAuthorizer{token: "tok", scp: map[string]bool{"users:create": true, "roles:assign": true}}
		require.NoError(t, authorizeGRPCArguments(bearerContext("tok"), method, attrsOnly, authz, authzInterceptorConfig{rbac: allowRBAC{}}))
	})
	t.Run("roles and attributes ask roles:assign once", func(t *testing.T) {
		req := &iampb.CreateUserRequest{Roles: []string{"admin"}, Attributes: map[string]string{"department": "finance"}}
		assert.Equal(t, []string{roleAssignmentPermission}, argumentPermissions(t)(requireUserCreateArguments(req)))
	})
	t.Run("attributes-only asks roles:assign", func(t *testing.T) {
		assert.Equal(t, []string{roleAssignmentPermission}, argumentPermissions(t)(requireUserCreateArguments(attrsOnly)))
	})
}
