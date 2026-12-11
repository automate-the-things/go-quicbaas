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
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qbconfig "github.com/jeremyhahn/go-quicbaas/pkg/config"
	qblogger "github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newIsolationObjectStorageREST builds the real ObjectStorageService over a
// real catalog and an in-memory backend.
func newIsolationObjectStorageREST(t *testing.T) service.ObjectStorageService {
	t.Helper()

	log, err := qblogger.New(qblogger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "objstore-isolation"})
	require.NoError(t, err)
	logAdapter := qblogger.NewAdapter(log)

	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	cat, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage, Logger: logAdapter})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cat.Close() })

	bm, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = bm.Close() })
	require.NoError(t, bm.RegisterBackend("primary", &catalog.BackendConfig{
		Type:    "memory",
		Enabled: true,
		Default: true,
		Tier:    catalog.TierHot,
		Region:  "us-east-1",
	}))

	resolver := qbconfig.NewObjectStoreResolver(&qbconfig.ObjectStoreFullConfig{
		Defaults: qbconfig.ObjectStoreDefaults{PrimaryBackend: "primary", ValueThreshold: 1024, Compression: "none"},
	}, nil)

	svc, err := service.NewObjectStorageService(cat, bm, resolver, nil, logAdapter)
	require.NoError(t, err)
	return svc
}

// isoREST serves one request as the bound caller tenant, naming
// tenantHeader in X-Tenant-ID when it is non-empty.
func isoREST(t *testing.T, router http.Handler, caller, method, path, tenantHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if tenantHeader != "" {
		req.Header.Set("X-Tenant-ID", tenantHeader)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(tenantctx.WithTenant(req.Context(), caller)))
	return rec
}

func TestObjectStorageREST_TenantIsolation(t *testing.T) {
	svc := newIsolationObjectStorageREST(t)
	const key = "docs:b/secret.txt"

	_, err := svc.PutObject(tenantctx.WithTenant(context.Background(), "tenant-b"), &service.PutObjectRequest{
		Key:   key,
		Value: []byte("tenant-b data"),
	})
	require.NoError(t, err)

	s := newTestObjectStorageServer(svc)
	r := chi.NewRouter()
	r.Get("/api/v1/objects", s.HandleListObjects)
	r.Get("/api/v1/objects/by-tenant/{tenant}", s.HandleListByTenant)
	r.Get("/api/v1/objects/*", s.HandleGetObject)
	r.Delete("/api/v1/objects/*", s.HandleDeleteObject)

	// tenant-a reading tenant-b's key resolves into tenant-a's own namespace.
	rec := isoREST(t, r, "tenant-a", http.MethodGet, "/api/v1/objects/"+key, "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	// Naming tenant-b explicitly is refused.
	rec = isoREST(t, r, "tenant-a", http.MethodGet, "/api/v1/objects/"+key, "tenant-b")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// tenant-a's list sees none of tenant-b's keys.
	rec = isoREST(t, r, "tenant-a", http.MethodGet, "/api/v1/objects", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list service.ListObjectsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Empty(t, list.Objects)

	// Listing by tenant-b is refused.
	rec = isoREST(t, r, "tenant-a", http.MethodGet, "/api/v1/objects/by-tenant/tenant-b", "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// tenant-a deleting tenant-b's key finds nothing.
	rec = isoREST(t, r, "tenant-a", http.MethodDelete, "/api/v1/objects/"+key, "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	// The owner's object survives.
	rec = isoREST(t, r, "tenant-b", http.MethodGet, "/api/v1/objects/"+key, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "tenant-b data", rec.Body.String())
}
