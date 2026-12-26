// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build desktop

package main

import (
	"context"
	"sync/atomic"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// embeddedFleetCARef is an atomic pointer to the CA source of whichever
// embedded quicbaasd is currently running under the desktop process: it
// returns the server's current CA at each call, so a deploy after UpdateCA
// checks and issues under the CA the server issues under now.
// `installEmbeddedFleetCA` publishes the source when the server starts;
// `uninstallEmbeddedFleetCA` clears it on Stop.
//
// The agent-deploy factory consults this pointer via the
// resolveFleetNodeCertIssuer seam to mint daemon identities against the
// embedded CA. Invocations that happen before the embedded server is
// ready (or from a CLI process without an embedded server) get a typed
// error telling the operator where to run the command from.
var embeddedFleetCARef atomic.Pointer[func() xkmssdk.TrustedCA]

// embeddedMCPEndpointRef holds the embedded server's reachable MCP endpoint
// (https://host:port/mcp), published when the server starts and cleared on
// Stop. The agent-deploy factory reads it via the resolveDeployMCPEndpoint
// seam so deployed daemons are started with --mcp-endpoint. Empty when the
// embedded server has MCP disabled or no reachable host could be derived.
var embeddedMCPEndpointRef atomic.Pointer[string]

// embeddedControlPlaneNamesRef holds the names on the embedded server's
// certificate, published when the server starts and cleared on Stop. The
// agent-deploy factory reads them via the resolveDeployControlPlaneNames seam
// so no deployed node's certificate carries one.
var embeddedControlPlaneNamesRef atomic.Pointer[[]string]

// embeddedNodeLinkTrustRef holds the embedded server's node-link trust
// source, published when the server starts and cleared on Stop. The
// agent-deploy factory reads it via the resolveDeployNodeLinkTrust seam so
// each deployed node trusts every control-plane member that may dial it.
var embeddedNodeLinkTrustRef atomic.Pointer[func(context.Context) ([]byte, error)]

// embeddedSPIFFETrustDomainRef holds the embedded server's configured SPIFFE
// trust domain, published when the server starts and cleared on Stop. The
// agent-deploy factory reads it via the resolveDeploySPIFFETrustDomain seam
// so each deployed node's certificate carries its SPIFFE ID.
var embeddedSPIFFETrustDomainRef atomic.Pointer[string]

// init installs the embedded cert-issuer resolver so `quicbaas fleet
// deploy` talks to the in-process CA when the desktop build is active.
// The CLI-only build preserves its default resolver (which returns a
// typed error when invoked).
func init() {
	resolveFleetNodeCertIssuer = resolveEmbeddedFleetNodeCertIssuer
	resolveDeployMCPEndpoint = resolveEmbeddedDeployMCPEndpoint
	resolveDeployControlPlaneNames = resolveEmbeddedControlPlaneNames
	resolveDeployNodeLinkTrust = resolveEmbeddedNodeLinkTrust
	resolveDeployFleetNodeProfile = resolveEmbeddedFleetNodeProfile
	resolveDeploySPIFFETrustDomain = resolveEmbeddedSPIFFETrustDomain
}

// installEmbeddedSPIFFETrustDomain publishes the embedded server's configured
// SPIFFE trust domain into the process-wide seam. An empty one clears it.
func installEmbeddedSPIFFETrustDomain(trustDomain string) {
	if trustDomain == "" {
		embeddedSPIFFETrustDomainRef.Store(nil)
		return
	}
	embeddedSPIFFETrustDomainRef.Store(&trustDomain)
}

// uninstallEmbeddedSPIFFETrustDomain clears the trust-domain seam on server
// Stop.
func uninstallEmbeddedSPIFFETrustDomain() {
	embeddedSPIFFETrustDomainRef.Store(nil)
}

// resolveEmbeddedSPIFFETrustDomain returns the published trust domain, or
// empty when no server published one.
func resolveEmbeddedSPIFFETrustDomain() string {
	if p := embeddedSPIFFETrustDomainRef.Load(); p != nil {
		return *p
	}
	return ""
}

// installEmbeddedFleetCA publishes the running server's CA source (its
// current CA, read at each call) into the process-wide seam. Called by
// EmbeddedServerBinding.Start after server.initializeCA has completed. A nil
// source clears it.
func installEmbeddedFleetCA(current func() xkmssdk.TrustedCA) {
	if current == nil {
		embeddedFleetCARef.Store(nil)
		return
	}
	embeddedFleetCARef.Store(&current)
}

// currentEmbeddedFleetCA returns the embedded server's CA now, or nil when
// no server is running or its CA is not ready.
func currentEmbeddedFleetCA() xkmssdk.TrustedCA {
	p := embeddedFleetCARef.Load()
	if p == nil || *p == nil {
		return nil
	}
	return (*p)()
}

// uninstallEmbeddedFleetCA clears the process-wide seam. Called by
// EmbeddedServerBinding.Stop so stale references cannot outlive the
// server that owned them.
func uninstallEmbeddedFleetCA() {
	embeddedFleetCARef.Store(nil)
}

// installEmbeddedMCPEndpoint publishes the embedded server's reachable MCP
// endpoint into the process-wide seam so `quicbaas fleet deploy` can stamp it
// onto each deployed daemon's command line. An empty endpoint clears the seam
// (MCP disabled or no reachable host), leaving the "quicbaas" preset
// unresolved on deployed agents.
func installEmbeddedMCPEndpoint(endpoint string) {
	if endpoint == "" {
		embeddedMCPEndpointRef.Store(nil)
		return
	}
	embeddedMCPEndpointRef.Store(&endpoint)
}

// uninstallEmbeddedMCPEndpoint clears the MCP endpoint seam on server Stop.
func uninstallEmbeddedMCPEndpoint() {
	embeddedMCPEndpointRef.Store(nil)
}

// resolveEmbeddedDeployMCPEndpoint returns the currently-published embedded MCP
// endpoint, or empty when none is set.
func resolveEmbeddedDeployMCPEndpoint() string {
	if p := embeddedMCPEndpointRef.Load(); p != nil {
		return *p
	}
	return ""
}

// installEmbeddedControlPlaneNames publishes the names on the embedded
// server's certificate into the process-wide seam.
func installEmbeddedControlPlaneNames(names []string) {
	published := append([]string(nil), names...)
	embeddedControlPlaneNamesRef.Store(&published)
}

// uninstallEmbeddedControlPlaneNames clears the names seam on server Stop.
func uninstallEmbeddedControlPlaneNames() {
	embeddedControlPlaneNamesRef.Store(nil)
}

// resolveEmbeddedControlPlaneNames returns the published names on the
// embedded server's certificate, or none when no server published them.
func resolveEmbeddedControlPlaneNames() []string {
	if p := embeddedControlPlaneNamesRef.Load(); p != nil {
		return append([]string(nil), (*p)...)
	}
	return nil
}

// installEmbeddedNodeLinkTrust publishes the embedded server's node-link
// trust source into the process-wide seam. A nil source clears it.
func installEmbeddedNodeLinkTrust(trust func(context.Context) ([]byte, error)) {
	if trust == nil {
		embeddedNodeLinkTrustRef.Store(nil)
		return
	}
	embeddedNodeLinkTrustRef.Store(&trust)
}

// uninstallEmbeddedNodeLinkTrust clears the node-link trust seam on server
// Stop.
func uninstallEmbeddedNodeLinkTrust() {
	embeddedNodeLinkTrustRef.Store(nil)
}

// resolveEmbeddedNodeLinkTrust returns the embedded server's node-link trust
// bundle, read from the control plane at the call. No published source is
// an error: the set cannot be established. An incomplete member set is the
// server's error.
func resolveEmbeddedNodeLinkTrust(ctx context.Context) ([]byte, error) {
	if p := embeddedNodeLinkTrustRef.Load(); p != nil && *p != nil {
		return (*p)(ctx)
	}
	return nil, &deployNodeLinkTrustUnavailableError{}
}

// resolveEmbeddedFleetNodeCertIssuer wraps the currently-installed embedded
// CA in an XKMSFleetNodeCertIssuer. Returns a typed error when no embedded
// server is running so the operator sees a clear diagnostic rather
// than a nil-pointer panic.
func resolveEmbeddedFleetNodeCertIssuer() (service.FleetNodeCertIssuer, error) {
	ca := currentEmbeddedFleetCA()
	if ca == nil {
		return nil, &deployNoCertIssuerError{}
	}
	return service.NewXKMSFleetNodeCertIssuer(ca)
}

// resolveEmbeddedFleetNodeProfile returns the template check of the fleet-node
// profile registered on the embedded server's CA, so a local deploy runs the
// check the CA runs when it signs. No running CA, a CA without a profile
// registry, a registry without the profile, or a profile without a template
// check is an error: the local deploy then has no check to run, and it is
// refused before anything is issued or written.
func resolveEmbeddedFleetNodeProfile() (xkmssdk.TemplateValidator, error) {
	ca := currentEmbeddedFleetCA()
	if ca == nil {
		return nil, &deployNoCertIssuerError{}
	}
	provider, ok := ca.(interface {
		Profiles() xkmssdk.ProfileRegistry
	})
	if !ok {
		return nil, &deployFleetNodeProfileUnavailableError{Reason: "the embedded CA has no profile registry"}
	}
	registry := provider.Profiles()
	if registry == nil {
		return nil, &deployFleetNodeProfileUnavailableError{Reason: "the embedded CA's profile registry is not set"}
	}
	profile, err := registry.Get(service.FleetNodeCertProfile)
	if err != nil {
		return nil, &OpError{Op: "agent deploy: read the " + service.FleetNodeCertProfile + " profile", Cause: err}
	}
	validator, ok := profile.(xkmssdk.TemplateValidator)
	if !ok || validator == nil {
		return nil, &deployFleetNodeProfileUnavailableError{Reason: "the " + service.FleetNodeCertProfile + " profile has no template check"}
	}
	return validator, nil
}

// deployFleetNodeProfileUnavailableError reports that the embedded CA gives
// no fleet-node template check, so a local deploy's node names cannot be
// checked before anything is issued.
type deployFleetNodeProfileUnavailableError struct {
	Reason string
}

// Error implements the error interface.
func (e *deployFleetNodeProfileUnavailableError) Error() string {
	return "agent deploy: the fleet node profile check is unavailable: " + e.Reason
}
