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
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// iamRESTParityGrants is the grant REST requires for the route each of these
// IAMService RPCs mirrors (pkg/api/rest/routes_permissions_generated.go). By
// owner ruling gRPC takes exactly that grant, nothing wider. Paths under
// .../ are /api/v1/tenants/{tenant_id}/.
var iamRESTParityGrants = map[string]methodPermission{
	// POST .../roles/
	"/quicbaas.iam.v1.IAMService/CreateRole": {"tenants", "create"},
	// GET .../roles/{role_id}
	"/quicbaas.iam.v1.IAMService/GetRole": {"tenants", "read"},
	// PUT .../roles/{role_id}
	"/quicbaas.iam.v1.IAMService/UpdateRole": {"tenants", "create"},
	// DELETE .../roles/{role_id}
	"/quicbaas.iam.v1.IAMService/DeleteRole": {"tenants", "delete"},
	// GET .../roles/
	"/quicbaas.iam.v1.IAMService/ListRoles": {"tenants", "read"},
	// POST .../users/{user_id}/roles
	"/quicbaas.iam.v1.IAMService/AssignRole": {"roles", "assign"},
	// DELETE .../users/{user_id}/roles/{role}
	"/quicbaas.iam.v1.IAMService/RevokeRole": {"roles", "unassign"},
	// POST .../apps/
	"/quicbaas.iam.v1.IAMService/RegisterApp": {"tenants", "create"},
	// GET .../apps/{client_id}
	"/quicbaas.iam.v1.IAMService/GetApp": {"tenants", "read"},
	// GET .../apps/
	"/quicbaas.iam.v1.IAMService/ListApps": {"tenants", "read"},
	// PUT .../apps/{client_id}
	"/quicbaas.iam.v1.IAMService/UpdateApp": {"tenants", "create"},
	// DELETE .../apps/{client_id}
	"/quicbaas.iam.v1.IAMService/DeleteApp": {"tenants", "delete"},
	// POST .../apps/{client_id}/rotate-secret
	"/quicbaas.iam.v1.IAMService/RotateAppSecret": {"tenants", "create"},
	// POST .../policies/
	"/quicbaas.iam.v1.IAMService/CreatePolicy": {"tenants", "create"},
	// GET .../policies/{policy_name}
	"/quicbaas.iam.v1.IAMService/GetPolicy": {"tenants", "read"},
	// GET .../policies/
	"/quicbaas.iam.v1.IAMService/ListPolicies": {"tenants", "read"},
	// PUT .../policies/{policy_name}
	"/quicbaas.iam.v1.IAMService/UpdatePolicy": {"tenants", "create"},
	// DELETE .../policies/{policy_name}
	"/quicbaas.iam.v1.IAMService/DeletePolicy": {"tenants", "delete"},
	// POST .../policies/test
	"/quicbaas.iam.v1.IAMService/TestPolicy": {"tenants", "create"},
	// POST .../policies/validate
	"/quicbaas.iam.v1.IAMService/ValidatePolicy": {"tenants", "create"},
	// POST /api/v1/admin/impersonation/start
	"/quicbaas.iam.v1.IAMService/StartImpersonation": {"users", "update"},
	// POST /api/v1/admin/assignments/
	"/quicbaas.iam.v1.IAMService/CreateAdminAssignment": {"roles", "assign"},
	// GET /api/v1/admin/assignments/{assignment_id}
	"/quicbaas.iam.v1.IAMService/GetAdminAssignment": {"roles", "read"},
	// PUT /api/v1/admin/assignments/{assignment_id}
	"/quicbaas.iam.v1.IAMService/UpdateAdminAssignment": {"roles", "assign"},
	// DELETE /api/v1/admin/assignments/{assignment_id}
	"/quicbaas.iam.v1.IAMService/DeleteAdminAssignment": {"roles", "unassign"},
	// GET /api/v1/admin/assignments/
	"/quicbaas.iam.v1.IAMService/ListAdminAssignments": {"roles", "list"},
	// POST .../users/{user_id}/gdpr/consent
	"/quicbaas.iam.v1.IAMService/GrantConsent": {"users", "update"},
	// PUT .../users/{user_id}/gdpr/consent/{purpose}/withdraw
	"/quicbaas.iam.v1.IAMService/WithdrawConsent": {"users", "update"},
	// GET .../users/{user_id}/gdpr/consent/{purpose}
	"/quicbaas.iam.v1.IAMService/GetConsent": {"users", "read"},
	// GET .../users/{user_id}/gdpr/consents
	"/quicbaas.iam.v1.IAMService/ListUserConsents": {"users", "read"},
	// POST .../users/{user_id}/gdpr/export takes users:read on REST, but
	// RequestExport is a deliberate exception: it stays unmapped on gRPC
	// because the request starts export generation in the background with
	// no further check (TestIAMGRPCErasureVerbsStayUnmapped).
	// POST .../users/{user_id}/gdpr/deletion
	"/quicbaas.iam.v1.IAMService/RequestDeletion": {"users", "delete"},
	// PUT .../users/{user_id}; a request naming roles also takes roles:assign
	// and roles:unassign, attributes roles:assign, a lifecycle write
	// users:enable or users:disable.
	"/quicbaas.iam.v1.IAMService/UpdateUser": {"users", "update"},
}

