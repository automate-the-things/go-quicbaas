//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The service plane's REST surface (#1687). Deploy and redeploy carry the
// signed manifest, whose verified payload names the service; the other verbs
// address one of the caller tenant's services by name.
//
//	POST   /api/v1/services                 deploy         services:deploy
//	PUT    /api/v1/services                 redeploy       services:deploy
//	DELETE /api/v1/services/{name}          undeploy       services:deploy
//	POST   /api/v1/services/{name}/start    start          services:control
//	POST   /api/v1/services/{name}/stop     stop           services:control
//	POST   /api/v1/services/{name}/resume   resume         services:control
//	POST   /api/v1/services/{name}/restart  restart        services:control
//	POST   /api/v1/services/jobs            deploy a job   services:deploy
//	DELETE /api/v1/services/jobs/{name}     undeploy a job services:deploy
//	GET    /api/v1/services/jobs/{name}     get a job      services:control
//	GET    /api/v1/services/jobs            list the jobs  services:control
//
// A service may be named jobs: no job route shares a method and a pattern
// with a service route.

// HandleServicesDeploy deploys a signed manifest.
func (s *Server) HandleServicesDeploy(w http.ResponseWriter, r *http.Request) {
	s.handleServicesManifest(w, r, http.StatusCreated, func(svc service.ServicesService) servicesManifestVerb { return svc.Deploy })
}

// HandleServicesRedeploy rolls a signed release out through the rollout
// controller; the body is {"release": {...}}.
func (s *Server) HandleServicesRedeploy(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	var req service.RedeployServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondBadRequest(w, r, "invalid JSON body")
		return
	}
	rec, err := svc.Redeploy(r.Context(), &req)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, rec)
}

type servicesManifestVerb func(context.Context, *service.DeployServiceRequest) (*service.ServiceRecord, error)

func (s *Server) handleServicesManifest(w http.ResponseWriter, r *http.Request, code int, pick func(service.ServicesService) servicesManifestVerb) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	var req service.DeployServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondBadRequest(w, r, "invalid JSON body")
		return
	}
	rec, err := pick(svc)(r.Context(), &req)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, code, rec)
}

// HandleServicesUndeploy undeploys a settled service.
func (s *Server) HandleServicesUndeploy(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	if err := svc.Undeploy(r.Context(), &service.ServiceNameRequest{Name: chi.URLParam(r, "name")}); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondNoContent(w, r)
}

// HandleServicesStart starts a stopped service.
func (s *Server) HandleServicesStart(w http.ResponseWriter, r *http.Request) {
	s.handleServicesName(w, r, func(svc service.ServicesService) servicesNameVerb { return svc.Start })
}

// HandleServicesStop stops a running service.
func (s *Server) HandleServicesStop(w http.ResponseWriter, r *http.Request) {
	s.handleServicesName(w, r, func(svc service.ServicesService) servicesNameVerb { return svc.Stop })
}

// HandleServicesResume resumes a halted service.
func (s *Server) HandleServicesResume(w http.ResponseWriter, r *http.Request) {
	s.handleServicesName(w, r, func(svc service.ServicesService) servicesNameVerb { return svc.Resume })
}

// HandleServicesRestart restarts a running or halted service.
func (s *Server) HandleServicesRestart(w http.ResponseWriter, r *http.Request) {
	s.handleServicesName(w, r, func(svc service.ServicesService) servicesNameVerb { return svc.Restart })
}

type servicesNameVerb func(context.Context, *service.ServiceNameRequest) (*service.ServiceRecord, error)

func (s *Server) handleServicesName(w http.ResponseWriter, r *http.Request, pick func(service.ServicesService) servicesNameVerb) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	rec, err := pick(svc)(r.Context(), &service.ServiceNameRequest{Name: chi.URLParam(r, "name")})
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, rec)
}

// HandleServicesDeployJob deploys a signed job; the body is {"job": {...}}.
func (s *Server) HandleServicesDeployJob(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	var req service.DeployJobRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondBadRequest(w, r, "invalid JSON body")
		return
	}
	rec, err := svc.DeployJob(r.Context(), &req)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusCreated, rec)
}

// HandleServicesUndeployJob undeploys a job.
func (s *Server) HandleServicesUndeployJob(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	if err := svc.UndeployJob(r.Context(), &service.ServiceNameRequest{Name: chi.URLParam(r, "name")}); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondNoContent(w, r)
}

// HandleServicesGetJob answers one of the caller tenant's jobs.
func (s *Server) HandleServicesGetJob(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	rec, err := svc.GetJob(r.Context(), &service.ServiceNameRequest{Name: chi.URLParam(r, "name")})
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, rec)
}

// HandleServicesListJobs answers the caller tenant's jobs as a JSON array.
func (s *Server) HandleServicesListJobs(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.servicesService(w, r)
	if !ok {
		return
	}
	recs, err := svc.ListJobs(r.Context())
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	RespondJSON(w, r, http.StatusOK, recs)
}

func (s *Server) servicesService(w http.ResponseWriter, r *http.Request) (service.ServicesService, bool) {
	if s.service == nil || s.service.Services() == nil {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServicesServiceUnavailable)
		return nil, false
	}
	return s.service.Services(), true
}
