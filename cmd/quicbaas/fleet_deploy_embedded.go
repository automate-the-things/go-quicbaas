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
	"sync/atomic"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// embeddedFleetCARef is an atomic pointer to the CA of whichever
// embedded quicbaasd is currently running under the desktop process.
// `installEmbeddedFleetCA` publishes the CA when the server starts;
// `uninstallEmbeddedFleetCA` clears it on Stop.
//
// The agent-deploy factory consults this pointer via the
// resolveFleetNodeCertIssuer seam to mint daemon identities against the
// embedded CA. Invocations that happen before the embedded server is
// ready (or from a CLI process without an embedded server) get a typed
// error telling the operator where to run the command from.
var embeddedFleetCARef atomic.Pointer[xkmssdk.TrustedCA]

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
var embeddedNodeLinkTrustRef atomic.Pointer[func() []byte]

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

// installEmbeddedFleetCA publishes the running server's CA into the
// process-wide seam. Called by EmbeddedServerBinding.Start after
// server.initializeCA has completed.
func installEmbeddedFleetCA(ca xkmssdk.TrustedCA) {
	embeddedFleetCARef.Store(&ca)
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
func installEmbeddedNodeLinkTrust(trust func() []byte) {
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

// resolveEmbeddedNodeLinkTrust returns the embedded server's current
// node-link trust bundle, or none when no server published a source.
func resolveEmbeddedNodeLinkTrust() []byte {
	if p := embeddedNodeLinkTrustRef.Load(); p != nil && *p != nil {
		return (*p)()
	}
	return nil
}

// resolveEmbeddedFleetNodeCertIssuer wraps the currently-installed embedded
// CA in an XKMSFleetNodeCertIssuer. Returns a typed error when no embedded
// server is running so the operator sees a clear diagnostic rather
// than a nil-pointer panic.
func resolveEmbeddedFleetNodeCertIssuer() (service.FleetNodeCertIssuer, error) {
	caPtr := embeddedFleetCARef.Load()
	if caPtr == nil || *caPtr == nil {
		return nil, &deployNoCertIssuerError{}
	}
	return service.NewXKMSFleetNodeCertIssuer(*caPtr)
}
