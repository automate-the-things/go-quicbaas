package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// userGrants is the grant of each quicbaas.iam.v1.IAMService user verb the
// CLI calls over gRPC that is mapped by parity with the other gRPC user
// surface. Unmapped, RequireAuthz refuses each one for every caller, so
// `iam user create`, `iam user list` and `iam user delete` over gRPC fail
// with "method not authorized".
var userGrants = map[string]methodPermission{
	// Mirrors /qrdb.v1.QRDBService/CreateUser (users:create).
	"/quicbaas.iam.v1.IAMService/CreateUser": {"users", "create"},
	// Mirrors /qrdb.v1.QRDBService/ListUsers (users:list).
	"/quicbaas.iam.v1.IAMService/ListUsers": {"users", "list"},
	// Takes its REST twin DELETE .../users/{user_id}'s tenants:delete, the
	// stricter grant, as QRDBService/DeleteUser and MCP's
	// quicbaas_iam_user_delete do (issue #2865).
	"/quicbaas.iam.v1.IAMService/DeleteUser": {"tenants", "delete"},
	"/qrdb.v1.QRDBService/DeleteUser":        {"tenants", "delete"},
}

// TestUserGRPCDeleteRefusesUsersDeleteAlone pins that users:delete, the
// grant both DeleteUser methods took before issue #2865, no longer opens
// either of them: a caller holding only it is refused.
func TestUserGRPCDeleteRefusesUsersDeleteAlone(t *testing.T) {
	for _, method := range []string{
		"/quicbaas.iam.v1.IAMService/DeleteUser",
		"/qrdb.v1.QRDBService/DeleteUser",
	} {
		t.Run(method, func(t *testing.T) {
			authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{"users:delete": true}}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
			_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called, "handler must not run without tenants:delete")
			assert.Equal(t, []string{"tenants:delete"}, authz.asked)
		})
	}
}

// TestUserDeleteBuiltInRolesHoldTenantsDelete pins that moving user delete
// from users:delete to tenants:delete takes it from no built-in role: every
// built-in role that holds users:delete, in a tenant and in the system
// tenant, holds tenants:delete too.
func TestUserDeleteBuiltInRolesHoldTenantsDelete(t *testing.T) {
	for _, tenantID := range []string{"acme", qrdbsdk.SystemTenantID} {
		holders := 0
		for _, r := range qrdbsdk.BuiltInRoles(tenantID) {
			perms := map[string]bool{}
			for _, p := range r.Permissions {
				perms[string(p)] = true
			}
			if !perms["users:delete"] {
				continue
			}
			holders++
			assert.Truef(t, perms["tenants:delete"],
				"built-in role %q in tenant %q holds users:delete but not tenants:delete", r.Name, tenantID)
		}
		assert.NotZerof(t, holders, "no built-in role in tenant %q holds users:delete", tenantID)
	}
}

func TestUserGRPCResourceAndAction(t *testing.T) {
	requireGRPCGrants(t, userGrants)
}

func TestUserGRPCAuthorization(t *testing.T) {
	requireGRPCGrantEnforced(t, userGrants)
}

// grantSetAuthorizer grants every permission in granted to the bearer token
// and records each requiredPerm it is asked, in order.
// grantEnforcedRequest is the request requireGRPCGrantEnforced sends for
// method: a typed request whose fields demand nothing beyond the method's
// grant when the method has a grpcRequestPermissions entry (which refuses a
// nil request), and nil otherwise. CreateUser and UpdateUser get a typed
// request with no roles, so each needs only its method's grant.
func grantEnforcedRequest(method string) interface{} {
	switch method {
	case "/quicbaas.iam.v1.IAMService/CreateUser":
		return &iampb.CreateUserRequest{}
	case "/quicbaas.iam.v1.IAMService/UpdateUser":
		return &iampb.UpdateUserRequest{}
	case "/quicbaas.iam.v1.FederationService/CreateProvider":
		return &iampb.CreateProviderRequest{}
	case "/quicbaas.iam.v1.FederationService/UpdateProvider":
		return &iampb.UpdateProviderRequest{}
	}
	return nil
}

type grantSetAuthorizer struct {
	token   string
	granted map[string]bool
	asked   []string
	// subject and tenantID are the principal the token resolves to; empty
	// unless a test needs the granted identity bound to the caller.
	subject  string
	tenantID string
}

func (g *grantSetAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	g.asked = append(g.asked, requiredPerm)
	if token != g.token {
		return nil, &platformtoken.InvalidTokenError{Detail: "signature did not verify"}
	}
	if !g.granted[requiredPerm] {
		return nil, &platformtoken.ScopeDeniedError{Required: requiredPerm}
	}
	return &platformtoken.AuthorizedContext{Subject: g.subject, TenantID: g.tenantID}, nil
}

