//go:build !integration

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

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The registry's refusal of a colliding certificate name reaches the enrol
// handler through the registrar as *fleetregistry.FleetNodeNameTakenError,
// not turned into a refresh or anything else.
func TestFleetRegistrarAdapter_CarriesTheNameTakenRefusal(t *testing.T) {
	registry := orchestration.NewFleetRegistry(orchestration.NewMemoryTaskKV(),
		orchestration.WithFleetControlPlaneNames(func() ([]string, error) { return []string{"control.example"}, nil }))
	a := newFleetRegistrarAdapter(registry)

	err := a.RegisterFleetNode(context.Background(), &iam.FleetRegistrarRequest{
		NodeID:   "agent-default-agent-node-1",
		TenantID: "default",
		Name:     "agent-default-agent-node-1",
		Host:     "198.51.100.7:9091",
		Metadata: map[string]string{
			fleetregistry.FleetNodePrincipalMetadataKey: "agent-node-1",
			fleetregistry.FleetNodeCertNamesMetadataKey: "node-1.example,control.example",
		},
	})
	var taken *fleetregistry.FleetNodeNameTakenError
	require.True(t, errors.As(err, &taken), "err = %v, want *FleetNodeNameTakenError", err)
	assert.Equal(t, "control.example", taken.Name)
	assert.Equal(t, fleetregistry.FleetNodeNameHolderControlPlane, taken.Holder)
}