func TestIAMRESTParityGRPCResourceAndAction(t *testing.T) {
	requireGRPCGrants(t, iamRESTParityGrants)
}

func TestIAMRESTParityGRPCAuthorization(t *testing.T) {
	requireGRPCGrantEnforced(t, iamRESTParityGrants)
}

// TestIAMGRPCErasureVerbsStayUnmapped pins GenerateExport, ProcessDeletion
// and RequestExport as unmapped and not public, so they stay default-denied on gRPC and the Unix
// socket (owner ruling): no REST grant is copied onto them.
func TestIAMGRPCErasureVerbsStayUnmapped(t *testing.T) {
	for _, method := range []string{
		"/quicbaas.iam.v1.IAMService/GenerateExport",
		"/quicbaas.iam.v1.IAMService/ProcessDeletion",
		// The request starts export generation in the background with no
		// further check, so it is refused with GenerateExport.
		"/quicbaas.iam.v1.IAMService/RequestExport",
	} {
		_, mapped := grpcMethodPermissions[method]
		assert.False(t, mapped, "%s must carry no grant", method)
		assert.False(t, publicGRPCMethods[method], "%s must not be public", method)
	}
}

// TestIAMGRPCRequestExportRefusedForTenantsCreate pins that a caller holding
// tenants:create, the REST export route's grant before #2945, is refused
// RequestExport on gRPC before the handler runs: the request would start
// export generation in the background with no further check.
func TestIAMGRPCRequestExportRefusedForTenantsCreate(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/RequestExport"
	authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{"tenants:create": true}}
	called := false
	handler := func(context.Context, interface{}) (interface{}, error) {
		called = true
		return "ok", nil
	}
	_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"), nil,
		&grpc.UnaryServerInfo{FullMethod: method}, handler)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, (&UnmappedMethodError{Method: method}).Error(), status.Convert(err).Message())
	assert.False(t, called, "handler must not run")
	assert.Empty(t, authz.asked, "the authorizer must not be asked")
}

// TestIAMGRPCTenantUncheckedVerbsStayRefused pins CheckAdminPermission,
// EndImpersonation, GetActiveImpersonations, GetExportStatus, CancelDeletion
// and GetDeletionStatus as unmapped and not public. Each handler looks its object
// up by ID with no tenant check, so no grant is copied onto it: a caller
// holding the REST route's grant is still refused, before the authorizer is
// asked anything.
func TestIAMGRPCTenantUncheckedVerbsStayRefused(t *testing.T) {
	restGrants := map[string]string{
		// POST /api/v1/admin/check-permission
		"/quicbaas.iam.v1.IAMService/CheckAdminPermission": "permissions:resolve",
		// POST /api/v1/admin/impersonation/{session_id}/end
		"/quicbaas.iam.v1.IAMService/EndImpersonation": "users:update",
		// GET /api/v1/admin/users/{user_id}/impersonations
		"/quicbaas.iam.v1.IAMService/GetActiveImpersonations": "users:read",
		// GET .../users/{user_id}/gdpr/export/{export_id}
		"/quicbaas.iam.v1.IAMService/GetExportStatus": "tenants:read",
		// DELETE .../users/{user_id}/gdpr/deletion/{deletion_id}
		"/quicbaas.iam.v1.IAMService/CancelDeletion": "tenants:delete",
		// GET .../users/{user_id}/gdpr/deletion/{deletion_id}
		"/quicbaas.iam.v1.IAMService/GetDeletionStatus": "tenants:read",
	}
	for method, grant := range restGrants {
		t.Run(method, func(t *testing.T) {
			_, mapped := grpcMethodPermissions[method]
			assert.False(t, mapped, "%s must carry no grant", method)
			assert.False(t, publicGRPCMethods[method], "%s must not be public", method)

			authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{grant: true, "roles:assign": true}}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				called = true
				return "ok", nil
			}
			_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Equal(t, (&UnmappedMethodError{Method: method}).Error(), status.Convert(err).Message())
			assert.False(t, called, "handler must not run")
			assert.Empty(t, authz.asked, "the authorizer must not be asked")
		})
	}
}