// TestUserGRPCCreateWithRolesRequiresRolesAssign pins go-qrdb's native
// CreateUser rule (AuthorizeRoleAssignmentWriteOnCreate) on the IAMService
// CreateUser path: a request naming roles also takes roles:assign, and a
// request with no roles takes only users:create.
func TestUserGRPCCreateWithRolesRequiresRolesAssign(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/CreateUser"
	info := &grpc.UnaryServerInfo{FullMethod: method}

	run := func(t *testing.T, granted []string, req interface{}) (*grantSetAuthorizer, bool, error) {
		t.Helper()
		authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
		for _, p := range granted {
			authz.granted[p] = true
		}
		called := false
		handler := func(context.Context, interface{}) (interface{}, error) {
			called = true
			return "ok", nil
		}
		_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), req, info, handler)
		return authz, called, err
	}

	t.Run("users:create only, roles named", func(t *testing.T) {
		authz, called, err := run(t, []string{"users:create"},
			&iampb.CreateUserRequest{Roles: []string{"admin"}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run without roles:assign")
		assert.Equal(t, []string{"users:create", "roles:assign"}, authz.asked)
	})

	t.Run("users:create only, no roles", func(t *testing.T) {
		authz, called, err := run(t, []string{"users:create"}, &iampb.CreateUserRequest{})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"users:create"}, authz.asked)
	})

	t.Run("users:create and roles:assign, roles named", func(t *testing.T) {
		authz, called, err := run(t, []string{"users:create", "roles:assign"},
			&iampb.CreateUserRequest{Roles: []string{"admin"}})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"users:create", "roles:assign"}, authz.asked)
	})

	t.Run("nil request", func(t *testing.T) {
		_, called, err := run(t, []string{"users:create", "roles:assign"}, nil)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called)
	})

	t.Run("request of another type", func(t *testing.T) {
		_, called, err := run(t, []string{"users:create", "roles:assign"}, &iampb.GetUserRequest{})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called)
	})
}

// TestUserGRPCUpdateWithRolesRequiresRolesAssign pins that an UpdateUser
// request naming roles takes roles:assign on top of its tenants:create
// grant (the grant of its REST twin PUT .../users/{user_id}), that one
// without roles takes only tenants:create, and that users:update no longer
// opens it.
func TestUserGRPCUpdateWithRolesRequiresRolesAssign(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/UpdateUser"
	info := &grpc.UnaryServerInfo{FullMethod: method}

	run := func(t *testing.T, granted []string, req interface{}) (*grantSetAuthorizer, bool, error) {
		t.Helper()
		authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
		for _, p := range granted {
			authz.granted[p] = true
		}
		called := false
		handler := func(context.Context, interface{}) (interface{}, error) {
			called = true
			return "ok", nil
		}
		_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), req, info, handler)
		return authz, called, err
	}

	t.Run("tenants:create only, roles named", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create"},
			&iampb.UpdateUserRequest{Roles: []string{"admin"}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run without roles:assign")
		assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
	})

	t.Run("tenants:create only, no roles", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create"}, &iampb.UpdateUserRequest{Name: "n"})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"tenants:create"}, authz.asked)
	})

	t.Run("tenants:create only, attributes only", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create"},
			&iampb.UpdateUserRequest{Attributes: map[string]string{"department": "finance"}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run: attribute writes need roles:assign")
		assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
	})

	t.Run("tenants:create and roles:assign, attributes only", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create", "roles:assign"},
			&iampb.UpdateUserRequest{Attributes: map[string]string{"department": "finance"}})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
	})

	t.Run("tenants:create and roles:assign, roles named", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create", "roles:assign"},
			&iampb.UpdateUserRequest{Roles: []string{"admin"}})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
	})

	t.Run("users:update and roles:assign without tenants:create", func(t *testing.T) {
		authz, called, err := run(t, []string{"users:update", "roles:assign"},
			&iampb.UpdateUserRequest{Name: "n"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run without tenants:create")
		assert.Equal(t, []string{"tenants:create"}, authz.asked)
	})

	t.Run("nil request", func(t *testing.T) {
		_, called, err := run(t, []string{"tenants:create", "roles:assign"}, nil)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called)
	})

	t.Run("request of another type", func(t *testing.T) {
		_, called, err := run(t, []string{"tenants:create", "roles:assign"}, &iampb.GetUserRequest{})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called)
	})
}

// A lifecycle write through UpdateUser takes ApproveUser's users:enable (to
// activate) or reject's users:disable (any other state), on top of
// tenants:create.
func TestUserGRPCUpdateLifecycleRequiresLifecycleGrant(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/UpdateUser"
	info := &grpc.UnaryServerInfo{FullMethod: method}

	run := func(t *testing.T, granted []string, req interface{}) (*grantSetAuthorizer, bool, error) {
		t.Helper()
		authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
		for _, p := range granted {
			authz.granted[p] = true
		}
		called := false
		handler := func(context.Context, interface{}) (interface{}, error) {
			called = true
			return "ok", nil
		}
		_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), req, info, handler)
		return authz, called, err
	}

	t.Run("tenants:create only, activation", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create"},
			&iampb.UpdateUserRequest{Lifecycle: string(iam.LifecycleActive)})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run without users:enable")
		assert.Equal(t, []string{"tenants:create", "users:enable"}, authz.asked)
	})

	t.Run("tenants:create and users:enable, activation", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create", "users:enable"},
			&iampb.UpdateUserRequest{Lifecycle: string(iam.LifecycleActive)})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"tenants:create", "users:enable"}, authz.asked)
	})

	t.Run("tenants:create and users:enable, disabling", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create", "users:enable"},
			&iampb.UpdateUserRequest{Lifecycle: string(iam.LifecycleDisabled)})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, called, "handler must not run without users:disable")
		assert.Equal(t, []string{"tenants:create", "users:disable"}, authz.asked)
	})

	t.Run("tenants:create and users:disable, disabling", func(t *testing.T) {
		authz, called, err := run(t, []string{"tenants:create", "users:disable"},
			&iampb.UpdateUserRequest{Lifecycle: string(iam.LifecycleDisabled)})
		require.NoError(t, err)
		assert.True(t, called)
		assert.Equal(t, []string{"tenants:create", "users:disable"}, authz.asked)
	})
}
