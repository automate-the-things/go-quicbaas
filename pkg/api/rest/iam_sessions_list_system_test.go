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

//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestListSessions_SystemTenantCaller: a caller of the system tenant that
// names a tenant or a user is refused as forbidden, which is what sends the
// SDK on to the tenant's own route. One that names nobody is a bad request.
// The session manager is asked in neither case.
func TestListSessions_SystemTenantCaller(t *testing.T) {
	const (
		forbidden = "lists only the sessions of a tenant's own user"
		noTenant  = "tenant ID is required"
	)
	for _, tenant := range []struct{ name, id string }{
		{"empty tenant", ""},
		{"system tenant", qrdbsdk.SystemTenantID},
	} {
		for _, tc := range []struct {
			name        string
			query       string
			wantStatus  int
			wantMessage string
		}{
			{"tenant and user", "?tenant_id=t1&user_id=30001", http.StatusForbidden, forbidden},
			{"tenant only", "?tenant_id=t1", http.StatusForbidden, forbidden},
			{"user only", "?user_id=30001", http.StatusForbidden, forbidden},
			{"the caller itself", "?user_id=10123", http.StatusForbidden, forbidden},
			{"nobody", "", http.StatusBadRequest, noTenant},
			{"empty values", "?tenant_id=&user_id=", http.StatusBadRequest, noTenant},
			{"limit only", "?limit=5", http.StatusBadRequest, noTenant},
		} {
			t.Run(tenant.name+"/"+tc.name, func(t *testing.T) {
				mgr := &mockSessionManager{sessions: []*iam.SessionExt{{ID: "s1", UserID: 30001, TenantID: "t1"}}}
				handler, cleanup := setupHandlerWithService(t,
					&mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())})
				defer cleanup()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions"+tc.query, nil).
					WithContext(ctxWithTestSubject(tenantctx.WithSystem(context.Background()), "10123", tenant.id))
				w := httptest.NewRecorder()

				handler.ListSessions(w, req)

				require.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
				assert.Contains(t, w.Body.String(), tc.wantMessage)
				assert.Zero(t, mgr.listedUserID, "the session manager must not be asked")
			})
		}
	}
}

// TestListSessions_UnauthenticatedCallerNamingAnIdentity: without a login the
// answer stays 401, whatever the query names.
func TestListSessions_UnauthenticatedCallerNamingAnIdentity(t *testing.T) {
	mgr := &mockSessionManager{}
	handler, cleanup := setupHandlerWithService(t,
		&mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())})
	defer cleanup()
	w := httptest.NewRecorder()

	handler.ListSessions(w, httptest.NewRequest(http.MethodGet, "/api/v1/iam/sessions?tenant_id=t1&user_id=30001", nil))

	require.Equal(t, http.StatusUnauthorized, w.Code, "body: %s", w.Body.String())
	assert.Zero(t, mgr.listedUserID, "the session manager must not be asked")
}

// TestSessionListRoutes_SystemTenantCaller drives the two production routes
// that the SDK's List calls in turn. The caller's own route refuses a
// system-tenant caller that names a user. The named user's route decides
// with users:read, and serves only users of the caller's own tenant.
func TestSessionListRoutes_SystemTenantCaller(t *testing.T) {
	const userRoute = tenantUsersPrefix + "{user_id}/sessions/"
	for _, tc := range []struct {
		name           string
		granted        string
		tenant         string
		wantUserStatus int
		wantListed     uint64
	}{
		{"with users:read", "users:read", qrdbsdk.SystemTenantID, http.StatusOK, 30001},
		{"without users:read", "users:list", qrdbsdk.SystemTenantID, http.StatusForbidden, 0},
		{"with users:read, another tenant's user", "users:read", "acme", http.StatusForbidden, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &mockSessionManager{sessions: []*iam.SessionExt{{ID: "s1", UserID: 30001, TenantID: tc.tenant}}}
			handler, cleanup := setupHandlerWithService(t,
				&mockServiceWithSessions{QuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr, oidc: newLogoutOIDCProvider(t, iam.NewMemoryStorage())})
			defer cleanup()
			authz := &fixedGrantAuthorizer{granted: tc.granted}
			router := chi.NewRouter()
			mounted := 0
			for _, spec := range Routes() {
				if spec.Method != http.MethodGet || (spec.Pattern != "/api/v1/iam/sessions" && spec.Pattern != userRoute) {
					continue
				}
				bound := handler.server.BindRoute(spec)
				router.Method(spec.Method, spec.Pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if spec.Auth == RouteAuthPermission &&
						authz.Authorize(r.Context(), qrdbsdk.IdentityFromContext(r.Context()), spec.Resource, spec.Action) != nil {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					bound.ServeHTTP(w, r)
				}))
				mounted++
			}
			require.Equal(t, 2, mounted, "expected both session list routes in the production table")
			get := func(target string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, target, nil)
				r = r.WithContext(qrdbsdk.WithIdentity(tenantctx.WithSystem(r.Context()), systemAdminIdentity(t)))
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w
			}

			self := get("/api/v1/iam/sessions?tenant_id=" + tc.tenant + "&user_id=30001")
			require.Equal(t, http.StatusForbidden, self.Code, "body: %s", self.Body.String())
			assert.Contains(t, self.Body.String(), "lists only the sessions of a tenant's own user")
			assert.Empty(t, authz.asked, "the caller's own route asks for no permission")
			assert.Zero(t, mgr.listedUserID, "a refused caller must not reach the session manager")

			user := get("/api/v1/tenants/" + tc.tenant + "/users/30001/sessions/")
			require.Equal(t, tc.wantUserStatus, user.Code, "body: %s", user.Body.String())
			assert.Equal(t, []string{"users:read"}, authz.asked)
			assert.Equal(t, tc.wantListed, mgr.listedUserID)
			if tc.wantUserStatus == http.StatusOK {
				assert.Contains(t, user.Body.String(), `"id":"s1"`)
			}
		})
	}
}
