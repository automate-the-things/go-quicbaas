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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Fleet placement specs (SPEC row declarative-placement, go-quicbaas#1681):
// where a class of work may run across the fleet's hosts, and the read-only
// report of where it runs instead. Every route takes an optional tenant_id
// query parameter; empty means the caller's tenant, and naming another is
// refused by the service. Authorization is the route permission table's:
// placement:read for get, list and drift, placement:manage for declare and
// withdraw.

// ErrFleetPlacementUnavailable is returned when the service facade serves no
// fleet placement.
var ErrFleetPlacementUnavailable = stderrors.New("fleet placement service not available")

// ListFleetPlacementSpecsRESTResponse is the body of GET
// /api/v1/fleet/placements.
type ListFleetPlacementSpecsRESTResponse struct {
	Specs []*orchestration.PlacementSpec `json:"specs"`
	Count int                            `json:"count"`
}

// WithdrawFleetPlacementSpecRESTResponse is the body of DELETE
// /api/v1/fleet/placements/{name}.
type WithdrawFleetPlacementSpecRESTResponse struct {
	Name      string `json:"name"`
	Withdrawn bool   `json:"withdrawn"`
}

func (s *Server) fleetPlacementSvc(w http.ResponseWriter, r *http.Request) (service.FleetPlacementService, bool) {
	provider, ok := s.service.(service.FleetPlacementProvider)
	if !ok || provider.FleetPlacement() == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrFleetPlacementUnavailable)
		return nil, false
	}
	return provider.FleetPlacement(), true
}

// HandleListFleetPlacementSpecs handles GET /api/v1/fleet/placements.
func (s *Server) HandleListFleetPlacementSpecs(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	specs, err := svc.ListPlacementSpecs(r.Context(), r.URL.Query().Get("tenant_id"))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, ListFleetPlacementSpecsRESTResponse{Specs: specs, Count: len(specs)})
}

// HandleGetFleetPlacementSpec handles GET /api/v1/fleet/placements/{name}.
func (s *Server) HandleGetFleetPlacementSpec(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	spec, err := svc.GetPlacementSpec(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "name"))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, spec)
}

// HandleDeclareFleetPlacementSpec handles PUT /api/v1/fleet/placements/{name}.
// The body is the spec; its name, when given, must be the path's. The
// generation it carries is the one the caller read (zero to create): a stale
// one is a conflict.
func (s *Server) HandleDeclareFleetPlacementSpec(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	var spec orchestration.PlacementSpec
	if !decodePlacementBody(w, r, &spec) {
		return
	}
	name := chi.URLParam(r, "name")
	if spec.Name == "" {
		spec.Name = name
	} else if spec.Name != name {
		RespondBadRequest(w, r, "the spec's name must be the path's")
		return
	}
	stored, err := svc.DeclarePlacementSpec(r.Context(), r.URL.Query().Get("tenant_id"), &spec)
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, stored)
}

// HandleWithdrawFleetPlacementSpec handles DELETE
// /api/v1/fleet/placements/{name}.
func (s *Server) HandleWithdrawFleetPlacementSpec(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	if err := svc.WithdrawPlacementSpec(r.Context(), r.URL.Query().Get("tenant_id"), name); err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, WithdrawFleetPlacementSpecRESTResponse{Name: name, Withdrawn: true})
}

// HandleGetFleetPlacementDrift handles GET
// /api/v1/fleet/placements/{name}/drift: the read-only report of the spec's
// role work against the hosts it admits. A report that cannot be complete is
// refused with 412 naming what has to be fixed first.
func (s *Server) HandleGetFleetPlacementDrift(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	report, err := svc.GetPlacementDrift(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "name"))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, report)
}

// ListFleetPlacementConsentsRESTResponse is the body of GET
// /api/v1/fleet/placement-consents.
type ListFleetPlacementConsentsRESTResponse struct {
	Requests []*orchestration.PlacementConsentRequest `json:"requests"`
	Count    int                                      `json:"count"`
}

// ListFleetPlacementActuationsRESTResponse is the body of GET
// /api/v1/fleet/placement-actuations.
type ListFleetPlacementActuationsRESTResponse struct {
	Actuations []*orchestration.ActuationRecord `json:"actuations"`
	Count      int                              `json:"count"`
}

// HandleListFleetPlacementActuations lists the moves the placement actuator
// recorded for the tenant, filtered by the query's spec_name, work_id and
// outcome.
func (s *Server) HandleListFleetPlacementActuations(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	records, err := svc.ListActuations(r.Context(), query.Get("tenant_id"), &orchestration.ActuationFilter{
		SpecName: query.Get("spec_name"),
		WorkID:   query.Get("work_id"),
		Outcome:  orchestration.ActuationOutcome(query.Get("outcome")),
	})
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, ListFleetPlacementActuationsRESTResponse{Actuations: records, Count: len(records)})
}

// AnswerFleetPlacementConsentRESTRequest is the body of POST
// /api/v1/fleet/placement-consents/{id}/answer. It has no answerer: the
// answer is recorded as the authenticated subject's.
type AnswerFleetPlacementConsentRESTRequest struct {
	State  orchestration.ConsentState `json:"state"`
	Reason string                     `json:"reason,omitempty"`
}

// HandleListFleetPlacementConsents lists the tenant's per-move placement
// consent requests, all of them or those in the query's state.
func (s *Server) HandleListFleetPlacementConsents(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	requests, err := svc.ListConsentRequests(r.Context(), query.Get("tenant_id"), orchestration.ConsentState(query.Get("state")))
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, ListFleetPlacementConsentsRESTResponse{Requests: requests, Count: len(requests)})
}

// HandleAnswerFleetPlacementConsent grants or refuses one pending placement
// consent request as the authenticated subject.
func (s *Server) HandleAnswerFleetPlacementConsent(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.fleetPlacementSvc(w, r)
	if !ok {
		return
	}
	var body AnswerFleetPlacementConsentRESTRequest
	if !decodePlacementBody(w, r, &body) {
		return
	}
	answered, err := svc.AnswerConsent(r.Context(), r.URL.Query().Get("tenant_id"), chi.URLParam(r, "id"),
		orchestration.ConsentAnswer{State: body.State, Reason: body.Reason})
	if err != nil {
		s.respondPlacementError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, answered)
}
