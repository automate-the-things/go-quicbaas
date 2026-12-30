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

package fleetregistry

import (
	"encoding/hex"
	"strings"
)

// SigningRootIDBytes is the identifier's entropy.
const SigningRootIDBytes = 16

// FleetNodeTraitSigningAgentPrefix prefixes the trait an agent advertises for each
// daemon sockets root it can mount from. Like the GPU trait of pkg/orchestration
// it rides in Capabilities and names a property of the HOST, never a backend.
const FleetNodeTraitSigningAgentPrefix = "signing-agent:"

// SigningAgentTrait is the capability an agent advertises for the sockets root
// identified by id.
func SigningAgentTrait(id string) string { return FleetNodeTraitSigningAgentPrefix + id }

// IsSigningAgentTrait reports whether capability is a signing-agent trait.
func IsSigningAgentTrait(capability string) bool {
	return strings.HasPrefix(capability, FleetNodeTraitSigningAgentPrefix)
}

// ValidSigningRootID reports whether id has the shape EnsureSigningRootID of
// pkg/orchestration writes, so a planted or truncated marker is never advertised.
func ValidSigningRootID(id string) bool {
	if len(id) != 2*SigningRootIDBytes {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// FleetNodeTraitSigningRelay marks a fleet node that can serve a session's
// signing socket from a relay over its FleetRuntime link. Like the GPU trait of
// pkg/orchestration it rides in Capabilities and names a property of the agent,
// never a backend.
const FleetNodeTraitSigningRelay = "signing-relay"
