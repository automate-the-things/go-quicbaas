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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// iamRESTTwinRoutes names, for every mapped iam.proto method with a REST
// twin, the twin's "VERB path" as it appears in the frozen REST route
// permission golden.
var iamRESTTwinRoutes = map[string]string{
	"/quicbaas.iam.v1.IAMService/ApproveUser":               "POST /api/v1/iam/users/{user_id}/approve",
	"/quicbaas.iam.v1.IAMService/CreateRole":                "POST /api/v1/tenants/{tenant_id}/roles/",
	"/quicbaas.iam.v1.IAMService/GetRole":                   "GET /api/v1/tenants/{tenant_id}/roles/{role_id}",
	"/quicbaas.iam.v1.IAMService/UpdateRole":                "PUT /api/v1/tenants/{tenant_id}/roles/{role_id}",
	"/quicbaas.iam.v1.IAMService/DeleteRole":                "DELETE /api/v1/tenants/{tenant_id}/roles/{role_id}",
	"/quicbaas.iam.v1.IAMService/ListRoles":                 "GET /api/v1/tenants/{tenant_id}/roles/",
	"/quicbaas.iam.v1.IAMService/AssignRole":                "POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles",
	"/quicbaas.iam.v1.IAMService/RevokeRole":                "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role}",
	"/quicbaas.iam.v1.IAMService/CreateUser":                "POST /api/v1/tenants/{tenant_id}/users/",
	"/quicbaas.iam.v1.IAMService/UpdateUser":                "PUT /api/v1/tenants/{tenant_id}/users/{user_id}",
	"/quicbaas.iam.v1.IAMService/GetUser":                   "GET /api/v1/tenants/{tenant_id}/users/{user_id}",
	"/quicbaas.iam.v1.IAMService/ListUsers":                 "GET /api/v1/tenants/{tenant_id}/users/",
	"/quicbaas.iam.v1.IAMService/DeleteUser":                "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}",
	"/quicbaas.iam.v1.IAMService/ListWebAuthnCredentials":   "GET /api/v1/tenants/{tenant_id}/users/{user_id}/webauthn/credentials/",
	"/quicbaas.iam.v1.IAMService/DeleteWebAuthnCredential":  "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/webauthn/credentials/{credential_id}",
	"/quicbaas.iam.v1.IAMService/DeleteWebAuthnCredentials": "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/webauthn/credentials/",
	"/quicbaas.iam.v1.IAMService/ListUserRoleBindings":      "GET /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings",
	"/quicbaas.iam.v1.IAMService/AddUserRoleBinding":        "POST /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings",
	"/quicbaas.iam.v1.IAMService/RemoveUserRoleBinding":     "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/role-bindings/{role}",
	"/quicbaas.iam.v1.AuditService/QueryAuditEvents":        "GET /api/v1/iam/audit",
	"/quicbaas.iam.v1.AuditService/GetAuditEvent":           "GET /api/v1/iam/audit/{id}",
	"/quicbaas.iam.v1.AuditService/RecordAuditEvent":        "POST /api/v1/iam/audit",
	"/quicbaas.iam.v1.IAMService/ProvisionTenant":           "POST /api/v1/tenants/{tenant_id}/provision",
	"/quicbaas.iam.v1.IAMService/CreateTenant":              "POST /api/v1/tenants/",
	"/quicbaas.iam.v1.IAMService/GetTenant":                 "GET /api/v1/tenants/{tenant_id}",
	"/quicbaas.iam.v1.IAMService/ListTenants":               "GET /api/v1/tenants/",
	"/quicbaas.iam.v1.IAMService/UpdateTenant":              "PUT /api/v1/tenants/{tenant_id}",
	"/quicbaas.iam.v1.IAMService/DeleteTenant":              "DELETE /api/v1/tenants/{tenant_id}",
	"/quicbaas.iam.v1.IAMService/RegisterApp":               "POST /api/v1/tenants/{tenant_id}/apps/",
	"/quicbaas.iam.v1.IAMService/GetApp":                    "GET /api/v1/tenants/{tenant_id}/apps/{client_id}",
	"/quicbaas.iam.v1.IAMService/ListApps":                  "GET /api/v1/tenants/{tenant_id}/apps/",
	"/quicbaas.iam.v1.IAMService/UpdateApp":                 "PUT /api/v1/tenants/{tenant_id}/apps/{client_id}",
	"/quicbaas.iam.v1.IAMService/DeleteApp":                 "DELETE /api/v1/tenants/{tenant_id}/apps/{client_id}",
	"/quicbaas.iam.v1.IAMService/RotateAppSecret":           "POST /api/v1/tenants/{tenant_id}/apps/{client_id}/rotate-secret",
	"/quicbaas.iam.v1.IAMService/CreatePolicy":              "POST /api/v1/tenants/{tenant_id}/policies/",
	"/quicbaas.iam.v1.IAMService/GetPolicy":                 "GET /api/v1/tenants/{tenant_id}/policies/{policy_name}",
	"/quicbaas.iam.v1.IAMService/ListPolicies":              "GET /api/v1/tenants/{tenant_id}/policies/",
	"/quicbaas.iam.v1.IAMService/UpdatePolicy":              "PUT /api/v1/tenants/{tenant_id}/policies/{policy_name}",
	"/quicbaas.iam.v1.IAMService/DeletePolicy":              "DELETE /api/v1/tenants/{tenant_id}/policies/{policy_name}",
	"/quicbaas.iam.v1.IAMService/TestPolicy":                "POST /api/v1/tenants/{tenant_id}/policies/test",
	"/quicbaas.iam.v1.IAMService/ValidatePolicy":            "POST /api/v1/tenants/{tenant_id}/policies/validate",
	"/quicbaas.iam.v1.IAMService/StartImpersonation":        "POST /api/v1/admin/impersonation/start",
	"/quicbaas.iam.v1.IAMService/GrantConsent":              "POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent",
	"/quicbaas.iam.v1.IAMService/WithdrawConsent":           "PUT /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent/{purpose}/withdraw",
	"/quicbaas.iam.v1.IAMService/GetConsent":                "GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consent/{purpose}",
	"/quicbaas.iam.v1.IAMService/ListUserConsents":          "GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/consents",
	"/quicbaas.iam.v1.IAMService/RequestDeletion":           "POST /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion",
	"/quicbaas.iam.v1.IAMService/GetExportStatus":           "GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/export/{export_id}",
	"/quicbaas.iam.v1.IAMService/CancelDeletion":            "DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id}",
	"/quicbaas.iam.v1.IAMService/GetDeletionStatus":         "GET /api/v1/tenants/{tenant_id}/users/{user_id}/gdpr/deletion/{deletion_id}",
	"/quicbaas.iam.v1.FederationService/CreateProvider":     "POST /api/v1/tenants/{tenant_id}/providers/",
	"/quicbaas.iam.v1.FederationService/GetProvider":        "GET /api/v1/tenants/{tenant_id}/providers/{provider_id}",
	"/quicbaas.iam.v1.FederationService/ListProviders":      "GET /api/v1/tenants/{tenant_id}/providers/",
	"/quicbaas.iam.v1.FederationService/UpdateProvider":     "PUT /api/v1/tenants/{tenant_id}/providers/{provider_id}",
	"/quicbaas.iam.v1.FederationService/DeleteProvider":     "DELETE /api/v1/tenants/{tenant_id}/providers/{provider_id}",
	"/quicbaas.iam.v1.FederationService/LinkAccount":        "POST /api/v1/tenants/{tenant_id}/users/{user_id}/links/",
	"/quicbaas.iam.v1.FederationService/GetUserLinks":       "GET /api/v1/tenants/{tenant_id}/users/{user_id}/links/",
	"/quicbaas.iam.v1.SessionService/ListSessions":          "GET /api/v1/iam/sessions",
	"/quicbaas.iam.v1.SessionService/GetSession":            "GET /api/v1/iam/sessions/{id}",
	"/quicbaas.iam.v1.SessionService/RevokeSession":         "DELETE /api/v1/iam/sessions/{id}",
	"/quicbaas.iam.v1.SessionService/RevokeAllSessions":     "DELETE /api/v1/iam/sessions",
	"/quicbaas.iam.v1.SessionService/RevokeOtherSessions":   "POST /api/v1/iam/sessions/revoke-others",
	"/quicbaas.iam.v1.PEPService/Check":                     "POST /api/v1/iam/check",
	"/quicbaas.iam.v1.PEPService/CheckBatch":                "POST /api/v1/iam/check/batch",
	"/quicbaas.iam.v1.IAMService/CreateAdminAssignment":     "POST /api/v1/admin/assignments/",
	"/quicbaas.iam.v1.IAMService/ListAdminAssignments":      "GET /api/v1/admin/assignments/",
	"/quicbaas.iam.v1.IAMService/GetAdminAssignment":        "GET /api/v1/admin/assignments/{assignment_id}",
	"/quicbaas.iam.v1.IAMService/UpdateAdminAssignment":     "PUT /api/v1/admin/assignments/{assignment_id}",
	"/quicbaas.iam.v1.IAMService/DeleteAdminAssignment":     "DELETE /api/v1/admin/assignments/{assignment_id}",
}

