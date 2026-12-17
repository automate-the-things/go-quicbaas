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
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Declared fleet nodes and their join (SPEC row fleet-node-enrolment,
// go-quicbaas#3550). The declare, get and delete routes act in the caller's
// tenant (an optional tenant_id query parameter naming another is refused by
// the service); authorization is the route permission table's. The join
// route is public: its bearer join credential is the authority, and every
// refusal of a credential is one 401 that does not say why.

// ErrFleetNodeJoinUnavailable is returned when the facade serves no fleet
// node join.
var ErrFleetNodeJoinUnavailable = stderrors.New("fleet node join service not available")

// maxFleetJoinTokenBytes bounds the Authorization header a join reads.
const maxFleetJoinTokenBytes = 1024

func (s *Server) fleetNodeJoinSvc(w http.ResponseWriter, r *http.Request) (service.FleetNodeJoinService, bool) {
	provider, ok := s.service.(service.FleetNodeJoinProvider)
	if !ok || provider.FleetNodeJoin() == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrFleetNodeJoinUnavailable)
		return nil, false
	}
	return provider.FleetNodeJoin(), true
}

// HandleDeclareFleetNode handles POST /api/v1/fleet/declared-nodes. The
// answer carries the join credential, this once.
func (s *Server) HandleDeclareFleetNode(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeJoinSvc(w, r)
	if !ok {
		return
	}
	var req service.DeclareFleetNodeRequest
	if !decodePlacementBody(w, r, &req) {
		return
	}
	declared, err := svc.DeclareFleetNode(r.Context(), r.URL.Query().Get("tenant_id"), &req)
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	RespondJSON(w, r, http.StatusCreated, declared)
}

// HandleGetFleetNodeDeclaration handles GET
// /api/v1/fleet/declared-nodes/{name}.
func (s *Server) HandleGetFleetNodeDeclaration(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeJoinSvc(w, r)
	if !ok {
		return
	}
	declaration, err := svc.GetFleetNodeDeclaration(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "name"))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, declaration)
}

// HandleDeleteFleetNodeDeclaration handles DELETE
// /api/v1/fleet/declared-nodes/{name}.
func (s *Server) HandleDeleteFleetNodeDeclaration(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeJoinSvc(w, r)
	if !ok {
		return
	}
	if err := svc.DeleteFleetNodeDeclaration(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "name")); err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleFleetNodeJoin handles POST /api/v1/fleet/join. The join credential
// is the bearer token; the answer is the node's identity.
func (s *Server) HandleFleetNodeJoin(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetNodeJoinSvc(w, r)
	if !ok {
		return
	}
	header := r.Header.Get("Authorization")
	token, found := strings.CutPrefix(header, "Bearer ")
	if !found || token == "" || len(header) > maxFleetJoinTokenBytes {
		respondFleetEnrollError(w, r, http.StatusUnauthorized, "invalid_token", "a join credential is required as the bearer token")
		return
	}
	result, err := svc.JoinFleetNode(r.Context(), token)
	if err != nil {
		if stderrors.Is(err, service.ErrFleetJoinCredentialInvalid) {
			respondFleetEnrollError(w, r, http.StatusUnauthorized, "invalid_token", service.ErrFleetJoinCredentialInvalid.Error())
			return
		}
		s.respondPlacementError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	RespondJSON(w, r, http.StatusOK, result)
}
