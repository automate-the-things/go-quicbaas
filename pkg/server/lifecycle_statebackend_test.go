//go:build rest && !integration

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

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// stateBackendTestServer is a node whose object-storage service is objects
// and whose catalog runs on kv.
func stateBackendTestServer(t *testing.T, objects service.ObjectStorageService, kv catalog.KV) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.config = &config.Config{}
	srv.quicBaaSService = &mocks.MockQuicBaaS{
		ObjectStorageServiceFunc: func() service.ObjectStorageService { return objects },
	}
	srv.catalogKV = kv
	return srv
}

// wiredStateRouter builds srv's REST server as the node builds it, and
// mounts that server's state routes on a bare chi router, as the unified
// server mounts them, with no authorization in front. The state backend is
// whatever buildRESTServer installed.
func wiredStateRouter(t *testing.T, srv *Server) http.Handler {
	t.Helper()
	restServer, err := srv.buildRESTServer()
	require.NoError(t, err)

	router := chi.NewRouter()
	for _, spec := range restapi.ModuleRoutes() {
		if spec.Pattern == "/api/v1/state/{name}" {
			router.MethodFunc(spec.Method, spec.Pattern, spec.Handler(restServer))
		}
	}
	return router
}

// verifiedClientTLS is the connection state of a client whose certificate
// the listener verified.
func verifiedClientTLS() *tls.ConnectionState {
	return &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
}

func lockState(h http.Handler, tenant, name, id string) *httptest.ResponseRecorder {
	body := `{"ID":"` + id + `","Operation":"OperationTypeApply"}`
	req := httptest.NewRequest("LOCK", "/api/v1/state/"+name, strings.NewReader(body))
	req = req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), tenant))
	req.TLS = verifiedClientTLS()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestStateBackendHandler_Wired proves the node serves the state backend
// at /api/v1/state/{name}, with its locks in the catalog's KV and each
// request in its authenticated tenant: a held lock answers 423 with the
// holder's lock info, the record is in the catalog KV, and another tenant's
// state of the same name has a lock of its own.
func TestStateBackendHandler_Wired(t *testing.T) {
	kv := catalog.NewMemoryKV()
	router := wiredStateRouter(t, stateBackendTestServer(t, &mocks.MockObjectStorageService{}, kv))

	rec := lockState(router, "tenant-a", "prod", "apply-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = lockState(router, "tenant-a", "prod", "apply-2")
	require.Equal(t, http.StatusLocked, rec.Code, rec.Body.String())
	var holder struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &holder), rec.Body.String())
	require.Equal(t, "apply-1", holder.ID)

	raw, err := kv.Get(t.Context(), []byte("statebackend/lock/tenant-a/prod"))
	require.NoError(t, err, "the lock record is not in the catalog KV")
	require.Contains(t, string(raw), "apply-1")

	rec = lockState(router, "tenant-b", "prod", "apply-3")
	require.Equal(t, http.StatusOK, rec.Code, "tenant-b's state must not be locked by tenant-a: %s", rec.Body.String())
}

// TestStateBackendHandler_NoLockAfterCatalogStops proves a node whose
// catalog has shut down grants no lock, though its REST server still
// answers: LOCK is refused with 503 and leaves no record in the KV.
func TestStateBackendHandler_NoLockAfterCatalogStops(t *testing.T) {
	kv := catalog.NewMemoryKV()
	srv := stateBackendTestServer(t, &mocks.MockObjectStorageService{}, kv)
	router := wiredStateRouter(t, srv)
	storage, err := catalog.NewKVStorage(catalog.NewMemoryKV())
	require.NoError(t, err)
	srv.catalogManager, err = catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: storage, Logger: logger.NewAdapter(srv.logger)})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, lockState(router, "tenant-a", "before", "apply-1").Code)

	require.NoError(t, srv.stopCatalogManager())

	rec := lockState(router, "tenant-a", "prod", "apply-2")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	for _, key := range []string{"statebackend/lock/tenant-a/prod", "statebackend/guard/tenant-a/prod"} {
		_, err := kv.Get(t.Context(), []byte(key))
		var missing *catalog.KVKeyNotFoundError
		require.ErrorAs(t, err, &missing, key)
	}
}

// TestStateBackendTenant_IsTheAuthenticatedOne proves the tenant of a state
// request is the one its context was authenticated in: the X-Tenant-ID
// header names no tenant, and a request with none is refused.
func TestStateBackendTenant_IsTheAuthenticatedOne(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/state/prod", nil)
	req.Header.Set("X-Tenant-ID", "tenant-b")
	_, err := stateBackendTenant(req)
	require.Error(t, err, "a request with no authenticated tenant must be refused")

	tenant, err := stateBackendTenant(req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), "tenant-a")))
	require.NoError(t, err)
	require.Equal(t, "tenant-a", tenant)
}

// TestStateBackendHandler_NotServedWithoutObjectStorageOrCatalog proves a
// node without its object-storage service or its catalog leaves the state
// routes answering 503.
func TestStateBackendHandler_NotServedWithoutObjectStorageOrCatalog(t *testing.T) {
	for name, srv := range map[string]*Server{
		"no object storage": stateBackendTestServer(t, nil, catalog.NewMemoryKV()),
		"no catalog":        stateBackendTestServer(t, &mocks.MockObjectStorageService{}, nil),
	} {
		h, err := srv.buildStateBackendHandler()
		require.NoError(t, err, name)
		require.Nil(t, h, name)

		rec := lockState(wiredStateRouter(t, srv), "tenant-a", "prod", "apply-1")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s: %s", name, rec.Body.String())
	}
}

