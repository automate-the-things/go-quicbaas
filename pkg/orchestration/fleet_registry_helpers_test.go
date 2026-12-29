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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// enrolledAgent builds the registration the mTLS register handler produces for
// a daemon: a record owned by the certificate CommonName it authenticated as.
func enrolledAgent(tenantID, nodeID, principal, host string, backends ...string) *fleetregistry.FleetNode {
	primary := ""
	if len(backends) > 0 {
		primary = backends[0]
	}
	return &fleetregistry.FleetNode{
		ID:           nodeID,
		TenantID:     tenantID,
		Name:         nodeID,
		Host:         host,
		Backend:      primary,
		Capabilities: backends,
		NodeType:     "agent-runtime",
		Kind:         fleetregistry.FleetNodeKindDaemon,
		Status:       fleetregistry.FleetNodeStatusRegistered,
		Metadata: map[string]string{
			fleetregistry.FleetNodePrincipalMetadataKey: principal,
		},
	}
}

// seedAgent registers one agent and fails the test if registration fails.
func seedAgent(t *testing.T, registry fleetregistry.FleetRegistry, tenantID, nodeID string) {
	t.Helper()
	agent := &fleetregistry.FleetNode{
		ID: nodeID, TenantID: tenantID, Name: nodeID, Host: "host-1", NodeType: "claude-code", Backend: "acp",
	}
	if err := registry.RegisterFleetNode(context.Background(), agent); err != nil {
		t.Fatalf("RegisterFleetNode(%s): %v", nodeID, err)
	}
}

// scanDeniedKV is a store that refuses every scan with err.
type scanDeniedKV struct {
	interfaces.KVStore
	err error
}

func (d *scanDeniedKV) Scan(context.Context, string, func(string, []byte) error) error { return d.err }
