//go:build rest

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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantUsersPrefix is the URL subtree of the routes that operate on one
// tenant's users: the users themselves, their MFA, GDPR, account links,
// sessions, WebAuthn credentials and role assignments.
const tenantUsersPrefix = "/api/v1/tenants/{tenant_id}/users/"

// TestTenantUserRoutesNeverTakeATenantPermission asserts a policy property of
// the frozen table, not its agreement with a derivation (go-quicbaas#341).
//
// The table once took every route's resource from the first path segment, so
// every route under /tenants/{tenant_id}/users/ inherited "tenants": anyone
// holding tenants:create could issue MFA backup codes and grant roles, and
// tenants:delete reached GDPR deletion and MFA removal. A route in the users
// subtree operates on a user, so it takes a users:* or roles:* grant. Any
// route added there later is held to the same rule.
func TestTenantUserRoutesNeverTakeATenantPermission(t *testing.T) {
	seen := 0
	for key, perm := range frozenRoutePermissions {
		_, pattern, ok := strings.Cut(key, " ")
		if !ok || !strings.HasPrefix(pattern, tenantUsersPrefix) {
			continue
		}
		seen++
		if perm.auth != RouteAuthPermission {
			t.Errorf("route %q is not permission-gated (auth %v)", key, perm.auth)
			continue
		}
		if want, kept := tenantAdminUserRoutes[key]; kept {
			if got := perm.resource + ":" + perm.action; got != want {
				t.Errorf("route %q keeps main's tenant-admin grant %s, got %s", key, want, got)
			}
			continue
		}
		if perm.resource != "users" && perm.resource != "roles" {
			t.Errorf("route %q operates on a user but is gated %s:%s; "+
				"a tenant permission must not reach a user's data or credentials",
				key, perm.resource, perm.action)
		}
	}
	if seen == 0 {
		t.Fatalf("no frozen route under %s; the test asserts nothing", tenantUsersPrefix)
	}
}

// tenantAdminUserRoutes are the user routes that take neither a users:* nor a
// roles:* grant: creating an account link takes its own permission,
// federation:link, and fetching an export record keeps tenants:read.
// Generating backup codes and requesting an export are the tenant's own: they take users:update and
// users:read, and a system caller naming another tenant is refused
// (go-quicbaas#2945).
var tenantAdminUserRoutes = map[string]string{
	"POST " + tenantUsersPrefix + "{user_id}/links/":                          "federation:link",
	"GET " + tenantUsersPrefix + "{user_id}/gdpr/export/{export_id}":          "tenants:read",
	"GET " + tenantUsersPrefix + "{user_id}/gdpr/export/{export_id}/download": "tenants:read",
}

// TestTenantUserPermissionsMatchOtherTransports pins each user-subtree route
// to the grant the same verb carries on MCP (pkg/api/mcp/authz_qrdb.go
// quicbaas_iam_*) and gRPC (pkg/api/grpc/authz_mapping.go), so the transports
// cannot disagree about who may do what (go-quicbaas#341).
func TestTenantUserPermissionsMatchOtherTransports(t *testing.T) {
	const user = tenantUsersPrefix + "{user_id}"
	perm := func(resource, action string) frozenPermission {
		return frozenPermission{auth: RouteAuthPermission, resource: resource, action: action}
	}

	want := map[string]frozenPermission{
		// quicbaas_iam_user_create / _list / _get / _update / _delete.
		"POST " + tenantUsersPrefix: perm("users", "create"),
		"GET " + tenantUsersPrefix:  perm("users", "list"),
		"GET " + user:               perm("users", "read"),
		"PUT " + user:               perm("users", "update"),
		"DELETE " + user:            perm("users", "delete"),

		// quicbaas_iam_user_assign_role / _revoke_role.
		"POST " + user + "/roles":          perm("roles", "assign"),
		"DELETE " + user + "/roles/{role}": perm("roles", "unassign"),

		// quicbaas_iam_session_* (users:read / users:update).
		"GET " + user + "/sessions/":    perm("users", "read"),
		"POST " + user + "/sessions/":   perm("users", "update"),
		"DELETE " + user + "/sessions/": perm("users", "update"),

		// FederationService LinkAccount / GetUserLinks / UnlinkAccount.
		"POST " + user + "/links/":                perm("federation", "link"),
		"GET " + user + "/links/":                 perm("users", "read"),
		"DELETE " + user + "/links/{provider_id}": perm("users", "update"),

		// MFA: reading a user's factors is users:read; enrolling, verifying
		// and issuing backup codes change the user's credentials
		// (users:update); removing a factor is a credential deletion, as
		// WebAuthn credential deletion is on every transport (users:delete).
		"GET " + user + "/mfa/":                          perm("users", "read"),
		"GET " + user + "/mfa/backup-codes":              perm("users", "read"),
		"POST " + user + "/mfa/backup-codes":             perm("users", "update"),
		"POST " + user + "/mfa/enroll":                   perm("users", "update"),
		"POST " + user + "/mfa/verify":                   perm("users", "update"),
		"POST " + user + "/mfa/challenge":                perm("users", "update"),
		"POST " + user + "/mfa/verify-challenge":         perm("users", "update"),
		"DELETE " + user + "/mfa/":                       perm("users", "delete"),
		"DELETE " + user + "/mfa/enroll/{enrollment_id}": perm("users", "delete"),

		// GDPR: requesting an export reads the user's personal data
		// (users:read, the tenant's own admin only, go-quicbaas#2945);
		// fetching one keeps tenants:read; deletion (and cancelling one) is
		// users:delete; consent records are user updates.
		"POST " + user + "/gdpr/export":                     perm("users", "read"),
		"GET " + user + "/gdpr/export/{export_id}":          perm("tenants", "read"),
		"GET " + user + "/gdpr/export/{export_id}/download": perm("tenants", "read"),
		"POST " + user + "/gdpr/deletion":                   perm("users", "delete"),
		"GET " + user + "/gdpr/deletion/{deletion_id}":      perm("users", "read"),
		"DELETE " + user + "/gdpr/deletion/{deletion_id}":   perm("users", "delete"),
		"POST " + user + "/gdpr/consent":                    perm("users", "update"),
		"GET " + user + "/gdpr/consents":                    perm("users", "read"),
		"GET " + user + "/gdpr/consent/{purpose}":           perm("users", "read"),
		"DELETE " + user + "/gdpr/consent/{purpose}":        perm("users", "update"),
		"PUT " + user + "/gdpr/consent/{purpose}/withdraw":  perm("users", "update"),
	}

	for key, expected := range want {
		got, ok := frozenRoutePermissions[key]
		if !ok {
			t.Errorf("route %q has no frozen permission entry", key)
			continue
		}
		if got != expected {
			t.Errorf("route %q is gated %s:%s, want %s:%s (the grant the same verb "+
				"carries on MCP and gRPC)", key, got.resource, got.action,
				expected.resource, expected.action)
		}
	}
}