// fileLogger is a logger at info level that writes JSON lines to a file it
// returns the path of.
func fileLogger(t *testing.T) (*logger.Logger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "node.log")
	log, err := logger.New(logger.LogConfig{Level: "info", Format: "json", Output: "file", File: path})
	require.NoError(t, err)
	return log, path
}

// TestStateBackendHandler_NotServedIsLogged proves a node that serves no
// state backend says so: a warning when object storage is enabled but its
// service or catalog is not running, and an info line, no warning, when the
// node is configured without object storage.
func TestStateBackendHandler_NotServedIsLogged(t *testing.T) {
	for name, tc := range map[string]struct {
		enabled bool
		level   string
	}{
		"object storage enabled":     {enabled: true, level: `"level":"WARN"`},
		"object storage not enabled": {enabled: false, level: `"level":"INFO"`},
	} {
		srv := stateBackendTestServer(t, nil, catalog.NewMemoryKV())
		var path string
		srv.logger, path = fileLogger(t)
		srv.config.ObjectStorage.Enabled = tc.enabled

		rec := lockState(wiredStateRouter(t, srv), "tenant-a", "prod", "apply-1")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s: %s", name, rec.Body.String())

		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var found bool
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "state backend not served") {
				require.False(t, found, "%s: more than one line: %s", name, raw)
				found = true
				require.Contains(t, line, tc.level, name)
			}
		}
		require.True(t, found, "%s: no not-served line in %s", name, raw)
	}
}

// TestStateBackendHandler_ServerErrorIsLogged proves the node passes its
// logger to the state backend: a GET the object store fails answers 500
// with only the status text, and the node's log holds the cause.
func TestStateBackendHandler_ServerErrorIsLogged(t *testing.T) {
	objects := &mocks.MockObjectStorageService{
		GetObjectFunc: func(context.Context, *service.GetObjectRequest) (*service.GetObjectResponse, error) {
			return nil, errors.New("catalog lookup: kv detail")
		},
	}
	srv := stateBackendTestServer(t, objects, catalog.NewMemoryKV())
	var path string
	srv.logger, path = fileLogger(t)

	rec := stateRequest(wiredStateRouter(t, srv), "tenant-a", http.MethodGet, "prod", "")
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "kv detail")

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(raw), "catalog lookup: kv detail", "the node's log does not hold the cause")
}

// stateRequest sends one request for the state name in tenant through h.
func stateRequest(h http.Handler, tenant, method, name, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/v1/state/"+name, rd)
	req = req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), tenant))
	req.TLS = verifiedClientTLS()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestStateBackendHandler_MissingStateIs404OnRealCatalog builds what a node
// with object storage enabled and no backend configured builds, on a real
// memory qrdb node and its real catalog KV: a state never stored answers
// 404, a stored one answers its bytes, and another tenant's state of that
// name is still absent.
func TestStateBackendHandler_MissingStateIs404OnRealCatalog(t *testing.T) {
	node := buildMemoryStandaloneNode(t)
	t.Cleanup(func() { closeBindingTestNode(t, node) })
	srv := standaloneServer(t, node, config.ServerModeStandalone)
	srv.config.ObjectStorage.Enabled = true

	require.NoError(t, srv.startCatalogManager())
	// Cleanups run last-in first-out: these run before the node closes.
	t.Cleanup(func() { require.NoError(t, srv.stopCatalogManager()) })
	t.Cleanup(func() { require.NoError(t, srv.stopBackendManager()) })
	t.Cleanup(func() { require.NoError(t, srv.stopWorkerManager()) })
	require.NotNil(t, srv.catalogKV)

	resolver, err := srv.newObjectStoreResolver()
	require.NoError(t, err)
	objects, err := service.NewObjectStorageService(srv.catalogManager, srv.backendManager, resolver, srv.workerManager, logger.NewAdapter(srv.logger))
	require.NoError(t, err)
	srv.quicBaaSService = &mocks.MockQuicBaaS{
		ObjectStorageServiceFunc: func() service.ObjectStorageService { return objects },
	}
	router := wiredStateRouter(t, srv)

	const state = `{"version":4,"serial":1}`
	rec := stateRequest(router, "tenant-a", http.MethodGet, "prod", "")
	require.Equal(t, http.StatusNotFound, rec.Code, "GET of a never-stored state: %s", rec.Body.String())

	rec = stateRequest(router, "tenant-a", http.MethodPost, "prod", state)
	require.Equal(t, http.StatusOK, rec.Code, "POST: %s", rec.Body.String())

	rec = stateRequest(router, "tenant-a", http.MethodGet, "prod", "")
	require.Equal(t, http.StatusOK, rec.Code, "GET of the stored state: %s", rec.Body.String())
	require.Equal(t, state, rec.Body.String())

	rec = stateRequest(router, "tenant-b", http.MethodGet, "prod", "")
	require.Equal(t, http.StatusNotFound, rec.Code, "another tenant's GET: %s", rec.Body.String())
}
