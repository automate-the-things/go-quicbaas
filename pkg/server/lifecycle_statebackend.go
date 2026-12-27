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

package server

import (
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/statebackend"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// buildStateBackendHandler composes the OpenTofu http state backend this
// node serves at /api/v1/state/{name}: the states go through the node's
// object-storage service, and the locks are records in the KV of that
// service's catalog. A request's state is the route's {name} and its tenant
// the one the unified server authenticated it in. It returns nil, and the
// routes keep answering 503, when the object-storage service or its catalog
// is not running. stopCatalogManager closes the gate in front of it, after
// which it answers 503 as well.
func (s *Server) buildStateBackendHandler() (http.Handler, error) {
	s.mu.RLock()
	catalogKV := s.catalogKV
	s.mu.RUnlock()
	if s.quicBaaSService == nil || catalogKV == nil {
		return nil, nil
	}
	objects := s.quicBaaSService.ObjectStorageService()
	if objects == nil {
		return nil, nil
	}
	h, err := statebackend.NewHandler(statebackend.Config{
		Objects:   objects,
		CatalogKV: catalogKV,
		Tenant:    stateBackendTenant,
		Name:      stateBackendName,
		Logger:    logger.NewAdapter(s.logger),
	})
	if err != nil {
		return nil, fmt.Errorf("build the state backend: %w", err)
	}
	return s.stateBackendGate.wrap(h), nil
}

// stateBackendName returns the {name} path parameter of a state request.
func stateBackendName(r *http.Request) string {
	return chi.URLParam(r, "name")
}

// stateBackendTenant returns the tenant the unified server authenticated r
// in. A request with no authenticated tenant is an error; no header or
// parameter can name one.
func stateBackendTenant(r *http.Request) (string, error) {
	return tenantctx.FromContext(r.Context(), "rest.StateBackend")
}

// wireStateBackend injects the state backend handler into restServer. A
// backend that cannot be built, or that has no object-storage service or
// catalog to run on, is logged and left unserved (503): at Info when the
// node is configured without object storage, as a warning otherwise. The
// node's other surfaces are unaffected.
func (s *Server) wireStateBackend(restServer *restapi.Server) {
	h, err := s.buildStateBackendHandler()
	if err != nil {
		s.logger.Warnf("state backend not served: %v", err)
		return
	}
	if h == nil {
		if s.config != nil && !s.config.ObjectStorage.Enabled && len(s.config.ObjectStorage.Backends) == 0 {
			s.logger.Info("OpenTofu http state backend not served: object storage is not enabled on this node")
			return
		}
		s.logger.Warn("OpenTofu http state backend not served: the object-storage service or its catalog is not running")
		return
	}
	restServer.SetStateBackendHandler(h)
	s.logger.Info("OpenTofu http state backend wired into REST server at /api/v1/state/{name}")
}
