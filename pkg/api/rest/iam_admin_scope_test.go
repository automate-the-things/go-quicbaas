//go:build rest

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

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// adminSystemRequest is a delegated-admin request from a system-tenant
// caller, the platform operator, which administers every tenant.
func adminSystemRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	return req.WithContext(tenantctx.WithSystem(req.Context()))
}

// adminTenantRequest is a delegated-admin request from a caller in tenant,
// with the chi URL params given as name, value pairs.
func adminTenantRequest(tenant, method, target string, body []byte, params ...string) *http.Request {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	rctx := chi.NewRouteContext()
	for i := 0; i+1 < len(params); i += 2 {
		rctx.URLParams.Add(params[i], params[i+1])
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	if tenant != "" {
		ctx = tenantctx.WithTenant(ctx, tenant)
	}
	return req.WithContext(ctx)
}

// seedAdminScopeRecords stores one admin assignment in each of tenant_a and
// tenant_b and one running impersonation session in each.
func seedAdminScopeRecords(t *testing.T, mgr *iam.AdminManager) (assignA, assignB *iam.AdminAssignment, sessA, sessB *iam.ImpersonationSession) {
	t.Helper()
	ctx := context.Background()
	seed := func(user uint64, tenant string) (*iam.AdminAssignment, *iam.ImpersonationSession) {
		a, err := mgr.CreateAssignment(ctx, iam.CreateAdminAssignmentOptions{
			UserID:      user,
			AdminRole:   iam.AdminRoleTenantAdmin,
			TenantIDs:   []string{tenant},
			Permissions: []iam.AdminPermission{iam.PermUserRead, iam.PermUserImpersonate},
			GrantedBy:   "system",
		})
		require.NoError(t, err)
		sess, err := mgr.StartImpersonation(ctxWithTestUser(ctx, user, tenant), &iam.StartImpersonationOptions{
			TargetUserID: user + 1,
			TenantID:     tenant,
			Reason:       "support ticket",
			Duration:     time.Hour,
		})
		require.NoError(t, err)
		return a, sess
	}
	assignA, sessA = seed(61100, "tenant_a")
	assignB, sessB = seed(62100, "tenant_b")
	return assignA, assignB, sessA, sessB
}

// TestAdminRoutes_CrossTenantAssignmentRefused pins that a tenant_a
// administrator cannot read, change or revoke tenant_b's admin assignment,
// and that the record is left as it was. Each by-ID lookup answers 404, as
// a missing record does.
func TestAdminRoutes_CrossTenantAssignmentRefused(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	mgr := mockSvc.adminManager
	assignA, assignB, _, _ := seedAdminScopeRecords(t, mgr)

	t.Run("get", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.GetAdminAssignment(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/assignments/"+assignB.ID, nil, "assignment_id", assignB.ID))
		assert.Equal(t, http.StatusNotFound, rr.Code)
		assert.NotContains(t, rr.Body.String(), assignB.ID)
	})

	t.Run("update", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{"active": false})
		rr := httptest.NewRecorder()
		handler.UpdateAdminAssignment(rr, adminTenantRequest("tenant_a", "PUT", "/api/v1/admin/assignments/"+assignB.ID, body, "assignment_id", assignB.ID))
		assert.Equal(t, http.StatusNotFound, rr.Code)
		stored, err := mgr.GetAssignment(context.Background(), assignB.ID)
		require.NoError(t, err)
		assert.True(t, stored.Active, "a cross-tenant update changed tenant_b's assignment")
	})

	t.Run("delete", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.DeleteAdminAssignment(rr, adminTenantRequest("tenant_a", "DELETE", "/api/v1/admin/assignments/"+assignB.ID, nil, "assignment_id", assignB.ID))
		assert.Equal(t, http.StatusNotFound, rr.Code)
		_, err := mgr.GetAssignment(context.Background(), assignB.ID)
		assert.NoError(t, err, "a cross-tenant delete revoked tenant_b's assignment")
	})

	t.Run("own tenant is reached", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.GetAdminAssignment(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/assignments/"+assignA.ID, nil, "assignment_id", assignA.ID))
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("update cannot widen an own assignment to another tenant", func(t *testing.T) {
		body, _ := json.Marshal(map[string]interface{}{"tenant_ids": []string{"tenant_a", "tenant_b"}})
		rr := httptest.NewRecorder()
		handler.UpdateAdminAssignment(rr, adminTenantRequest("tenant_a", "PUT", "/api/v1/admin/assignments/"+assignA.ID, body, "assignment_id", assignA.ID))
		assert.Equal(t, http.StatusForbidden, rr.Code)
		stored, err := mgr.GetAssignment(context.Background(), assignA.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"tenant_a"}, stored.TenantIDs)
	})

	t.Run("system caller reaches every tenant", func(t *testing.T) {
		req := adminTenantRequest("", "GET", "/api/v1/admin/assignments/"+assignB.ID, nil, "assignment_id", assignB.ID)
		req = req.WithContext(tenantctx.WithSystem(req.Context()))
		rr := httptest.NewRecorder()
		handler.GetAdminAssignment(rr, req)
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("no tenant in context is refused", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.GetAdminAssignment(rr, adminTenantRequest("", "GET", "/api/v1/admin/assignments/"+assignA.ID, nil, "assignment_id", assignA.ID))
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})
}

// TestAdminRoutes_CreateAssignmentOutsideTenantRefused pins that a tenant
// administrator cannot grant admin rights in another tenant, nor in the
// system tenant's scope (an empty tenant_ids), and that nothing is stored.
func TestAdminRoutes_CreateAssignmentOutsideTenantRefused(t *testing.T) {
	cases := []struct {
		name    string
		tenants []string
		want    int
	}{
		{"another tenant", []string{"tenant_b"}, http.StatusForbidden},
		{"own and another tenant", []string{"tenant_a", "tenant_b"}, http.StatusForbidden},
		{"system scope", nil, http.StatusForbidden},
		{"own tenant", []string{"tenant_a"}, http.StatusCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, mockSvc := newTestIAMHandler(t)
			body, _ := json.Marshal(iam.CreateAdminAssignmentOptions{
				UserID:      63100,
				AdminRole:   iam.AdminRoleTenantAdmin,
				TenantIDs:   tc.tenants,
				Permissions: []iam.AdminPermission{iam.PermUserRead},
				GrantedBy:   "tenant_a_admin",
			})
			rr := httptest.NewRecorder()
			handler.CreateAdminAssignment(rr, adminTenantRequest("tenant_a", "POST", "/api/v1/admin/assignments", body))
			assert.Equal(t, tc.want, rr.Code)

			stored, err := mockSvc.adminManager.ListAssignments(context.Background(), iam.ListAdminAssignmentsOptions{UserID: 63100})
			require.NoError(t, err)
			if tc.want == http.StatusCreated {
				assert.Len(t, stored, 1)
			} else {
				assert.Empty(t, stored, "a refused create stored an assignment")
			}
		})
	}
}

