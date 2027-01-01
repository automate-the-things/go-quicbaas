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
	"context"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// ModuleRoute names a route of the table whose handler a module provides.
type ModuleRoute struct {
	Method  string
	Pattern string
}

// moduleRoute is the table entry of a route a module serves. The route and its
// permission are in every build; the handler is looked up per request, because
// the node injects it after the routes are registered.
func moduleRoute(method, pattern string) RouteSpec {
	route := ModuleRoute{Method: method, Pattern: pattern}
	return RouteSpec{Method: method, Pattern: pattern, Group: GroupAPI, Handler: func(s *Server) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { s.serveModuleRoute(route, w, r) }
	}}
}

// SetModuleHandlers adds the handlers of the routes a module serves. A route
// already set is replaced.
func (s *Server) SetModuleHandlers(handlers map[ModuleRoute]http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.moduleHandlers == nil {
		s.moduleHandlers = make(map[ModuleRoute]http.HandlerFunc, len(handlers))
	}
	for route, handler := range handlers {
		s.moduleHandlers[route] = handler
	}
}

// serveModuleRoute serves route with the module's handler. It answers 503 when
// no module provides one, NOT 404: the route is in every build.
func (s *Server) serveModuleRoute(route ModuleRoute, w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	handler := s.moduleHandlers[route]
	s.mu.RUnlock()

	if handler == nil {
		RespondServiceUnavailable(w, r, "the module that serves this route is not running on this node")
		return
	}
	handler(w, r)
}

// RespondReferenceError answers a save refused over a reference field, for a
// module's handlers. It reports whether err was one and has been answered.
func RespondReferenceError(w http.ResponseWriter, r *http.Request, err error) bool {
	return respondReferenceError(w, r, err)
}

// IsOrchestratorNotFound reports whether err is an orchestration object that
// does not exist, for a module's handlers.
func IsOrchestratorNotFound(err error) bool { return isOrchNotFoundError(err) }

// PageFromRequest reads the shared paging, sorting and search parameters off a
// list request, for a module's handlers.
func PageFromRequest(r *http.Request) (*orchestration.Page, error) { return pageFromRequest(r) }

// ResolveOrchestratorTenant decides the tenant an orchestrator route operates
// in, or answers 403, for a module's handlers.
func ResolveOrchestratorTenant(w http.ResponseWriter, r *http.Request) (context.Context, string, bool) {
	return resolveOrchestratorTenant(w, r)
}
