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

// FleetNodeReachability is what the control plane last learned about whether
// it can dial a fleet node at its registered address.
type FleetNodeReachability string

const (
	// FleetNodeReachable means the control plane resolved and dialed the
	// node's address when it registered.
	FleetNodeReachable FleetNodeReachability = "reachable"

	// FleetNodeReachabilityUnverified means the address was registered
	// without a probe: a control plane with no prober wired, or a record
	// re-published from a heartbeat.
	FleetNodeReachabilityUnverified FleetNodeReachability = "unverified"
)