// fixedGrantAuthorizer allows exactly the permission it holds and records
// what it was asked.
type fixedGrantAuthorizer struct {
	granted string
	asked   []string
}

func (a *fixedGrantAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	if perm != a.granted {
		return &qrdbsdk.PermissionDeniedError{}
	}
	return nil
}

// mountLinkRoute mounts the production account-link create route through
// BindRoute, behind authz deciding the route's own permission, as the unified
// server does before a route's handler runs.
func mountLinkRoute(t *testing.T, authz qrdbsdk.Authorizer, fedMgr *mockFederationManager) http.Handler {
	t.Helper()
	server, _, _, _, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)
	server.service = &mockServiceWithFederation{fedMgr: fedMgr, auditLogger: &mockAuditLogger{}}

	const pattern = tenantUsersPrefix + "{user_id}/links/"
	r := chi.NewRouter()
	mounted := 0
	for _, spec := range Routes() {
		if spec.Method != http.MethodPost || spec.Pattern != pattern {
			continue
		}
		bound := server.BindRoute(spec)
		r.Method(spec.Method, spec.Pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			identity := qrdbsdk.IdentityFromContext(req.Context())
			if err := authz.Authorize(req.Context(), identity, spec.Resource, spec.Action); err != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			bound.ServeHTTP(w, req)
		}))
		mounted++
	}
	require.Equal(t, 1, mounted, "expected the account-link create route in the production table")
	return r
}

// TestLinkAccountREST_PermissionTable pins who may create an account link
// over REST: the holder of federation:link alone, whether the target is the
// caller's own account or another.
func TestLinkAccountREST_PermissionTable(t *testing.T) {
	callers := []struct {
		name    string
		granted string
		allowed bool
	}{
		{"user", "users:read", false},
		{"user manager", "users:update", false},
		{"administrator", string(quicbaaspermission.FederationLink), true},
		{"tenants:create only", "tenants:create", false},
	}
	targets := map[string]string{"own account": "30001", "another account": "30002"}
	for _, caller := range callers {
		for target, userID := range targets {
			t.Run(caller.name+"/"+target, func(t *testing.T) {
				fedMgr := newMockFederationManager()
				authz := &fixedGrantAuthorizer{granted: caller.granted}
				router := mountLinkRoute(t, authz, fedMgr)

				req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/acme/users/"+userID+"/links/",
					strings.NewReader(`{"provider_id":"okta","access_token":"tok"}`))
				req.Header.Set("Content-Type", "application/json")
				req = req.WithContext(qrdbsdk.WithIdentity(tenantctx.WithTenant(req.Context(), "acme"),
					&qrdbsdk.Identity{Subject: "30001", TenantID: "acme"}))
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)

				assert.Equal(t, []string{string(quicbaaspermission.FederationLink)}, authz.asked)
				if caller.allowed {
					require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
					assert.Equal(t, "tok", fedMgr.linkAccountToken, "the link reaches the manager")
					return
				}
				require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				assert.Empty(t, fedMgr.linkAccountToken, "a refused caller must not reach the manager")
			})
		}
	}
}
