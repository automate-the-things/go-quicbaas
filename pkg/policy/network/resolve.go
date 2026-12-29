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

package network

import (
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// SandboxNetworkNotAllowedError reports a request for a container network the
// caller may not select — in practice, host networking, which removes network
// isolation from a workload that asked to be sandboxed.
//
// It is refused rather than silently rewritten so the caller learns their
// request was not honored instead of believing they got the host namespace.
type SandboxNetworkNotAllowedError struct {
	// Requested is the network named on the request.
	Requested string

	// Effective is the network the workload would have run in, resolved from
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
