// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package distribution

import (
	"log/slog"
	"net/http"

	"github.com/gorilla/mux"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// RegistryHandlerConfig is what NewRegistryHandler composes into the /v2/
// surface.
type RegistryHandlerConfig struct {
	// Logger logs the distribution handlers; nil uses slog.Default().
	Logger *slog.Logger
	// Backend stores blobs, manifests and uploads.
	Backend OCIDistBackend
	// Identity returns the caller's workload identity.
	Identity IdentityFunc
	// Auth verifies attestation evidence, holds sessions and evaluates
	// the registry policy. It is always required: the policy authorizes
	// every request, with or without attestation. The challenge route is
	// mounted only when attestation is required.
	Auth *ociregistry.RegistryAuthHandler
	// Attestation says whether the gates require attestation. Nil selects
	// ociregistry.DefaultAttestationConfig() (attestation required);
	// disabling attestation takes an explicit config with
	// RequireAttestation false.
	Attestation *ociregistry.RegistryAttestationConfig
	// Limits bounds uploads and listings.
	Limits OCIDistLimits
}

// NewRegistryHandler returns the /v2/ surface as one http.Handler: the
// attestation challenge route (when cfg.Auth is set), and the OCI
// distribution routes behind the identity and attestation gates. The
// handler routes on the full request path (/v2/...), so a parent router
// must forward requests to it without stripping the /v2 prefix.
func NewRegistryHandler(cfg RegistryHandlerConfig) (http.Handler, error) {
	if cfg.Backend == nil {
		return nil, &OCIDistBackendRequiredError{}
	}
	att := ociregistry.DefaultAttestationConfig()
	if cfg.Attestation != nil {
		att = *cfg.Attestation
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	gates, err := newAttestedGates(cfg.Identity, cfg.Auth, att, logger)
	if err != nil {
		return nil, err
	}
	root := mux.NewRouter()
	if att.RequireAttestation {
		if err := RegisterAttestationChallengeRoute(root, cfg.Identity, cfg.Auth); err != nil {
			return nil, err
		}
	}
	if err := RegisterOCIDistRoutes(root, logger, cfg.Backend, gates, cfg.Limits); err != nil {
		return nil, err
	}
	return root, nil
}
