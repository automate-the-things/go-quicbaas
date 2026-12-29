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

// Matches reports whether fleet node satisfies every populated field of the
// filter. An empty field matches everything; a nil filter matches every
// fleet node.
//
// It is a method on the filter, exported, for the same reason
// JobFilter.Matches is: "does this record satisfy this narrowing" is the one
// answer the registry, the paged listing and every transport double must
// share, and a second copy of it is how a filter comes to mean two things.
func (filter *FleetNodeFilter) Matches(agent *FleetNode) bool {
	if agent == nil {
		return false
	}
	if filter == nil {
		return true
	}
	if filter.Host != "" && agent.Host != filter.Host {
		return false
	}
	if filter.Status != "" && agent.Status != filter.Status {
		return false
	}
	if filter.NodeType != "" && agent.NodeType != filter.NodeType {
		return false
	}
	if filter.Backend != "" && !FleetNodeServesBackend(agent, filter.Backend) {
		return false
	}
	if filter.Model != "" && agent.Model != filter.Model {
		return false
	}
	return true
}

// FleetNodeServesBackend reports whether the fleet node can run the named backend,
// as its primary Backend or as one of its Capabilities.
//
// ONE DAEMON SERVES SEVERAL BACKENDS FROM ONE RECORD. A daemon started with
// --backends acp serves claude, codex and opencode; the registrar records the
// first as the primary Backend and the whole list in Capabilities. Matching
// only the primary made a backend filter answer for one of the three and hide
// the daemon from the other two — which is how the remote backend resolver,
// whose candidate list comes from ListFleetNodes(&FleetNodeFilter{Backend: name}),
// found no daemon for a task routed on "codex" and dispatched it in-process
// instead (go-quicbaas#681).
//
// This is membership, not a redefinition of Backend: the primary keeps its
// meaning.
//
// Exported because it is THE answer to "can this fleet node run this backend", and
// it had three copies — this filter, findFleetNodeByBackend in control_loop.go,
// and pickDaemon in pkg/server/lifecycle_remote_resolver.go. Three copies of a
// vocabulary is how a vocabulary drifts, and only one of the three was
// consulted on the path that broke. There is now one.
func FleetNodeServesBackend(agent *FleetNode, backend string) bool {
	if agent.Backend == backend {
		return true
	}
	for _, capability := range agent.Capabilities {
		if capability == backend {
			return true
		}
	}
	return false
}

// FacetBase returns a copy of the filter narrowed to its base half — host,
// type and model, which no facet counts.
func (f *FleetNodeFilter) FacetBase() *FleetNodeFilter {
	if f == nil {
		return nil
	}
	return &FleetNodeFilter{Host: f.Host, NodeType: f.NodeType, Model: f.Model, Limit: f.Limit}
}

// MatchesFacets reports whether agent satisfies the filter's faceted half.
func (f *FleetNodeFilter) MatchesFacets(agent *FleetNode) bool {
	if agent == nil {
		return false
	}
	if f == nil {
		return true
	}
	if f.Status != "" && agent.Status != f.Status {
		return false
	}
	return f.Backend == "" || FleetNodeServesBackend(agent, f.Backend)
}
