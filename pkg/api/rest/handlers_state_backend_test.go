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
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
)

const stateBackendTestPattern = "/api/v1/state/{name}"

// stateStub records, for each request it sees, the method, the state name
// StateBackendName reads and the tenant StateBackendTenant resolves.
type stateStub struct {
	mu   sync.Mutex
	seen []string
}

func (s *stateStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tenant, err := StateBackendTenant(r)
	if err != nil {
		tenant = "<none>"
	}
	s.mu.Lock()
	s.seen = append(s.seen, r.Method+" "+StateBackendName(r)+" "+tenant)
	s.mu.Unlock()
	w.WriteHeader(stubStatus)
}

func (s *stateStub) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) == 0 {
		return ""
	}
	return s.seen[len(s.seen)-1]
}

// moduleRouter mounts the state routes of ModuleRoutes on a bare chi
// router, as go-qrdb's route registry mounts them (pkg/apimodule
// RegisterHTTP), with no authorization in front.
func moduleRouter(t *testing.T, s *Server) http.Handler {
	t.Helper()
	router := chi.NewRouter()
	for _, spec := range ModuleRoutes() {
		if spec.Pattern != stateBackendTestPattern {
			continue
		}
		router.MethodFunc(spec.Method, spec.Pattern, spec.Handler(s))
	}
	return router
}

func serveState(h http.Handler, method, target, tenant string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if tenant != "" {
		req = req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), tenant))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestStateBackendRoutes_MethodsAndPermissions pins the five state routes:
// each is an upload-group permission route on the module surface, with the
// object-storage permission of what it does to the state, and no other
// method is listed on the path.
func TestStateBackendRoutes_MethodsAndPermissions(t *testing.T) {
	want := map[string]string{
		http.MethodGet:    "objstore:get",
		http.MethodPost:   "objstore:put",
		http.MethodDelete: "objstore:delete",
		MethodLock:        "objstore:put",
		MethodUnlock:      "objstore:put",
	}
	got := map[string]string{}
	for _, spec := range ModuleRoutes() {
		if spec.Pattern != stateBackendTestPattern {
			continue
		}
		_, dup := got[spec.Method]
		require.False(t, dup, "%s %s listed twice", spec.Method, spec.Pattern)
		require.Equal(t, GroupAPIUpload, spec.Group, spec.Method)
		require.Equal(t, RouteAuthPermission, spec.Auth, spec.Method)
		got[spec.Method] = spec.Resource + ":" + spec.Action
	}
	require.Equal(t, want, got)
}

// TestStateBackendRoutes_LockAndUnlockDispatch proves a router built from
// ModuleRoutes dispatches every state method, LOCK and UNLOCK included, to
// the state backend handler with the state's name, and answers 405 for a
// method the protocol does not use.
func TestStateBackendRoutes_LockAndUnlockDispatch(t *testing.T) {
	s, _ := newTestServer(t)
	stub := &stateStub{}
	s.SetStateBackendHandler(stub)
	router := moduleRouter(t, s)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete, MethodLock, MethodUnlock} {
		rec := serveState(router, method, "/api/v1/state/prod", "tenant-a")
		require.Equal(t, stubStatus, rec.Code, "%s: %s", method, rec.Body.String())
		require.Equal(t, method+" prod tenant-a", stub.last())
	}
	for _, method := range []string{http.MethodPut, http.MethodPatch} {
		rec := serveState(router, method, "/api/v1/state/prod", "tenant-a")
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
	}
}

// TestStateBackendRoutes_LegacyRouterDispatchesLock proves the server's own
// router (registerRoutes) serves LOCK and UNLOCK as well.
func TestStateBackendRoutes_LegacyRouterDispatchesLock(t *testing.T) {
	s, _ := newTestServer(t)
	stub := &stateStub{}
	s.SetStateBackendHandler(stub)

	for _, method := range []string{MethodLock, MethodUnlock} {
		rec := serveState(s.router, method, "/api/v1/state/prod", "tenant-a")
		require.Equal(t, stubStatus, rec.Code, "%s: %s", method, rec.Body.String())
		require.Equal(t, method+" prod tenant-a", stub.last())
	}
}

// TestStateBackendRoutes_UnsetIs503 proves a node without a state backend
// answers 503, and that a nil handler takes a set one off again.
func TestStateBackendRoutes_UnsetIs503(t *testing.T) {
	s, _ := newTestServer(t)
	router := moduleRouter(t, s)
	for _, method := range []string{http.MethodGet, MethodLock} {
		rec := serveState(router, method, "/api/v1/state/prod", "tenant-a")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, method)
	}

	s.SetStateBackendHandler(&stateStub{})
	require.Equal(t, stubStatus, serveState(router, http.MethodGet, "/api/v1/state/prod", "tenant-a").Code)
	s.SetStateBackendHandler(nil)
	require.Equal(t, http.StatusServiceUnavailable, serveState(router, http.MethodGet, "/api/v1/state/prod", "tenant-a").Code)
}

// TestStateBackendRoutes_TenantIsTheAuthenticatedOne proves the tenant a
// state request acts in is the one its context was authenticated in: the
// X-Tenant-ID header names no tenant, and a request with none is refused.
func TestStateBackendRoutes_TenantIsTheAuthenticatedOne(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/state/prod", nil)
	req.Header.Set("X-Tenant-ID", "tenant-b")
	_, err := StateBackendTenant(req)
	require.Error(t, err, "a request with no authenticated tenant must be refused")

	req = req.WithContext(qrdbsdk.ContextWithTenant(req.Context(), "tenant-a"))
	tenant, err := StateBackendTenant(req)
	require.NoError(t, err)
	require.Equal(t, "tenant-a", tenant)

	s, _ := newTestServer(t)
	stub := &stateStub{}
	s.SetStateBackendHandler(stub)
	rec := httptest.NewRecorder()
	moduleRouter(t, s).ServeHTTP(rec, req)
	require.Equal(t, stubStatus, rec.Code, rec.Body.String())
	require.Equal(t, "GET prod tenant-a", stub.last())
}
