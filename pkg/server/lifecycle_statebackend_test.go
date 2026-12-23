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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// stateBackendTestServer is a node whose object-storage service is objects
// and whose catalog runs on kv.
func stateBackendTestServer(t *testing.T, objects service.ObjectStorageService, kv catalog.KV) *Server {
	t.Helper()
	srv := newTestServer(t)
	srv.quicBaaSService = &mocks.MockQuicBaaS{
		ObjectStorageServiceFunc: func() service.ObjectStorageService { return objects },
	}
	srv.catalogKV = kv
	return srv
}

// wiredStateRouter wires srv's state backend into a REST server and mounts
// that server's state routes on a bare chi router, as the unified server
// mounts them, with no authorization in front.
func wiredStateRouter(t *testing.T, srv *Server) http.Handler {
	t.Helper()
	restServer, err := restapi.NewServer(testutil.NewMockQuicBaaS(), restapi.DefaultConfig(), srv.logger)
	require.NoError(t, err)
	srv.wireStateBackend(restServer)

	router := chi.NewRouter()
	for _, spec := range restapi.ModuleRoutes() {
		if spec.Pattern == "/api/v1/state/{name}" {
			router.MethodFunc(spec.Method, spec.Pattern, spec.Handler(restServer))
		}
	}
	return router
}

func lockState(h http.Handler, tenant, name, id string) *httptest.ResponseRecorder {
	body := `{"ID":"` + id + `","Operation":"OperationTypeApply"}`
	req := httptest.NewRequest(restapi.MethodLock, "/api/v1/state/"+name, strings.NewReader(body))
	req = req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), tenant))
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
