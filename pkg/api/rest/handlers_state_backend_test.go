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
	"crypto/tls"
	"crypto/x509"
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
// in its path and the tenant of its context.
type stateStub struct {
	mu   sync.Mutex
	seen []string
}

func (s *stateStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tenant, ok := qrdbsdk.TenantFromContext(r.Context())
	if !ok {
		tenant = "<none>"
	}
	s.mu.Lock()
	s.seen = append(s.seen, r.Method+" "+chi.URLParam(r, "name")+" "+tenant)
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

// verifiedClient is the connection state of a client whose certificate the
// listener verified.
func verifiedClient() *tls.ConnectionState {
	return &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
}

func serveState(h http.Handler, method, target, tenant string) *httptest.ResponseRecorder {
	return serveStateTLS(h, method, target, tenant, verifiedClient())
}

func serveStateTLS(h http.Handler, method, target, tenant string, conn *tls.ConnectionState) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.TLS = conn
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
		methodLock:        "objstore:put",
		methodUnlock:      "objstore:put",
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

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete, methodLock, methodUnlock} {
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

	for _, method := range []string{methodLock, methodUnlock} {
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
	for _, method := range []string{http.MethodGet, methodLock} {
		rec := serveState(router, method, "/api/v1/state/prod", "tenant-a")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, method)
	}

	s.SetStateBackendHandler(&stateStub{})
	require.Equal(t, stubStatus, serveState(router, http.MethodGet, "/api/v1/state/prod", "tenant-a").Code)
	s.SetStateBackendHandler(nil)
	require.Equal(t, http.StatusServiceUnavailable, serveState(router, http.MethodGet, "/api/v1/state/prod", "tenant-a").Code)
}

// TestStateBackendRoutes_NoVerifiedClientCertIs403 proves the client must
// present a certificate the listener verified: a request authenticated in a
// tenant some other way (a bearer token) is refused on every state method,
// over plain HTTP, over TLS without a certificate, and with a certificate
// the listener did not verify, and the state backend never sees it.
func TestStateBackendRoutes_NoVerifiedClientCertIs403(t *testing.T) {
	s, _ := newTestServer(t)
	stub := &stateStub{}
	s.SetStateBackendHandler(stub)
	router := moduleRouter(t, s)
	for name, conn := range map[string]*tls.ConnectionState{
		"no TLS":                 nil,
		"no certificate":         {},
		"unverified certificate": {PeerCertificates: []*x509.Certificate{{}}},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete, methodLock, methodUnlock} {
			rec := serveStateTLS(router, method, "/api/v1/state/prod", "tenant-a", conn)
			require.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", name, method)
		}
	}
	require.Empty(t, stub.last(), "the state backend saw a refused request")
}
