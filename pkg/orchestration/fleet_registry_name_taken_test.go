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

package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// nameTakenRegistry returns an in-memory fleet registry whose control plane
// serves a certificate for control.example and 192.0.2.1.
func nameTakenRegistry() fleetregistry.FleetRegistry {
	return NewFleetRegistry(NewMemoryTaskKV(), WithFleetControlPlaneNames(func() ([]string, error) {
		return []string{"control.example", "192.0.2.1"}, nil
	}))
}

// certAgent is an enrolled record whose certificate also names altNames.
func certAgent(nodeID, principal, host, altNames string) *fleetregistry.FleetNode {
	agent := enrolledAgent("acme", nodeID, principal, host, "claude")
	agent.Metadata[fleetregistry.FleetNodeCertNamesMetadataKey] = altNames
	return agent
}

// A certificate naming a name another registered node holds -- its
// certificate's names or the host it is dialed at -- is refused with
// *FleetNodeNameTakenError naming the holder, and nothing is registered.
func TestRegisterFleetNode_RefusesANameAnotherNodeHolds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		altName string
	}{
		{name: "the other node's identity", altName: "agent-node-1.example"},
		{name: "the other node's certificate name", altName: "node-1.example"},
		{name: "the other node's host", altName: "198.51.100.7"},
		{name: "case folded", altName: "NODE-1.EXAMPLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := nameTakenRegistry()
			ctx := context.Background()
			require.NoError(t, registry.RegisterFleetNode(ctx,
				certAgent("agent-acme-agent-node-1.example", "agent-node-1.example", "198.51.100.7:9091", "node-1.example")))

			err := registry.RegisterFleetNode(ctx,
				certAgent("agent-acme-agent-node-2.example", "agent-node-2.example", "198.51.100.8:9091", "node-2.example,"+tc.altName))
			var taken *fleetregistry.FleetNodeNameTakenError
			require.True(t, errors.As(err, &taken), "err = %v, want *FleetNodeNameTakenError", err)
			assert.True(t, errors.Is(err, fleetregistry.ErrFleetNodeNameTaken))
			assert.Equal(t, tc.altName, taken.Name)
			assert.Equal(t, "agent-acme-agent-node-1.example", taken.Holder)

			_, getErr := registry.GetFleetNode(ctx, "acme", "agent-acme-agent-node-2.example")
			assert.True(t, errors.Is(getErr, fleetregistry.ErrFleetNodeNotFound), "a refused node was registered: %v", getErr)
		})
	}
}

// A certificate naming the control plane -- by principal or by another name
// -- is refused with the control plane as the holder.
func TestRegisterFleetNode_RefusesTheControlPlanesName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		principal string
		altNames  string
		taken     string
	}{
		{name: "dns name", principal: "agent-node-3.example", altNames: "node-3.example,control.example", taken: "control.example"},
		{name: "ip address", principal: "agent-node-3.example", altNames: "192.0.2.1", taken: "192.0.2.1"},
		{name: "principal", principal: "Control.Example", altNames: "", taken: "Control.Example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := nameTakenRegistry()
			err := registry.RegisterFleetNode(context.Background(),
				certAgent("agent-acme-node-3", tc.principal, "198.51.100.9:9091", tc.altNames))
			var taken *fleetregistry.FleetNodeNameTakenError
			require.True(t, errors.As(err, &taken), "err = %v, want *FleetNodeNameTakenError", err)
			assert.Equal(t, tc.taken, taken.Name)
			assert.Equal(t, fleetregistry.FleetNodeNameHolderControlPlane, taken.Holder)
		})
	}
}

// The same node registering again is not refused for its own names: the
// guarded create reports it exists, which the registrar turns into a refresh.
func TestRegisterFleetNode_SameNodeReRegisters(t *testing.T) {
	t.Parallel()
	registry := nameTakenRegistry()
	ctx := context.Background()
	node := func() *fleetregistry.FleetNode {
		return certAgent("agent-acme-agent-node-4.example", "agent-node-4.example", "198.51.100.10:9091", "node-4.example,198.51.100.10")
	}
	require.NoError(t, registry.RegisterFleetNode(ctx, node()))

	err := registry.RegisterFleetNode(ctx, node())
	var exists *fleetregistry.FleetNodeAlreadyExistsError
	require.True(t, errors.As(err, &exists), "err = %v, want *FleetNodeAlreadyExistsError", err)
	require.NoError(t, registry.RefreshFleetNode(ctx, node()))
}

// A record no certificate registered names nothing and is not checked, and a
// failure to read the control plane's names stops the registration.
func TestRegisterFleetNode_NameCheckScope(t *testing.T) {
	t.Parallel()
	registry := nameTakenRegistry()
	ctx := context.Background()
	operator := &fleetregistry.FleetNode{ID: "op-1", TenantID: "acme", Name: "op-1", Host: "control.example:9091", NodeType: "agent-runtime"}
	require.NoError(t, registry.RegisterFleetNode(ctx, operator))

	want := errors.New("server certificate unreadable")
	failing := NewFleetRegistry(NewMemoryTaskKV(), WithFleetControlPlaneNames(func() ([]string, error) { return nil, want }))
	err := failing.RegisterFleetNode(ctx, certAgent("agent-acme-node-5", "agent-node-5", "198.51.100.11:9091", ""))
	assert.True(t, errors.Is(err, want), "err = %v, want %v", err, want)
}