// TestAdminRoutes_ListsKeepToCallerTenant pins that the assignment and
// impersonation listings answer a tenant administrator with its own tenant's
// records only, and refuse a filter naming another tenant.
func TestAdminRoutes_ListsKeepToCallerTenant(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	assignA, assignB, sessA, sessB := seedAdminScopeRecords(t, mockSvc.adminManager)

	t.Run("assignments", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ListAdminAssignments(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/assignments", nil))
		require.Equal(t, http.StatusOK, rr.Code)
		assert.Contains(t, rr.Body.String(), assignA.ID)
		assert.NotContains(t, rr.Body.String(), assignB.ID)
	})

	t.Run("assignments filtered by another tenant", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ListAdminAssignments(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/assignments?tenant_id=tenant_b", nil))
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.NotContains(t, rr.Body.String(), assignB.ID)
	})

	t.Run("user assignments", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.GetUserAssignments(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/users/62100/assignments", nil, "user_id", "62100"))
		require.Equal(t, http.StatusOK, rr.Code)
		assert.NotContains(t, rr.Body.String(), assignB.ID)
	})

	t.Run("impersonations", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ListImpersonations(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/impersonation", nil))
		require.Equal(t, http.StatusOK, rr.Code)
		assert.Contains(t, rr.Body.String(), sessA.ID)
		assert.NotContains(t, rr.Body.String(), sessB.ID)
	})

	t.Run("active impersonations of another tenant's admin", func(t *testing.T) {
		rr := httptest.NewRecorder()
		handler.ListActiveImpersonations(rr, adminTenantRequest("tenant_a", "GET", "/api/v1/admin/users/62100/impersonations", nil, "user_id", "62100"))
		require.Equal(t, http.StatusOK, rr.Code)
		assert.NotContains(t, rr.Body.String(), sessB.ID)
	})
}

// TestAdminRoutes_CrossTenantImpersonationEndRefused pins that a tenant_a
// administrator cannot end tenant_b's impersonation session, which keeps
// running.
func TestAdminRoutes_CrossTenantImpersonationEndRefused(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	_, _, sessA, sessB := seedAdminScopeRecords(t, mockSvc.adminManager)

	rr := httptest.NewRecorder()
	handler.EndImpersonation(rr, adminTenantRequest("tenant_a", "POST", "/api/v1/admin/impersonation/"+sessB.ID+"/end", nil, "session_id", sessB.ID))
	assert.Equal(t, http.StatusNotFound, rr.Code)
	stored, err := mockSvc.adminManager.GetImpersonationSession(context.Background(), sessB.ID)
	require.NoError(t, err)
	assert.Nil(t, stored.EndedAt, "a cross-tenant end stopped tenant_b's session")

	rr = httptest.NewRecorder()
	handler.EndImpersonation(rr, adminTenantRequest("tenant_a", "POST", "/api/v1/admin/impersonation/"+sessA.ID+"/end", nil, "session_id", sessA.ID))
	assert.Equal(t, http.StatusOK, rr.Code)
}

// TestAdminRoutes_CheckPermissionOutsideTenantRefused pins that a tenant
// administrator cannot ask about another tenant's, or the system tenant's,
// admin permissions.
func TestAdminRoutes_CheckPermissionOutsideTenantRefused(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	seedAdminScopeRecords(t, mockSvc.adminManager)

	for _, tc := range []struct {
		tenant string
		want   int
	}{
		{"tenant_b", http.StatusForbidden},
		{"", http.StatusForbidden},
		{"tenant_a", http.StatusOK},
	} {
		body, _ := json.Marshal(iam.AdminCheckRequest{UserID: 62100, Permission: iam.PermUserRead, TenantID: tc.tenant})
		rr := httptest.NewRecorder()
		handler.CheckAdminPermission(rr, adminTenantRequest("tenant_a", "POST", "/api/v1/admin/check-permission", body))
		assert.Equal(t, tc.want, rr.Code, "tenant_id %q", tc.tenant)
	}
}
