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
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// sandboxNetwork returns the container network this backend launches sandboxed
// sessions in, resolving the unset configuration value to
// SandboxNetworkDefault.
//
// A configured value that does not parse is NOT silently replaced by the
// operator's intent-of-the-day: it falls back to the isolated default, which is
// the safe direction, and says so once. An operator who configured host
// networking is also warned once, because that configuration turns off half of
// what sandboxing provides and should be visible in the log of every daemon
// that runs with it.
func (b *ACPBackend) sandboxNetwork() container.SandboxNetwork {
	network, err := container.ParseSandboxNetwork(b.config.SandboxNetwork.String())
	if err != nil {
		b.sandboxNetworkWarning.Do(func() {
			if b.logger != nil {
				b.logger.Warnf("acp_backend: invalid sandbox_network %q (%v); using %s",
					b.config.SandboxNetwork, err, container.SandboxNetworkDefault)
			}
		})
		return container.SandboxNetworkDefault
	}
	if !network.IsolatesHost() {
		b.sandboxNetworkWarning.Do(func() {
			if b.logger != nil {
				b.logger.Warnf("acp_backend: sandbox_network=%s — sandboxed sessions share the host network namespace "+
					"and can reach every loopback-bound service on this host; this is operator-configured, not the default",
					network)
			}
		})
	}
	return network
}
