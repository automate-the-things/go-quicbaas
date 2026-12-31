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
	stderrors "errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// ErrFleetNodeDeclarationsUnavailable is returned when the facade serves no
// fleet node declarations.
var ErrFleetNodeDeclarationsUnavailable = stderrors.New("fleet node declaration service not available")

// listFleetNodeDeclarationsResponse answers the list.
type listFleetNodeDeclarationsResponse struct {
	Declarations []service.FleetNodeDeclaration `json:"declarations"`
}

func (s *Server) fleetNodeDeclarations(w http.ResponseWriter, r *http.Request) (service.FleetNodeDeclarationService, bool) {
	provider, ok := s.service.(service.FleetNodeDeclarationProvider)
	if !ok || provider.FleetNodeDeclarations() == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrFleetNodeDeclarationsUnavailable)
		return nil, false
	}
	return provider.FleetNodeDeclarations(), true
}

// HandleDeclareFleetNode handles POST /api/v1/fleet/declared-nodes.
func (s *Server) HandleDeclareFleetNode(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeDeclarations(w, r)
	if !ok {
		return
	}
	var req service.DeclareFleetNodeRequest
	if !decodePlacementBody(w, r, &req) {
		return
	}
	declaration, err := svc.DeclareFleetNode(r.Context(), r.URL.Query().Get("tenant_id"), &req)
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusCreated, declaration)
}

// HandleListFleetNodeDeclarations handles GET /api/v1/fleet/declared-nodes.
// The optional name query parameter looks one declaration up by name; a name
// that is not declared is a 404.
func (s *Server) HandleListFleetNodeDeclarations(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeDeclarations(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	var declarations []service.FleetNodeDeclaration
	var err error
	if query.Has("name") {
		var one *service.FleetNodeDeclaration
		if one, err = svc.GetFleetNodeDeclarationByName(r.Context(), query.Get("tenant_id"), query.Get("name")); err == nil {
			declarations = append(declarations, *one)
		}
	} else {
		declarations, err = svc.ListFleetNodeDeclarations(r.Context(), query.Get("tenant_id"))
	}
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	if declarations == nil {
		declarations = []service.FleetNodeDeclaration{}
	}
	RespondJSON(w, r, http.StatusOK, listFleetNodeDeclarationsResponse{Declarations: declarations})
}

// HandleGetFleetNodeDeclaration handles GET
// /api/v1/fleet/declared-nodes/{id}.
func (s *Server) HandleGetFleetNodeDeclaration(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeDeclarations(w, r)
	if !ok {
		return
	}
	declaration, err := svc.GetFleetNodeDeclaration(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "id"))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, declaration)
}

// HandleDeleteFleetNodeDeclaration handles DELETE
// /api/v1/fleet/declared-nodes/{id}.
func (s *Server) HandleDeleteFleetNodeDeclaration(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeDeclarations(w, r)
	if !ok {
		return
	}
	if err := svc.DeleteFleetNodeDeclaration(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "id")); err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