// TestIAMGRPCRoleMethodsTakeTheirRESTTwinsGrant pins IAMService role
// administration and role assignment on gRPC to exactly the grant each REST
// twin requires: a caller in the target tenant holding it is served, and one
// holding every other role and tenant grant but not it is refused before the
// handler runs.
func TestIAMGRPCRoleMethodsTakeTheirRESTTwinsGrant(t *testing.T) {
	const tenant = "tenant-a"
	all := []string{"roles:assign", "roles:unassign", "tenants:create", "tenants:read", "tenants:delete"}
	methods := map[string]struct {
		grant string
		req   interface{}
	}{
		"/quicbaas.iam.v1.IAMService/CreateRole": {"tenants:create", &iampb.CreateRoleRequest{TenantId: tenant, Id: "r1", Name: "r1"}},
		"/quicbaas.iam.v1.IAMService/GetRole":    {"tenants:read", &iampb.GetRoleRequest{TenantId: tenant, RoleId: "r1"}},
		"/quicbaas.iam.v1.IAMService/UpdateRole": {"tenants:create", &iampb.UpdateRoleRequest{TenantId: tenant, RoleId: "r1"}},
		"/quicbaas.iam.v1.IAMService/DeleteRole": {"tenants:delete", &iampb.DeleteRoleRequest{TenantId: tenant, RoleId: "r1"}},
		"/quicbaas.iam.v1.IAMService/ListRoles":  {"tenants:read", &iampb.ListRolesRequest{TenantId: tenant}},
		"/quicbaas.iam.v1.IAMService/AssignRole": {"roles:assign", &iampb.AssignRoleRequest{TenantId: tenant, UserId: "user-1", Role: "tenant_admin"}},
		"/quicbaas.iam.v1.IAMService/RevokeRole": {"roles:unassign", &iampb.RevokeRoleRequest{TenantId: tenant, UserId: "user-1", Role: "tenant_admin"}},
	}
	for method, tc := range methods {
		t.Run(method, func(t *testing.T) {
			perm, mapped := grpcMethodPermissions[method]
			require.True(t, mapped, "%s carries its REST twin's grant", method)
			assert.Equal(t, tc.grant, perm.resource+":"+perm.action)
			assert.False(t, publicGRPCMethods[method], "%s must not be public", method)
			_, refused := iamServiceRefusedMethods[method]
			assert.False(t, refused, "%s is no longer refused", method)

			call := func(granted map[string]bool) (bool, error) {
				authz := &grantSetAuthorizer{token: "tok", subject: "caller-1", tenantID: tenant, granted: granted}
				called := false
				handler := func(context.Context, interface{}) (interface{}, error) {
					called = true
					return "ok", nil
				}
				_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"), tc.req,
					&grpc.UnaryServerInfo{FullMethod: method}, handler)
				return called, err
			}

			called, err := call(map[string]bool{tc.grant: true})
			require.NoError(t, err, "a caller holding %s is served", tc.grant)
			assert.True(t, called, "the handler runs")

			others := map[string]bool{}
			for _, g := range all {
				others[g] = g != tc.grant
			}
			called, err = call(others)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called, "a caller without %s is refused before the handler", tc.grant)
		})
	}
}
