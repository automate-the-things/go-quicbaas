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

package service

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestFleetRegistryAuditor_ForwardsRegistryMutations: a mutation of the
// registry reaches the facade's audit sink with every field it carries.
func TestFleetRegistryAuditor_ForwardsRegistryMutations(t *testing.T) {
	t.Parallel()
	sink := &recordingReleaseAuditor{}
	registry := fleetregistry.NewFleetRegistry(qrdbsdk.NewMemoryKVStore(), fleetregistry.WithAuditor(newFleetRegistryAuditor(sink)))
	node := &fleetregistry.FleetNode{ID: "node-1", TenantID: "tenant-a", Name: "node-1", Host: "host-1", NodeType: "claude-code", Backend: "acp"}
	if err := registry.RegisterFleetNode(context.Background(), node); err != nil {
		t.Fatalf("RegisterFleetNode: %v", err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	want := orchestration.StoreAuditEvent{
		TenantID: "tenant-a", Resource: "orchestration_agent", ResourceID: "node-1", Action: "create", Success: true,
	}
	if len(sink.events) != 1 || sink.events[0] != want {
		t.Fatalf("events = %+v, want only %+v", sink.events, want)
	}
}

// TestFleetRegistryAuditor_NilSinkDisablesAuditing: without a sink the registry
// gets a nil auditor, not an adapter that would panic on the first mutation.
func TestFleetRegistryAuditor_NilSinkDisablesAuditing(t *testing.T) {
	t.Parallel()
	if got := newFleetRegistryAuditor(nil); got != nil {
		t.Fatalf("auditor = %v, want nil", got)
	}
}