// iamGrantWithoutRESTTwin names the mapped iam.proto methods whose grant is
// not their REST twin's, and why.
var iamGrantWithoutRESTTwin = map[string]string{
	"/quicbaas.iam.v1.IAMService/GetUserByUsername":    "no REST route; mirrors the qrdb GetUserByUsername grant",
	"/quicbaas.iam.v1.IAMService/ReconcileRoles":       "REST is tenants:create; see the grpcMethodPermissions comment",
	"/quicbaas.iam.v1.FederationService/UnlinkAccount": "REST is users:update and its handler escalates; see the grpcMethodPermissions comment",
}

// restRouteGoldenGrants reads the frozen REST route permission golden and
// returns its "VERB path" to "resource:action" entries. Lines whose third
// field is not "permission" are skipped.
func restRouteGoldenGrants(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../rest/testdata/route_permissions.golden")
	require.NoError(t, err)
	grants := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 || fields[2] != "permission" {
			continue
		}
		grants[fields[0]+" "+fields[1]] = fields[3]
	}
	require.NotEmpty(t, grants, "the route permission golden has no permission lines")
	return grants
}

// TestIAMProtoMappedMethodsMatchRESTTwin pins that every mapped iam.proto
// method takes exactly the frozen grant of its REST twin, or names why not.
func TestIAMProtoMappedMethodsMatchRESTTwin(t *testing.T) {
	golden := restRouteGoldenGrants(t)
	for _, method := range iamServiceMethodNames(t) {
		perm, mapped := grpcMethodPermissions[method]
		if !mapped {
			continue
		}
		route, isTwin := iamRESTTwinRoutes[method]
		reason, isException := iamGrantWithoutRESTTwin[method]
		if !assert.True(t, isTwin != isException,
			"%s is mapped to %s:%s and must be named in exactly one of iamRESTTwinRoutes and iamGrantWithoutRESTTwin",
			method, perm.resource, perm.action) {
			continue
		}
		if isException {
			assert.NotEmpty(t, reason, "%s names no reason for its grant", method)
			continue
		}
		restGrant, ok := golden[route]
		if !assert.True(t, ok, "%s: REST route %q has no permission line in the golden", method, route) {
			continue
		}
		grpcGrant := perm.resource + ":" + perm.action
		assert.Equal(t, restGrant, grpcGrant,
			"%s takes %s but its REST twin %s takes %s", method, grpcGrant, route, restGrant)
	}
}

// TestIAMProtoTwinTablesNameMappedMethods pins that every entry of the twin
// tables is an iam.proto method and is mapped.
func TestIAMProtoTwinTablesNameMappedMethods(t *testing.T) {
	known := make(map[string]bool)
	for _, method := range iamServiceMethodNames(t) {
		known[method] = true
	}
	for _, table := range []map[string]string{iamRESTTwinRoutes, iamGrantWithoutRESTTwin} {
		for method := range table {
			assert.True(t, known[method], "%s is not a method of iam.proto", method)
			_, mapped := grpcMethodPermissions[method]
			assert.True(t, mapped, "%s is not in grpcMethodPermissions", method)
		}
	}
}
