//go:build rest

package server

import (
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
)

// wireOCIRegistry injects the OCI registry handler into restServer. A
// registry that cannot be built is logged and left unserved (503); the
// node's other surfaces are unaffected.
func (s *Server) wireOCIRegistry(restServer *restapi.Server) {
	h, err := s.buildOCIRegistryHandler()
	if err != nil {
		s.logger.Warnf("OCI registry not served: %v", err)
		return
	}
	if h == nil {
		return
	}
	restServer.SetOCIRegistryHandler(h)
	s.logger.Info("OCI registry wired into REST server at /v2")
}
