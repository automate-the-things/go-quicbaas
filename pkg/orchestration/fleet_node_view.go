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

import "github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"

// FleetNodeView is a FleetNode as a JSON transport renders it: every field
// of the record, plus the "backends" the record does not itself carry.
//
// Additive by construction: "backend" and "capabilities" are rendered
// unchanged, because the TypeScript SDK's FleetNode and the Agent Fleet UI
// read them.
type FleetNodeView struct {
	*fleetregistry.FleetNode

	// Backends is ServedBackends. Never null.
	Backends []string `json:"backends"`
}

// NewFleetNodeView renders one registration.
func NewFleetNodeView(node *fleetregistry.FleetNode) FleetNodeView {
	return FleetNodeView{FleetNode: node, Backends: node.ServedBackends()}
}

// FleetNodeViews renders a fleet listing; an empty fleet renders an empty
// list, never null.
func FleetNodeViews(nodes []*fleetregistry.FleetNode) []FleetNodeView {
	out := make([]FleetNodeView, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, NewFleetNodeView(node))
	}
	return out
}
