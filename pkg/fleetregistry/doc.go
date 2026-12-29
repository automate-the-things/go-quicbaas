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

// Package fleetregistry holds the fleet node types that core and the agent base
// share: the host and device samples a node reports on its heartbeat, the signing
// traits it advertises, its reachability, and the error for an inventory record
// that cannot be trusted; and the fleet node record, its filter, the registry
// interface, its inputs and its typed errors. It imports neither.
package fleetregistry
