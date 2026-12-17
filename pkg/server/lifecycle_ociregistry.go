package server

import (
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// OCIRegistryBuilder builds the OCI registry handler a node serves at /v2
// over its object-storage service, with workload identities pinned to
// trustDomain and the node's oci_registry settings. pkg/ociregistry reaches
// pkg/server through the SDK, so the daemon injects
// distribution.NewNodeRegistryHandler here.
type OCIRegistryBuilder func(objects service.ObjectStorageService, trustDomain string, settings config.OCIRegistryConfig) (http.Handler, error)

// newOCIRegistryHandler is the injected builder; nil leaves /v2 unserved.
var newOCIRegistryHandler OCIRegistryBuilder

// SetOCIRegistryBuilder injects the builder of the node's OCI registry.
func SetOCIRegistryBuilder(b OCIRegistryBuilder) { newOCIRegistryHandler = b }

// buildOCIRegistryHandler composes the OCI registry this node serves at /v2
// over its object-storage service. It returns nil, and the /v2 routes keep
// answering 503, when no builder is injected, the object-storage service is
// not running or no SPIFFE trust domain pins workload identities.
func (s *Server) buildOCIRegistryHandler() (http.Handler, error) {
	if newOCIRegistryHandler == nil || s.quicBaaSService == nil || s.config == nil {
		return nil, nil
	}
	objects := s.quicBaaSService.ObjectStorageService()
	if objects == nil {
		return nil, nil
	}
	trustDomain := s.config.IAM.SPIFFETrustDomain
	if trustDomain == "" {
		return nil, nil
	}
	return newOCIRegistryHandler(objects, trustDomain, s.config.OCIRegistry)
}
