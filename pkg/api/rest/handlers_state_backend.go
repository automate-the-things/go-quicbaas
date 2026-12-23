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

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	// MethodLock is the method the OpenTofu http state backend takes a
	// state's lock with.
	MethodLock = "LOCK"
	// MethodUnlock is the method the OpenTofu http state backend releases a
	// state's lock with.
	MethodUnlock = "UNLOCK"

	// stateBackendNameParam is the path parameter of the state routes that
	// names the state.
	stateBackendNameParam = "name"

	// stateBackendTenantOp names the tenant resolution of a state request in
	// its refusal.
	stateBackendTenantOp = "rest.StateBackend"
)

// LOCK and UNLOCK are not standard methods, and chi refuses a route with a
// method it does not know (it panics). chi keeps its method set in one
// package-level table that every chi router reads, go-qrdb's route registry
// included, so registering them here, before any router of this package or
// of the unified server registers a route, admits them on both.
func init() {
	chi.RegisterMethod(MethodLock)
	chi.RegisterMethod(MethodUnlock)
}

// SetStateBackendHandler registers the OpenTofu http state backend handler
// served at /api/v1/state/{name}. A nil handler takes the backend off again
// (503).
//
// The handler is built by pkg/statebackend and injected by the node
// (pkg/server lifecycle_statebackend.go), so the REST layer does not import
// it. Unlike the OCI registry, the state routes are permission routes: the
// unified server authenticates the client (mutual TLS) and authorizes the
// route's permission before the handler runs.
func (s *Server) SetStateBackendHandler(h http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateBackendHandler = h
}

// HandleStateBackend serves GET, POST, DELETE, LOCK and UNLOCK on
// /api/v1/state/{name}. It answers 503, not 404, when no state backend is
// set: the routes exist in every build, and a client retries a 503.
func (s *Server) HandleStateBackend(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	handler := s.stateBackendHandler
	s.mu.RUnlock()

	if handler == nil {
		RespondServiceUnavailable(w, r, "the state backend is not running on this node")
		return
	}
	handler.ServeHTTP(w, r)
}

// StateBackendName returns the state a request on a state route names: its
// {name} path parameter. The state backend handler validates it.
func StateBackendName(r *http.Request) string {
	return chi.URLParam(r, stateBackendNameParam)
}

// StateBackendTenant returns the tenant a request on a state route was
// authenticated and authorized in. It reads the request's context only,
// never a header or a parameter the caller chooses, and refuses a request
// that carries no tenant.
func StateBackendTenant(r *http.Request) (string, error) {
	return tenantctx.FromContext(r.Context(), stateBackendTenantOp)
}
