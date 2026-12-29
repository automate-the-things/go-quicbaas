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

package orchestration

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// This file is the ORCHESTRATOR-LAYER enforcement point for the sandbox network
// dimension defined in sandbox_network.go. That file establishes the policy —
// an isolated namespace by default, host networking only as an explicit
// operator decision — and ACPBackend honors it for the containers it launches
// itself.
//
// One path bypasses that: SpawnSession's own sandbox path launches a
// caller-supplied ContainerSpec (SpawnSessionRequest.ContainerConfig), whose
// Network field the runtime passes straight to --network. Without the clamp
// below, a caller who can reach the spawn verb can ask for --network host and
// join the daemon's own network namespace, reaching every loopback-bound
// service on the host — the admin listeners, local metrics, a 127.0.0.1
// datastore. The network a sandboxed session runs in is therefore resolved the
// same way its trust level is: from operator configuration, never from the
// request.

// SandboxNetworkNotAllowedError reports a spawn request that asked for a
// container network the caller may not select — in practice, host networking,
// which removes network isolation from a session that asked to be sandboxed.
//
// It is refused rather than silently rewritten so the caller learns their
// request was not honored instead of believing they got the host namespace.
type SandboxNetworkNotAllowedError struct {
	// Requested is the network named on the request.
	Requested string

	// Effective is the network the spawn would have run in, resolved from
	// operator configuration.
	Effective container.SandboxNetwork
}

// Error implements the error interface.
func (e *SandboxNetworkNotAllowedError) Error() string {
	return "sandbox network " + strings.TrimSpace(e.Requested) +
		" not permitted: host networking is an operator decision, not a request field; " +
		"this session runs in " + e.Effective.String()
}

// requestsHostNetwork reports whether a caller-supplied network name selects
// the host's network namespace. The comparison is case-insensitive and
// whitespace-tolerant: only the runtime decides how it canonicalizes a network
// name, and a guard that a different spelling walks past is not a guard.
func requestsHostNetwork(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), string(container.SandboxNetworkHost))
}

// resolveSandboxNetwork returns the network a sandboxed spawn must run in, and
// refuses a request that asked for host networking.
//
// The effective network comes from the backend that will run the session — an
// ACP backend carries the operator's ACPBackendConfig.SandboxNetwork, and a
// fleet backend the network its launch node reports at registration
// (FleetNodeSandboxNetworkMetadataKey) — and falls back to SandboxNetworkDefault for the backends whose containers the
// orchestrator launches itself. A caller-supplied value never contributes: the
// only thing the request can do with the network is fail the spawn.
func (s *agentServiceImpl) resolveSandboxNetwork(
	backend AgentBackend,
	requested string,
) (container.SandboxNetwork, error) {
	effective := container.SandboxNetworkDefault
	switch b := backend.(type) {
	case *ACPBackend:
		effective = b.sandboxNetwork()
	case *RemoteACPBackend:
		effective = b.launchNodeSandboxNetwork()
	}
	return ResolveSandboxNetwork(effective, requested)
}

// FleetNodeSandboxNetworkMetadataKey is the registration metadata key under
// which a fleet node reports the container network its sandboxed sessions run
// in: the node's own operator configuration, resolved (pkg/fleet
// Config.EffectiveSandboxNetwork). The control plane decides a fleet spawn's
// network against it, because that node, not the control plane, launches the
// container.
const FleetNodeSandboxNetworkMetadataKey = "sandbox_network"

// launchNodeSandboxNetwork returns the network the fleet node this backend
// dispatches to runs its sandboxed containers in. A node that reports none,
// or one that is not a valid network name, is taken to run the widest
// network, SandboxNetworkHost: a tenant policy that does not list host then
// refuses the spawn rather than approving a network the node may not use.
func (b *RemoteACPBackend) launchNodeSandboxNetwork() container.SandboxNetwork {
	if b == nil || b.registration == nil {
		return container.SandboxNetworkHost
	}
	raw, ok := b.registration.Metadata[FleetNodeSandboxNetworkMetadataKey]
	if !ok || strings.TrimSpace(raw) == "" {
		return container.SandboxNetworkHost
	}
	network, err := container.ParseSandboxNetwork(raw)
	if err != nil {
		return container.SandboxNetworkHost
	}
	return network
}

// ResolveSandboxNetwork is the sandbox-network decision over an effective
// network the operator configured: a request for host networking is refused
// with *SandboxNetworkNotAllowedError (host networking is an operator
// decision, never a caller's), and otherwise the effective network stands.
// The effective network is returned in both cases.
func ResolveSandboxNetwork(effective container.SandboxNetwork, requested string) (container.SandboxNetwork, error) {
	if requestsHostNetwork(requested) {
		return effective, &SandboxNetworkNotAllowedError{Requested: requested, Effective: effective}
	}
	return effective, nil
}

// containerConfigNetwork returns the network named on a request's full
// container spec, or "" when the request carries no spec.
func containerConfigNetwork(req *SpawnSessionRequest) string {
	if req == nil || req.ContainerConfig == nil {
		return ""
	}
	return req.ContainerConfig.Network
}

// SandboxNetworkDecision is a tenant's signed sandbox-network policy's answer
// for one spawn.
type SandboxNetworkDecision struct {
	// Allow reports whether the tenant's policy lists the network.
	Allow bool

	// Reason is the policy's explanation, for the denial message.
	Reason string
}

// TenantSandboxNetworkLookup decides the network a sandboxed spawn runs in
// against the tenant's signed sandbox-network policy. A nil decision with a
// nil error means the tenant has no such policy and the operator's network
// stands; an error refuses the spawn, since a policy that cannot be read or
// verified is never treated as no policy.
type TenantSandboxNetworkLookup interface {
	DecideSandboxNetwork(ctx context.Context, tenantID string, effective container.SandboxNetwork, requested string) (*SandboxNetworkDecision, error)
}

// TenantSandboxNetworkDeniedError reports a spawn whose network, resolved from
// operator configuration, is not one the tenant's signed sandbox-network
// policy lists. A tenant policy only tightens: it never selects a network,
// it refuses one.
type TenantSandboxNetworkDeniedError struct {
	// Network is the network the spawn would have run in.
	Network container.SandboxNetwork

	// Reason is the tenant policy's explanation.
	Reason string
}

// Error implements the error interface.
func (e *TenantSandboxNetworkDeniedError) Error() string {
	return "sandbox network " + e.Network.String() + " not permitted by the tenant's sandbox-network policy: " + e.Reason
}

// authorizeTenantSandboxNetwork asks the tenant's signed sandbox-network
// policy, when the registered tenant policy provider can answer, whether the
// spawn may run in network. It runs on the same pre-side-effect chokepoint as
// resolveSandboxNetwork, after it.
func (s *agentServiceImpl) authorizeTenantSandboxNetwork(ctx context.Context, network container.SandboxNetwork, requested string) error {
	lookup, ok := s.tenantPolicies.(TenantSandboxNetworkLookup)
	if !ok {
		return nil
	}
	decision, err := lookup.DecideSandboxNetwork(ctx, TenantFromContext(ctx), network, requested)
	if err != nil {
		return fmt.Errorf("orchestration: tenant sandbox-network policy: %w", err)
	}
	if decision == nil || decision.Allow {
		return nil
	}
	return &TenantSandboxNetworkDeniedError{Network: network, Reason: decision.Reason}
}
