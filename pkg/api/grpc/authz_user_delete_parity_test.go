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

	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/role"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// userDeleteMethods are the gRPC user deletes that take tenants:delete, the
// grant of REST DELETE /api/v1/tenants/{tenant_id}/users/{user_id} (#2865).
var userDeleteMethods = []string{
	"/quicbaas.iam.v1.IAMService/DeleteUser",
	"/qrdb.v1.QRDBService/DeleteUser",
}

// TestUserDeleteGRPCRefusedForUsersDelete pins that users:delete, the grant
// gRPC used to take, no longer reaches the handler: a caller in the target
// tenant holding it alone is refused, and tenants:delete is what is asked.
func TestUserDeleteGRPCRefusedForUsersDelete(t *testing.T) {
	for _, method := range userDeleteMethods {
		t.Run(method, func(t *testing.T) {
			authz := &grantSetAuthorizer{token: "tok", subject: "caller-1", tenantID: "tenant-a",
				granted: map[string]bool{"users:delete": true}}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				called = true
				return "ok", nil
			}
			_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called, "handler must not run")
			assert.Equal(t, []string{"tenants:delete"}, authz.asked)
		})
	}
}

// TestUserDeleteGrantHeldByEveryBuiltInUserDeleter pins that the stricter
// grant locks no built-in role out of user delete: every built-in role that
// holds users:delete holds tenants:delete too, and tenants:delete is scoped
// to the caller's own tenant, as users:delete is.
func TestUserDeleteGrantHeldByEveryBuiltInUserDeleter(t *testing.T) {
	deleters := 0
	for _, r := range role.BuiltInRoles("tenant-a") {
		holds := map[permission.Permission]bool{}
		for _, p := range r.Permissions {
			holds[p] = true
		}
		if !holds["users:delete"] {
			continue
		}
		deleters++
		assert.True(t, holds["tenants:delete"], "built-in role %q holds users:delete but not tenants:delete", r.Name)
	}
	require.NotZero(t, deleters, "no built-in role holds users:delete")

	usersScope, err := permission.LookupScope("users:delete")
	require.NoError(t, err)
	tenantsScope, err := permission.LookupScope("tenants:delete")
	require.NoError(t, err)
	assert.Equal(t, usersScope, tenantsScope, "tenants:delete must reach as far as users:delete did")
}
