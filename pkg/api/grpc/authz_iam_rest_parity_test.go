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
	"/quicbaas.iam.v1.IAMService/RotateAppSecret": {"tenants", "update"},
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
	// GET .../users/{user_id}/gdpr/export/{export_id}; every request is also
	// asked tenants:read (TestGetExportStatusGRPC_NeedsBothGrants).
	"/quicbaas.iam.v1.IAMService/GetExportStatus": {"users", "read"},
	// DELETE .../users/{user_id}/gdpr/deletion/{deletion_id}
	"/quicbaas.iam.v1.IAMService/CancelDeletion": {"users", "delete"},
	// GET .../users/{user_id}/gdpr/deletion/{deletion_id}
	"/quicbaas.iam.v1.IAMService/GetDeletionStatus": {"users", "read"},
	// PUT .../users/{user_id}; a request naming roles also takes roles:assign
	// and roles:unassign, attributes roles:assign, a lifecycle write
	// users:enable or users:disable.
	"/quicbaas.iam.v1.IAMService/UpdateUser": {"users", "update"},
}

func TestIAMRESTParityGRPCResourceAndAction(t *testing.T) {
	requireGRPCGrants(t, iamRESTParityGrants)
}

// TestIAMRESTParityGRPCAuthorization drives the verbs one grant admits.
// GetExportStatus takes two on every request, so
// TestGetExportStatusGRPC_NeedsBothGrants drives it instead.
func TestIAMRESTParityGRPCAuthorization(t *testing.T) {
	oneGrant := make(map[string]methodPermission, len(iamRESTParityGrants))
	for method, grant := range iamRESTParityGrants {
		if method != "/quicbaas.iam.v1.IAMService/GetExportStatus" {
			oneGrant[method] = grant
		}
	}
	requireGRPCGrantEnforced(t, oneGrant)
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

// TestGetExportStatusGRPC_NeedsBothGrants pins that reading an export's status
// takes users:read, its REST route's grant, and tenants:read on every request:
// either one alone is refused before the handler runs.
func TestGetExportStatusGRPC_NeedsBothGrants(t *testing.T) {
	const method = "/quicbaas.iam.v1.IAMService/GetExportStatus"
	for name, tc := range map[string]struct {
		granted map[string]bool
		asked   []string
		admit   bool
	}{
		"tenants:read alone": {map[string]bool{"tenants:read": true}, []string{"users:read"}, false},
		"users:read alone":   {map[string]bool{"users:read": true}, []string{"users:read", "tenants:read"}, false},
		"both":               {map[string]bool{"users:read": true, "tenants:read": true}, []string{"users:read", "tenants:read"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			authz := &grantSetAuthorizer{token: "tok", subject: "u1", tenantID: "t1", granted: tc.granted}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
			_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"),
				&iampb.GetExportStatusRequest{ExportId: "e1"}, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			assert.Equal(t, tc.asked, authz.asked)
			assert.Equal(t, tc.admit, called)
			if tc.admit {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
		})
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
// EndImpersonation and GetActiveImpersonations as unmapped and not public, so
// a caller holding the REST route's grant is refused before the authorizer is
// asked.
func TestIAMGRPCTenantUncheckedVerbsStayRefused(t *testing.T) {
	restGrants := map[string]string{
		// POST /api/v1/admin/check-permission
		"/quicbaas.iam.v1.IAMService/CheckAdminPermission": "permissions:resolve",
		// POST /api/v1/admin/impersonation/{session_id}/end
		"/quicbaas.iam.v1.IAMService/EndImpersonation": "users:update",
		// GET /api/v1/admin/users/{user_id}/impersonations
		"/quicbaas.iam.v1.IAMService/GetActiveImpersonations": "users:read",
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
