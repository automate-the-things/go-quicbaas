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

// seedTenantAssignment creates an assignment scoped to tenantID through the
// manager in the system tenant, as an operator would.
func seedTenantAssignment(t *testing.T, mockSvc *mockQuicBaaSWithAdmin, userID uint64, tenantID string) *iam.AdminAssignment {
	t.Helper()
	created, err := mockSvc.adminManager.CreateAssignment(tenantctx.WithSystem(context.Background()), iam.CreateAdminAssignmentOptions{
		UserID:    userID,
		AdminRole: iam.AdminRoleTenantAdmin,
		TenantIDs: []string{tenantID},
		GrantedBy: "admin",
	})
	require.NoError(t, err)
	return created
}

// tenantAssignmentRequest builds a request bound to tenantID, with the
// assignment_id route parameter set when assignmentID is not empty.
func tenantAssignmentRequest(t *testing.T, method, target, tenantID, assignmentID string, body interface{}) *http.Request {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	if assignmentID != "" {
		rctx.URLParams.Add("assignment_id", assignmentID)
	}
	ctx := tenantctx.WithTenant(req.Context(), tenantID)
	return req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
}

// systemAssignment reads an assignment back in the system tenant.
func systemAssignment(t *testing.T, mockSvc *mockQuicBaaSWithAdmin, id string) *iam.AdminAssignment {
	t.Helper()
	got, err := mockSvc.adminManager.GetAssignment(tenantctx.WithSystem(context.Background()), id)
	require.NoError(t, err)
	require.NotNil(t, got)
	return got
}

func TestUpdateAdminAssignment_CrossTenantIsNotFound(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	created := seedTenantAssignment(t, mockSvc, 50123, "tenant-b")

	req := tenantAssignmentRequest(t, "PUT", "/api/v1/admin/assignments/"+created.ID, "tenant-a", created.ID,
		map[string]interface{}{"admin_role": string(iam.AdminRoleUserAdmin), "active": false})
	rr := httptest.NewRecorder()
	handler.UpdateAdminAssignment(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
	assert.NotContains(t, rr.Body.String(), created.ID)

	got := systemAssignment(t, mockSvc, created.ID)
	assert.Equal(t, iam.AdminRoleTenantAdmin, got.AdminRole)
	assert.Equal(t, []string{"tenant-b"}, got.TenantIDs)
	assert.Equal(t, created.Active, got.Active)
}

func TestDeleteAdminAssignment_CrossTenantIsNotFound(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	created := seedTenantAssignment(t, mockSvc, 50124, "tenant-b")

	req := tenantAssignmentRequest(t, "DELETE", "/api/v1/admin/assignments/"+created.ID, "tenant-a", created.ID, nil)
	rr := httptest.NewRecorder()
	handler.DeleteAdminAssignment(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
	assert.NotContains(t, rr.Body.String(), created.ID)

	got := systemAssignment(t, mockSvc, created.ID)
	assert.Equal(t, created.ID, got.ID)
	assert.Equal(t, []string{"tenant-b"}, got.TenantIDs)
}

func TestAdminAssignment_SameTenantUpdateAndDelete(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	created := seedTenantAssignment(t, mockSvc, 50125, "tenant-a")

	req := tenantAssignmentRequest(t, "PUT", "/api/v1/admin/assignments/"+created.ID, "tenant-a", created.ID,
		map[string]interface{}{"admin_role": string(iam.AdminRoleUserAdmin)})
	rr := httptest.NewRecorder()
	handler.UpdateAdminAssignment(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var updated iam.AdminAssignment
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &updated))
	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, iam.AdminRoleUserAdmin, updated.AdminRole)
	assert.Equal(t, iam.AdminRoleUserAdmin, systemAssignment(t, mockSvc, created.ID).AdminRole)

	req = tenantAssignmentRequest(t, "DELETE", "/api/v1/admin/assignments/"+created.ID, "tenant-a", created.ID, nil)
	rr = httptest.NewRecorder()
	handler.DeleteAdminAssignment(rr, req)

	assert.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
}

func TestCreateAdminAssignment_OtherTenantIsForbidden(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)

	req := tenantAssignmentRequest(t, "POST", "/api/v1/admin/assignments", "tenant-a", "",
		map[string]interface{}{
			"user_id":    "50126",
			"admin_role": string(iam.AdminRoleTenantAdmin),
			"tenant_ids": []string{"tenant-b"},
			"granted_by": "admin",
		})
	rr := httptest.NewRecorder()
	handler.CreateAdminAssignment(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	all, err := mockSvc.adminManager.ListAssignments(tenantctx.WithSystem(context.Background()),
		iam.ListAdminAssignmentsOptions{Limit: 1000})
	require.NoError(t, err)
	assert.Empty(t, all)
}

func TestUpdateAdminAssignment_RescopeToOtherTenantIsForbidden(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	created := seedTenantAssignment(t, mockSvc, 50127, "tenant-a")

	req := tenantAssignmentRequest(t, "PUT", "/api/v1/admin/assignments/"+created.ID, "tenant-a", created.ID,
		map[string]interface{}{"tenant_ids": []string{"tenant-b"}})
	rr := httptest.NewRecorder()
	handler.UpdateAdminAssignment(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())

	got := systemAssignment(t, mockSvc, created.ID)
	assert.Equal(t, []string{"tenant-a"}, got.TenantIDs)
	assert.Equal(t, iam.AdminRoleTenantAdmin, got.AdminRole)
}

func TestListAdminAssignments_OnlyCallerTenant(t *testing.T) {
	handler, mockSvc := newTestIAMHandler(t)
	inA := seedTenantAssignment(t, mockSvc, 50128, "tenant-a")
	inB := seedTenantAssignment(t, mockSvc, 50129, "tenant-b")

	req := tenantAssignmentRequest(t, "GET", "/api/v1/admin/assignments", "tenant-a", "", nil)
	rr := httptest.NewRecorder()
	handler.ListAdminAssignments(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var resp struct {
		Assignments []iam.AdminAssignment `json:"assignments"`
		Total       int                   `json:"total"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, 1, resp.Total)
	require.Len(t, resp.Assignments, 1)
	assert.Equal(t, inA.ID, resp.Assignments[0].ID)
	assert.NotContains(t, rr.Body.String(), inB.ID)

	req = tenantAssignmentRequest(t, "GET", "/api/v1/admin/assignments?tenant_id=tenant-b", "tenant-a", "", nil)
	rr = httptest.NewRecorder()
	handler.ListAdminAssignments(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	assert.NotContains(t, rr.Body.String(), inB.ID)
}
