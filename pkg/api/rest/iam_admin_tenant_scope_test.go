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
