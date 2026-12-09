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
	// App, policy and GDPR consent/deletion RPCs mirror in-tenant REST
	// routes and take their permission from pkg/authzmap.
	"/quicbaas.iam.v1.IAMService/RegisterApp":      sharedGrant("/quicbaas.iam.v1.IAMService/RegisterApp"),
	"/quicbaas.iam.v1.IAMService/GetApp":           sharedGrant("/quicbaas.iam.v1.IAMService/GetApp"),
	"/quicbaas.iam.v1.IAMService/ListApps":         sharedGrant("/quicbaas.iam.v1.IAMService/ListApps"),
	"/quicbaas.iam.v1.IAMService/UpdateApp":        sharedGrant("/quicbaas.iam.v1.IAMService/UpdateApp"),
	"/quicbaas.iam.v1.IAMService/DeleteApp":        sharedGrant("/quicbaas.iam.v1.IAMService/DeleteApp"),
	"/quicbaas.iam.v1.IAMService/RotateAppSecret":  sharedGrant("/quicbaas.iam.v1.IAMService/RotateAppSecret"),
	"/quicbaas.iam.v1.IAMService/CreatePolicy":     sharedGrant("/quicbaas.iam.v1.IAMService/CreatePolicy"),
	"/quicbaas.iam.v1.IAMService/GetPolicy":        sharedGrant("/quicbaas.iam.v1.IAMService/GetPolicy"),
	"/quicbaas.iam.v1.IAMService/ListPolicies":     sharedGrant("/quicbaas.iam.v1.IAMService/ListPolicies"),
	"/quicbaas.iam.v1.IAMService/UpdatePolicy":     sharedGrant("/quicbaas.iam.v1.IAMService/UpdatePolicy"),
	"/quicbaas.iam.v1.IAMService/DeletePolicy":     sharedGrant("/quicbaas.iam.v1.IAMService/DeletePolicy"),
	"/quicbaas.iam.v1.IAMService/TestPolicy":       sharedGrant("/quicbaas.iam.v1.IAMService/TestPolicy"),
	"/quicbaas.iam.v1.IAMService/ValidatePolicy":   sharedGrant("/quicbaas.iam.v1.IAMService/ValidatePolicy"),
	"/quicbaas.iam.v1.IAMService/GrantConsent":     sharedGrant("/quicbaas.iam.v1.IAMService/GrantConsent"),
	"/quicbaas.iam.v1.IAMService/WithdrawConsent":  sharedGrant("/quicbaas.iam.v1.IAMService/WithdrawConsent"),
	"/quicbaas.iam.v1.IAMService/GetConsent":       sharedGrant("/quicbaas.iam.v1.IAMService/GetConsent"),
	"/quicbaas.iam.v1.IAMService/ListUserConsents": sharedGrant("/quicbaas.iam.v1.IAMService/ListUserConsents"),
	// POST .../users/{user_id}/gdpr/export has a REST route, but
	// RequestExport is a deliberate exception: it stays unmapped on gRPC
	// because the request starts export generation in the background with
	// no further check (TestIAMGRPCErasureVerbsStayUnmapped).
	"/quicbaas.iam.v1.IAMService/RequestDeletion": sharedGrant("/quicbaas.iam.v1.IAMService/RequestDeletion"),
	// POST /api/v1/admin/impersonation/start
	"/quicbaas.iam.v1.IAMService/StartImpersonation": {"users", "update"},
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
// tenants:create, the REST export route's grant, is still refused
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

// TestIAMGRPCTenantUncheckedVerbsStayRefused pins the delegated-admin
// assignment verbs, CheckAdminPermission, EndImpersonation,
// GetActiveImpersonations, GetExportStatus, CancelDeletion and
// GetDeletionStatus as unmapped and not public. Each handler looks its object
// up by ID with no tenant check, so no grant is copied onto it: a caller
// holding the REST route's grant is still refused, before the authorizer is
// asked anything.
func TestIAMGRPCTenantUncheckedVerbsStayRefused(t *testing.T) {
	restGrants := map[string]string{
		// POST /api/v1/admin/assignments/
		"/quicbaas.iam.v1.IAMService/CreateAdminAssignment": "roles:assign",
		// GET /api/v1/admin/assignments/{assignment_id}
		"/quicbaas.iam.v1.IAMService/GetAdminAssignment": "roles:read",
		// PUT /api/v1/admin/assignments/{assignment_id}
		"/quicbaas.iam.v1.IAMService/UpdateAdminAssignment": "roles:assign",
		// DELETE /api/v1/admin/assignments/{assignment_id}
		"/quicbaas.iam.v1.IAMService/DeleteAdminAssignment": "roles:unassign",
		// GET /api/v1/admin/assignments/
		"/quicbaas.iam.v1.IAMService/ListAdminAssignments": "roles:list",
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

// TestIAMGRPCRoleAssignmentStaysUnmapped pins IAMService AssignRole and
// RevokeRole default-denied on gRPC pending the owner's ruling on their
// grant: a caller in the target tenant holding both the tenant-scoped grants
// (roles:assign, roles:unassign) and the REST twins' grants (tenants:create,
// tenants:delete) is still refused before the handler or the authorizer runs.
func TestIAMGRPCRoleAssignmentStaysUnmapped(t *testing.T) {
	const tenant = "tenant-a"
	requests := map[string]interface{}{
		"/quicbaas.iam.v1.IAMService/AssignRole": &iampb.AssignRoleRequest{TenantId: tenant, UserId: "user-1", Role: "tenant_admin"},
		"/quicbaas.iam.v1.IAMService/RevokeRole": &iampb.RevokeRoleRequest{TenantId: tenant, UserId: "user-1", Role: "tenant_admin"},
	}
	for method, req := range requests {
		t.Run(method, func(t *testing.T) {
			_, mapped := grpcMethodPermissions[method]
			assert.False(t, mapped, "%s must carry no grant", method)
			assert.False(t, publicGRPCMethods[method], "%s must not be public", method)

			authz := &grantSetAuthorizer{
				token:    "tok",
				subject:  "caller-1",
				tenantID: tenant,
				granted: map[string]bool{
					"roles:assign":   true,
					"roles:unassign": true,
					"tenants:create": true,
					"tenants:delete": true,
				},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				called = true
				return "ok", nil
			}
			_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), req,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Equal(t, (&UnmappedMethodError{Method: method}).Error(), status.Convert(err).Message())
			assert.False(t, called, "handler must not run")
			assert.Empty(t, authz.asked, "the authorizer must not be asked")
		})
	}
}
