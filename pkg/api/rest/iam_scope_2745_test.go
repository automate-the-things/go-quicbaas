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
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// asSystemCaller binds the system tenant to r, the caller every delegated
// admin assignment route requires (go-quicbaas#2745).
func asSystemCaller(r *http.Request) *http.Request {
	return r.WithContext(tenantctx.WithSystem(r.Context()))
}

// TestIAMHandler_UpdateUserRolesRequiresRolesAssign pins go-quicbaas#2745 on
// REST: an update that changes a user's roles, an emptied list included,
// needs roles:assign in the target tenant, as a create naming roles does; an
// update naming no roles asks for nothing more.
func TestIAMHandler_UpdateUserRolesRequiresRolesAssign(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		authz     *roleAssignAuthorizer
		wantCode  int
		wantRoles []string
		decided   bool
	}{
		{name: "roles:assign denied", body: `{"roles":["role-auditor"]}`, authz: &roleAssignAuthorizer{}, wantCode: http.StatusForbidden, decided: true},
		{name: "emptying roles denied", body: `{"roles":[]}`, authz: &roleAssignAuthorizer{}, wantCode: http.StatusForbidden, decided: true},
		{name: "no authorizer wired", body: `{"roles":["role-auditor"]}`, wantCode: http.StatusServiceUnavailable},
		{name: "roles:assign granted", body: `{"roles":["role-auditor"]}`, authz: &roleAssignAuthorizer{grantRolesAssign: true}, wantCode: http.StatusOK, wantRoles: []string{"role-auditor"}, decided: true},
		{name: "no roles named", body: `{"name":"Renamed"}`, authz: &roleAssignAuthorizer{}, wantCode: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
			t.Cleanup(cleanup)
			ctx := context.Background()
			require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "tenant1", Name: "Tenant 1"}))
			require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-auditor", TenantID: "tenant1", Name: "auditor"}))
			require.NoError(t, memStorage.CreateUser(ctx, &iam.User{
				ID: 11, TenantID: "tenant1", Email: "user1@example.com", Name: "User 1", Roles: []string{"role-viewer"},
			}))
			if tc.authz != nil {
				server.SetBarrierScopeAuthorizer(tc.authz)
			}

			req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant1/users/11", bytes.NewReader([]byte(tc.body)))
			req = req.WithContext(qrdbsdk.WithIdentity(req.Context(),
				&qrdbsdk.Identity{Subject: "updater", TenantID: "tenant1"}))
			req = withChiParams(req, map[string]string{"tenant_id": "tenant1", "user_id": "11"})
			w := httptest.NewRecorder()

			handler.UpdateUser(w, req)

			require.Equal(t, tc.wantCode, w.Code, "body: %s", w.Body.String())
			stored, err := memStorage.GetUser(ctx, "tenant1", 11)
			require.NoError(t, err)
			if tc.wantRoles != nil {
				assert.Equal(t, tc.wantRoles, stored.Roles)
			} else {
				assert.Equal(t, []string{"role-viewer"}, stored.Roles, "a refused or roleless update keeps the roles")
			}
			if tc.authz == nil {
				return
			}
			assign := roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant1"}
			if tc.decided {
				assert.Contains(t, tc.authz.made(), assign)
			} else {
				assert.NotContains(t, tc.authz.made(), assign, "an update naming no roles must not ask roles:assign")
			}
		})
	}
}

// TestIAMHandler_AdminAssignmentsAreSystemOnly pins go-quicbaas#2745 on REST:
// delegated admin assignments span tenants, so every assignment route and
// the permission check refuse a tenant's caller with 403 before the admin
// manager is reached, and a caller with no tenant bound too. A system caller
// passes the guard (here reaching the unwired manager's 500).
func TestIAMHandler_AdminAssignmentsAreSystemOnly(t *testing.T) {
	h, cl := setupDeepHandler(t, &mockServiceWithAdmin91{QuicBaaS: testutil.NewMockQuicBaaS()})
	defer cl()

	routes := []struct {
		name   string
		method string
		body   string
		params map[string]string
		call   func(http.ResponseWriter, *http.Request)
	}{
		{"create", http.MethodPost, `{"user_id":"50001","admin_role":"super_admin","tenant_ids":["globex"]}`, nil, h.CreateAdminAssignment},
		{"list", http.MethodGet, "", nil, h.ListAdminAssignments},
		{"get", http.MethodGet, "", map[string]string{"assignment_id": "a1"}, h.GetAdminAssignment},
		{"update", http.MethodPut, `{"tenant_ids":["globex"]}`, map[string]string{"assignment_id": "a1"}, h.UpdateAdminAssignment},
		{"delete", http.MethodDelete, "", map[string]string{"assignment_id": "a1"}, h.DeleteAdminAssignment},
		{"user assignments", http.MethodGet, "", map[string]string{"user_id": "50001"}, h.GetUserAssignments},
		{"check permission", http.MethodPost, `{"user_id":"50001","permission":"user:impersonate","tenant_id":"globex"}`, nil, h.CheckAdminPermission},
	}
	request := func(method, body string, params map[string]string, ctx context.Context) *http.Request {
		r := httptest.NewRequest(method, "/api/v1/admin/x", strings.NewReader(body)).WithContext(ctx)
		if params != nil {
			r = withChiParams(r, params)
		}
		return r
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			rt.call(w, request(rt.method, rt.body, rt.params, tenantctx.WithTenant(context.Background(), "acme")))
			assert.Equal(t, http.StatusForbidden, w.Code, "a tenant caller: %s", w.Body.String())

			w = httptest.NewRecorder()
			rt.call(w, request(rt.method, rt.body, rt.params, context.Background()))
			assert.Equal(t, http.StatusForbidden, w.Code, "no tenant bound: %s", w.Body.String())

			w = httptest.NewRecorder()
			rt.call(w, request(rt.method, rt.body, rt.params, tenantctx.WithSystem(context.Background())))
			assert.NotEqual(t, http.StatusForbidden, w.Code, "a system caller passes the guard: %s", w.Body.String())
		})
	}
}
