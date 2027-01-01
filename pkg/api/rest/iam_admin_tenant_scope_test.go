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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// asSystemCaller binds the system tenant as the caller's tenant: the platform
// administrator the delegated-admin routes serve.
func asSystemCaller(req *http.Request) *http.Request {
	return req.WithContext(tenantctx.WithSystem(req.Context()))
}

// TestAdminRoutes_TenantScope pins #2745 on REST: a caller of one tenant can
// neither create, read, change, delete nor list an admin assignment that
// reaches another tenant, nor check permissions or impersonate there, and an
// unbound caller tenant is refused. A system caller keeps every tenant.
func TestAdminRoutes_TenantScope(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	seed := func(t *testing.T) (*IAMHandler, *iam.AdminManager, *iam.AdminAssignment, *iam.AdminAssignment) {
		t.Helper()
		handler, mockSvc := newTestIAMHandler(t)
		mgr := mockSvc.adminManager
		own, err := mgr.CreateAssignment(ctx, iam.CreateAdminAssignmentOptions{
			UserID: 61001, AdminRole: iam.AdminRoleTenantAdmin, TenantIDs: []string{"tenant_a"}, GrantedBy: "admin",
		})
		require.NoError(t, err)
		other, err := mgr.CreateAssignment(ctx, iam.CreateAdminAssignmentOptions{
			UserID: 61002, AdminRole: iam.AdminRoleTenantAdmin, TenantIDs: []string{"tenant_b"}, GrantedBy: "admin",
		})
		require.NoError(t, err)
		return handler, mgr, own, other
	}
	createBody := func(t *testing.T, tenantIDs []string) []byte {
		t.Helper()
		body, err := json.Marshal(iam.CreateAdminAssignmentOptions{
			UserID: 61003, AdminRole: iam.AdminRoleTenantAdmin, TenantIDs: tenantIDs, GrantedBy: "tenant_a-admin",
		})
		require.NoError(t, err)
		return body
	}

	t.Run("create naming another tenant is refused", func(t *testing.T) {
		handler, mgr, _, _ := seed(t)
		for name, tenants := range map[string][]string{
			"other tenant":  {"tenant_b"},
			"own and other": {"tenant_a", "tenant_b"},
			"system scope":  nil,
		} {
			rr := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/assignments", bytes.NewReader(createBody(t, tenants)))
			handler.CreateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
			assert.Equal(t, http.StatusForbidden, rr.Code, "%s: %s", name, rr.Body.String())
		}
		list, err := mgr.ListAssignments(ctx, iam.ListAdminAssignmentsOptions{UserID: 61003})
		require.NoError(t, err)
		assert.Empty(t, list, "a refused create must store nothing")
	})

	t.Run("create in own tenant is allowed", func(t *testing.T) {
		handler, _, _, _ := seed(t)
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/assignments", bytes.NewReader(createBody(t, []string{"tenant_a"})))
		handler.CreateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	})

	t.Run("tenant caller granting super_admin is refused, on create and update", func(t *testing.T) {
		handler, mgr, own, _ := seed(t)
		body, err := json.Marshal(iam.CreateAdminAssignmentOptions{
			UserID: 61003, AdminRole: iam.AdminRoleSuperAdmin, TenantIDs: []string{"tenant_a"}, GrantedBy: "tenant_a-admin",
		})
		require.NoError(t, err)
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/assignments", bytes.NewReader(body))
		handler.CreateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
		list, err := mgr.ListAssignments(ctx, iam.ListAdminAssignmentsOptions{UserID: 61003})
		require.NoError(t, err)
		assert.Empty(t, list, "a refused create must store nothing")

		rr = httptest.NewRecorder()
		req = withChiParams(httptest.NewRequest(http.MethodPut, "/x", bytes.NewReader([]byte(`{"admin_role": "super_admin"}`))),
			map[string]string{"assignment_id": own.ID})
		handler.UpdateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
		after, err := mgr.GetAssignment(ctx, own.ID)
		require.NoError(t, err)
		assert.NotEqual(t, iam.AdminRoleSuperAdmin, after.AdminRole)
	})

	t.Run("create with no caller tenant is refused", func(t *testing.T) {
		handler, _, _, _ := seed(t)
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/assignments", bytes.NewReader(createBody(t, []string{"tenant_a"})))
		handler.CreateAdminAssignment(rr, req)
		assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	})

	t.Run("system caller creates in any tenant", func(t *testing.T) {
		handler, _, _, _ := seed(t)
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/assignments", bytes.NewReader(createBody(t, []string{"tenant_b"})))
		handler.CreateAdminAssignment(rr, asSystemCaller(req))
		assert.Equal(t, http.StatusCreated, rr.Code, rr.Body.String())
	})

	t.Run("get, update and delete of another tenant's assignment answer not found", func(t *testing.T) {
		handler, mgr, own, other := seed(t)

		rr := httptest.NewRecorder()
		req := withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"assignment_id": other.ID})
		handler.GetAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusNotFound, rr.Code, "get: %s", rr.Body.String())

		rr = httptest.NewRecorder()
		req = withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"assignment_id": own.ID})
		handler.GetAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusOK, rr.Code, "own get: %s", rr.Body.String())

		rr = httptest.NewRecorder()
		req = withChiParams(httptest.NewRequest(http.MethodPut, "/x", bytes.NewReader([]byte(`{"active": false}`))),
			map[string]string{"assignment_id": other.ID})
		handler.UpdateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusNotFound, rr.Code, "update: %s", rr.Body.String())

		rr = httptest.NewRecorder()
		req = withChiParams(httptest.NewRequest(http.MethodPut, "/x", bytes.NewReader([]byte(`{"tenant_ids": ["tenant_b"]}`))),
			map[string]string{"assignment_id": own.ID})
		handler.UpdateAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, "moving an own assignment to another tenant: %s", rr.Body.String())

		rr = httptest.NewRecorder()
		req = withChiParams(httptest.NewRequest(http.MethodDelete, "/x", nil), map[string]string{"assignment_id": other.ID})
		handler.DeleteAdminAssignment(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusNotFound, rr.Code, "delete: %s", rr.Body.String())

		stored, err := mgr.GetAssignment(ctx, other.ID)
		require.NoError(t, err, "a refused delete must leave the assignment")
		assert.True(t, stored.Active, "a refused update must leave the assignment")
		stored, err = mgr.GetAssignment(ctx, own.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"tenant_a"}, stored.TenantIDs)
	})

	t.Run("list is confined to the caller's tenant", func(t *testing.T) {
		handler, _, own, _ := seed(t)

		rr := httptest.NewRecorder()
		handler.ListAdminAssignments(rr, asTenantCaller(httptest.NewRequest(http.MethodGet, "/api/v1/admin/assignments", nil), "tenant_a"))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var resp struct {
			Assignments []iam.AdminAssignment `json:"assignments"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		require.Len(t, resp.Assignments, 1)
		assert.Equal(t, own.ID, resp.Assignments[0].ID)

		rr = httptest.NewRecorder()
		handler.ListAdminAssignments(rr, asTenantCaller(httptest.NewRequest(http.MethodGet, "/api/v1/admin/assignments?tenant_id=tenant_b", nil), "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

		rr = httptest.NewRecorder()
		req := withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"user_id": "61002"})
		handler.GetUserAssignments(rr, asTenantCaller(req, "tenant_a"))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.Empty(t, resp.Assignments, "another tenant's assignment leaked through the user listing")
	})

	t.Run("permission check and impersonation in another tenant are refused", func(t *testing.T) {
		handler, mgr, _, _ := seed(t)
		// A grant the system made over both tenants: it must not carry a
		// tenant_a caller into tenant_b.
		_, err := mgr.CreateAssignment(ctx, iam.CreateAdminAssignmentOptions{
			UserID: 61004, AdminRole: iam.AdminRoleSuperAdmin, TenantIDs: []string{"tenant_a", "tenant_b"},
			Permissions: []iam.AdminPermission{iam.PermUserImpersonate}, GrantedBy: "system",
		})
		require.NoError(t, err)

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/check-permission",
			bytes.NewReader([]byte(`{"user_id": "61002", "permission": "user:read", "tenant_id": "tenant_b"}`)))
		handler.CheckAdminPermission(rr, asTenantCaller(req, "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, "check: %s", rr.Body.String())

		rr = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/impersonation/start",
			bytes.NewReader([]byte(`{"target_user_id": "70001", "tenant_id": "tenant_b", "reason": "debug"}`)))
		handler.StartImpersonation(rr, asTenantCaller(req.WithContext(ctxWithTestUser(req.Context(), 61004, "tenant_a")), "tenant_a"))
		assert.Equal(t, http.StatusForbidden, rr.Code, "impersonate: %s", rr.Body.String())

		// The same caller still impersonates in its own tenant.
		rr = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/impersonation/start",
			bytes.NewReader([]byte(`{"target_user_id": "70001", "tenant_id": "tenant_a", "reason": "debug"}`)))
		handler.StartImpersonation(rr, asTenantCaller(req.WithContext(ctxWithTestUser(req.Context(), 61004, "tenant_a")), "tenant_a"))
		assert.Equal(t, http.StatusOK, rr.Code, "own-tenant impersonate: %s", rr.Body.String())
	})
}

// seedRESTAssignment stores an assignment through the unscoped call, the
// way boot does.
func seedRESTAssignment(t *testing.T, mgr *iam.AdminManager, userID uint64, tenant string) *iam.AdminAssignment {
	t.Helper()
	a, err := mgr.CreateAssignment(tenantctx.WithSystem(context.Background()), iam.CreateAdminAssignmentOptions{
		UserID:    userID,
		AdminRole: iam.AdminRoleUserAdmin,
		TenantIDs: []string{tenant},
		GrantedBy: "admin",
	})
	require.NoError(t, err)
	return a
}

// assignmentTenantRequest builds a request bound to tenant with the given chi URL
// params.
func assignmentTenantRequest(method, path string, body []byte, tenant string, params map[string]string) *http.Request {
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	return req.WithContext(tenantctx.WithTenant(ctx, tenant))
}

func TestAdminAssignmentTenantScope_GetOtherTenantNotFound(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	other := seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_1")
	own := seedRESTAssignment(t, mockSvc.adminManager, 50002, "tenant_2")

	rr := httptest.NewRecorder()
	handler.GetAdminAssignment(rr, assignmentTenantRequest("GET", "/api/v1/admin/assignments/"+other.ID, nil, "tenant_2",
		map[string]string{"assignment_id": other.ID}))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	rr = httptest.NewRecorder()
	handler.GetAdminAssignment(rr, assignmentTenantRequest("GET", "/api/v1/admin/assignments/"+own.ID, nil, "tenant_2",
		map[string]string{"assignment_id": own.ID}))
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAdminAssignmentTenantScope_UpdateOtherTenantNotFound(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	other := seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_1")
	own := seedRESTAssignment(t, mockSvc.adminManager, 50002, "tenant_2")

	role := iam.AdminRoleAuditAdmin
	body, err := json.Marshal(iam.UpdateAdminAssignmentOptions{AdminRole: &role})
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	handler.UpdateAdminAssignment(rr, assignmentTenantRequest("PUT", "/api/v1/admin/assignments/"+other.ID, body, "tenant_2",
		map[string]string{"assignment_id": other.ID}))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	after, err := mockSvc.adminManager.GetAssignment(tenantctx.WithSystem(context.Background()), other.ID)
	require.NoError(t, err)
	assert.Equal(t, iam.AdminRoleUserAdmin, after.AdminRole)

	rr = httptest.NewRecorder()
	handler.UpdateAdminAssignment(rr, assignmentTenantRequest("PUT", "/api/v1/admin/assignments/"+own.ID, body, "tenant_2",
		map[string]string{"assignment_id": own.ID}))
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAdminAssignmentTenantScope_DeleteOtherTenantNotFound(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	other := seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_1")
	own := seedRESTAssignment(t, mockSvc.adminManager, 50002, "tenant_2")

	rr := httptest.NewRecorder()
	handler.DeleteAdminAssignment(rr, assignmentTenantRequest("DELETE", "/api/v1/admin/assignments/"+other.ID, nil, "tenant_2",
		map[string]string{"assignment_id": other.ID}))
	assert.Equal(t, http.StatusNotFound, rr.Code)

	_, err := mockSvc.adminManager.GetAssignment(tenantctx.WithSystem(context.Background()), other.ID)
	require.NoError(t, err)

	rr = httptest.NewRecorder()
	handler.DeleteAdminAssignment(rr, assignmentTenantRequest("DELETE", "/api/v1/admin/assignments/"+own.ID, nil, "tenant_2",
		map[string]string{"assignment_id": own.ID}))
	assert.Equal(t, http.StatusNoContent, rr.Code)
}

func TestAdminAssignmentTenantScope_CreateForOtherTenantForbidden(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)

	body, err := json.Marshal(iam.CreateAdminAssignmentOptions{
		UserID:    50001,
		AdminRole: iam.AdminRoleUserAdmin,
		TenantIDs: []string{"tenant_1"},
		GrantedBy: "tenant_2_admin",
	})
	require.NoError(t, err)

	rr := httptest.NewRecorder()
	handler.CreateAdminAssignment(rr, assignmentTenantRequest("POST", "/api/v1/admin/assignments", body, "tenant_2", nil))
	assert.Equal(t, http.StatusForbidden, rr.Code)

	all, err := mockSvc.adminManager.ListAssignments(tenantctx.WithSystem(context.Background()), iam.ListAdminAssignmentsOptions{})
	require.NoError(t, err)
	assert.Empty(t, all)
}

func TestAdminAssignmentTenantScope_ListOnlyCallerTenant(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_1")
	own := seedRESTAssignment(t, mockSvc.adminManager, 50002, "tenant_2")

	rr := httptest.NewRecorder()
	handler.ListAdminAssignments(rr, assignmentTenantRequest("GET", "/api/v1/admin/assignments", nil, "tenant_2", nil))
	require.Equal(t, http.StatusOK, rr.Code)

	var resp struct {
		Assignments []iam.AdminAssignment `json:"assignments"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.Len(t, resp.Assignments, 1)
	assert.Equal(t, own.ID, resp.Assignments[0].ID)
}

func TestAdminAssignmentTenantScope_UserAssignmentsOmitOtherTenant(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_1")
	own := seedRESTAssignment(t, mockSvc.adminManager, 50001, "tenant_2")

	rr := httptest.NewRecorder()
	handler.GetUserAssignments(rr, assignmentTenantRequest("GET", "/api/v1/admin/users/50001/assignments", nil, "tenant_2",
		map[string]string{"user_id": "50001"}))
	require.Equal(t, http.StatusOK, rr.Code)

	var resp struct {
		Assignments []iam.AdminAssignment `json:"assignments"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.Len(t, resp.Assignments, 1)
	assert.Equal(t, own.ID, resp.Assignments[0].ID)
}
