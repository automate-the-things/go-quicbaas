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
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestListTenants tests the ListTenants handler.
func TestListTenants(t *testing.T) {
	t.Run("tenant manager not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with limit and offset query params", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?limit=50&offset=10", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Should fail because tenant manager is not available
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with invalid limit", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?limit=invalid", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Invalid limit is ignored, should continue to tenant manager check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with invalid offset", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?offset=invalid", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Invalid offset is ignored, should continue to tenant manager check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with limit exceeding max", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?limit=5000", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Limit exceeding 1000 is ignored, should continue to tenant manager check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with negative offset", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?offset=-5", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Negative offset is ignored, should continue to tenant manager check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with zero limit", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants?limit=0", nil)
		w := httptest.NewRecorder()

		handler.ListTenants(w, req)

		// Zero limit is ignored, should continue to tenant manager check
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})
}

// TestCreateTenant tests the CreateTenant handler.
func TestCreateTenant(t *testing.T) {
	t.Run("invalid JSON body", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader("{invalid"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid JSON body")
	})

	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		body := `{"id":"","name":"test"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("missing tenant name", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		body := `{"id":"tenant-123","name":""}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant name is required")
	})

	t.Run("tenant manager not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		body := `{"id":"tenant-123","name":"Test Tenant"}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with optional settings and quotas", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		body := `{"id":"tenant-123","name":"Test Tenant","settings":{"enabled":true},"quotas":{"maxUsers":100}}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.CreateTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})
}

// TestGetTenant tests the GetTenant handler.
func TestGetTenant(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/", nil)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()

		handler.GetTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("tenant manager not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/tenant-123", nil)
		// Bind the caller to the tenant it names, so the tenant guard passes.
		req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-123"), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()

		handler.GetTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})
}

// catalogTenantManager records the tenant bound on the context the handler
// passes to GetTenant. The handler passes the caller's own context; the
// storage layer, not the handler, selects the system tenant catalog.
type catalogTenantManager struct {
	iam.TenantManager
	calls     int
	seenBound string
}

func (m *catalogTenantManager) GetTenant(ctx context.Context, tenantID string) (*iam.Tenant, error) {
	m.calls++
	m.seenBound, _ = tenantctx.Lookup(ctx)
	return &iam.Tenant{ID: tenantID, Name: tenantID}, nil
}

type catalogTenantService struct {
	*testutil.MockQuicBaaS
	tenants *catalogTenantManager
}

func (s *catalogTenantService) GetTenantManager(context.Context) (TenantManager, error) {
	return s.tenants, nil
}

func TestGetTenant_ScopeGuardPassesTheCallerContext(t *testing.T) {
	newHandler := func(t *testing.T) (*IAMHandler, *catalogTenantManager) {
		t.Helper()
		log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
		require.NoError(t, err)
		tenants := &catalogTenantManager{}
		cfg := DefaultConfig()
		cfg.Address = ":0"
		server, err := NewServer(&catalogTenantService{
			MockQuicBaaS: testutil.NewMockQuicBaaS(),
			tenants:      tenants,
		}, cfg, log)
		require.NoError(t, err)
		t.Cleanup(func() { _ = server.Close() })
		return NewIAMHandler(IAMHandlerDependencies{Server: server}), tenants
	}
	get := func(h *IAMHandler, bind func(context.Context) context.Context, named string) *httptest.ResponseRecorder {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", named)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tenants/"+named, nil)
		ctx := req.Context()
		if bind != nil {
			ctx = bind(ctx)
		}
		req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		h.GetTenant(w, req)
		return w
	}
	acme := func(ctx context.Context) context.Context { return tenantctx.WithTenant(ctx, "acme") }
	bodyID := func(t *testing.T, w *httptest.ResponseRecorder) string {
		t.Helper()
		var got struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got), w.Body.String())
		return got.ID
	}

	t.Run("tenant caller reads its own tenant with its own binding", func(t *testing.T) {
		h, tenants := newHandler(t)
		w := get(h, acme, "acme")
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "acme", bodyID(t, w))
		assert.Equal(t, 1, tenants.calls)
		assert.Equal(t, "acme", tenants.seenBound)
	})

	t.Run("tenant caller naming another tenant is refused", func(t *testing.T) {
		h, tenants := newHandler(t)
		w := get(h, acme, "other")
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Equal(t, 0, tenants.calls)
	})

	t.Run("unbound caller is refused", func(t *testing.T) {
		h, tenants := newHandler(t)
		w := get(h, nil, "acme")
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Equal(t, 0, tenants.calls)
	})

	t.Run("system caller names any tenant", func(t *testing.T) {
		h, tenants := newHandler(t)
		w := get(h, tenantctx.WithSystem, "acme")
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "acme", bodyID(t, w))
		assert.Equal(t, 1, tenants.calls)
		assert.Equal(t, tenantctx.SystemTenantID, tenants.seenBound)
	})
}

// TestUpdateTenant tests the UpdateTenant handler.
func TestUpdateTenant(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")

		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/", strings.NewReader(`{}`))
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("invalid JSON body", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123", strings.NewReader("{invalid"))
		req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-123"), chi.RouteCtxKey, rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "invalid JSON body")
	})

	t.Run("tenant manager not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		body := `{"name":"Updated Tenant"}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123", strings.NewReader(body))
		req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-123"), chi.RouteCtxKey, rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})

	t.Run("with all optional fields", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		body := `{"name":"Updated Tenant","settings":{"enabled":false},"quotas":{"maxUsers":200}}`
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant-123", strings.NewReader(body))
		req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-123"), chi.RouteCtxKey, rctx))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		handler.UpdateTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})
}

// TestDeleteTenant tests the DeleteTenant handler.
func TestDeleteTenant(t *testing.T) {
	t.Run("missing tenant ID", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "")

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/", nil)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()

		handler.DeleteTenant(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "tenant ID is required")
	})

	t.Run("tenant manager not available", func(t *testing.T) {
		handler, _, cleanup := setupIAMHandler(t)
		defer cleanup()

		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant-123")

		req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant-123", nil)
		req = req.WithContext(context.WithValue(tenantctx.WithTenant(req.Context(), "tenant-123"), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()

		handler.DeleteTenant(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "tenant manager not available")
	})
}
