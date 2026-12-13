package main

import (
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry/distribution"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// The daemon serves the OCI registry at /v2 over the node's object-storage
// service. No TPM quote attestor is supplied until go-xkms peergate is
// pinned, so with attestation required (the default) every /v2 request is
// refused with 403 unless oci_registry.allow_unattested is set.
func init() {
	server.SetOCIRegistryBuilder(nodeOCIRegistry)
}

func nodeOCIRegistry(objects service.ObjectStorageService, trustDomain string, allowUnattested bool) (http.Handler, error) {
	return distribution.NewNodeRegistryHandler(distribution.NodeRegistryConfig{
		Objects:         objects,
		TrustDomain:     trustDomain,
		AllowUnattested: allowUnattested,
	})
}
