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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestListRoles tests the ListRoles handler.
func TestListRoles(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants//roles", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("with limit and offset query params", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?limit=50&offset=10", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Should fail because identity store is not available
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with invalid limit", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?limit=invalid", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Invalid limit is ignored, should continue to identity store check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with invalid offset", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?offset=invalid", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Invalid offset is ignored, should continue to identity store check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with limit exceeding max", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?limit=5000", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Limit exceeding 1000 is ignored, should continue to identity store check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with negative offset", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?offset=-5", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Negative offset is ignored, should continue to identity store check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with zero limit", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles?limit=0", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		// Zero limit is ignored, should continue to identity store check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("identity store not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.ListRoles(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})
}

// TestCreateRole tests the CreateRole handler.
func TestCreateRole(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants//roles", strings.NewReader(`{}`))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("invalid JSON body", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant-123/roles", strings.NewReader("{invalid"))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid JSON body")
	})

	t.Run("missing role name", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		body := `{"name":""}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant-123/roles", strings.NewReader(body))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "role name is required")
	})

	t.Run("identity store not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		body := `{"name":"admin","description":"Admin role","permissions":["read","write"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant-123/roles", strings.NewReader(body))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with optional fields", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		body := `{"id":"role-123","name":"admin","description":"Admin role","permissions":["read","write"],"attributes":{"level":"high"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant-123/roles", strings.NewReader(body))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})
}

// TestGetRole tests the GetRole handler.
func TestGetRole(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants//roles/role-123", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.GetRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("missing role ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles/", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.GetRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "role ID is required")
	})

	t.Run("identity store not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123/roles/role-123", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.GetRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})
}


// TestGetRoleByName reads a role by its name through the chi router: the
// caller's own role is found, and another tenant's role name answers exactly
// as a name that does not exist, naming neither that tenant nor its role.
func TestGetRoleByName(t *testing.T) {
	server, _, memStorage, handler, cleanup := setupIAMTestServer(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "acme", Name: "Acme"}))
	require.NoError(t, memStorage.CreateTenant(ctx, &iam.Tenant{ID: "globex", Name: "Globex"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-acme", TenantID: "acme", Name: "acme-ops"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-globex", TenantID: "globex", Name: "globex-ops"}))
	require.NoError(t, memStorage.CreateRole(ctx, &iam.Role{ID: "role-slash", TenantID: "acme", Name: "ops/read"}))

	router := chi.NewRouter()
	router.Route("/api/v1/tenants/{tenant_id}/roles", func(r chi.Router) {
		r.Get("/by-name/{name}", func(w http.ResponseWriter, r *http.Request) {
			handler.GetRoleByName(w, withRoleAssignCallerIn(server, r, "acme"))
		})
		r.Get("/{role_id}", func(w http.ResponseWriter, r *http.Request) {
			handler.GetRole(w, withRoleAssignCallerIn(server, r, "acme"))
		})
	})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/tenants/acme/roles/by-name/"+path, nil))
		return w
	}
	type errorBody struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	refusal := func(t *testing.T, w *httptest.ResponseRecorder, asked string) errorBody {
		t.Helper()
		require.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
		body := w.Body.String()
		assert.NotContains(t, strings.ReplaceAll(body, asked, "<name>"), "globex")
		assert.NotContains(t, body, "role-globex")
		var e errorBody
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e))
		e.Error = strings.ReplaceAll(e.Error, asked, "<name>")
		e.ErrorDescription = strings.ReplaceAll(e.ErrorDescription, asked, "<name>")
		return e
	}

	t.Run("own role", func(t *testing.T) {
		w := get("acme-ops")
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var role iam.Role
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &role))
		assert.Equal(t, "role-acme", role.ID)
		assert.Equal(t, "acme-ops", role.Name)
	})

	t.Run("other tenant's role answers as a missing one", func(t *testing.T) {
		other := refusal(t, get("globex-ops"), "globex-ops")
		missing := refusal(t, get("no-such-role"), "no-such-role")
		assert.NotEmpty(t, missing.Error)
		assert.Equal(t, missing, other)
	})

	t.Run("escaped slash in the name", func(t *testing.T) {
		w := get("ops%2Fread")
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var role iam.Role
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &role))
		assert.Equal(t, "role-slash", role.ID)
	})

	t.Run("empty name", func(t *testing.T) {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "acme")
		rctx.URLParams.Add("name", "")
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/acme/roles/by-name/", nil)
		req = withRoleAssignCallerIn(server, req, "acme")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()

		handler.GetRoleByName(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
		assert.Contains(t, w.Body.String(), "role name is required")
	})
}

// TestUpdateRole tests the UpdateRole handler.
func TestUpdateRole(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants//roles/role-123", strings.NewReader(`{}`))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("missing role ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "")

		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123/roles/", strings.NewReader(`{}`))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "role ID is required")
	})

	t.Run("invalid JSON body", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123/roles/role-123", strings.NewReader("{invalid"))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid JSON body")
	})

	t.Run("identity store not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "role-123")

		body := `{"name":"updated-admin"}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123/roles/role-123", strings.NewReader(body))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})

	t.Run("with all optional fields", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "role-123")

		body := `{"name":"updated-admin","description":"Updated description","permissions":["read"],"attributes":{"key":"value"}}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123/roles/role-123", strings.NewReader(body))
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})
}

// TestDeleteRole tests the DeleteRole handler.
func TestDeleteRole(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants//roles/role-123", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.DeleteRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("missing role ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "")

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant-123/roles/", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.DeleteRole(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "role ID is required")
	})

	t.Run("identity store not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")
		rctx.URLParams.Add("role_id", "role-123")

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant-123/roles/role-123", nil)
		req = req.WithContext(callerRouteContext(req.Context(), rctx))
		w := httptest.NewRecorder()

		handler.DeleteRole(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "identity store not available")
	})
}
