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
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// TestReconcileAgentCapacity_IgnoresWhatItCannotAct uses the reconciler directly
// for the shapes the registry never reaches it with, so a future caller cannot
// discover them the hard way.
func TestReconcileAgentCapacity_IgnoresWhatItCannotAct(t *testing.T) {
	t.Parallel()

	assert.False(t, reconcileFleetNodeCapacity(nil, &FleetNodeObservation{MaxConcurrentJobs: 4}))
	assert.False(t, reconcileFleetNodeCapacity(&FleetNode{}, nil))
	assert.False(t, reconcileFleetNodeCapacity(&FleetNode{MaxConcurrentJobs: 4},
		&FleetNodeObservation{MaxConcurrentJobs: -1}), "a negative count is not a capacity")
	assert.False(t, reconcileFleetNodeCapacity(&FleetNode{MaxConcurrentJobs: 4},
		&FleetNodeObservation{MaxConcurrentJobs: 4}), "reporting the count already held changes nothing")
}

// TestReconcileAgentBackends_SigningRelayTrait: a heartbeat that reports the
// relay adds the trait, one that reports none removes it, and one that says
// nothing about it — an older build — leaves it as registered.
func TestReconcileAgentBackends_SigningRelayTrait(t *testing.T) {
	on, off := true, false
	for name, tc := range map[string]struct {
		registered []string
		relay      *bool
		want       bool
	}{
		"reported, not registered": {[]string{"codex"}, &on, true},
		"withdrawn":                {[]string{"codex", FleetNodeTraitSigningRelay}, &off, false},
		"silent keeps it":          {[]string{"codex", FleetNodeTraitSigningRelay}, nil, true},
		"silent, never had it":     {[]string{"codex"}, nil, false},
		"reported twice is once":   {[]string{"codex", FleetNodeTraitSigningRelay}, &on, true},
	} {
		agent := &FleetNode{Backend: "codex", Capabilities: tc.registered}
		reconcileFleetNodeBackends(agent, &FleetNodeObservation{Backends: []string{"codex"}, SigningRelay: tc.relay})
		count := 0
		for _, capability := range agent.Capabilities {
			if capability == FleetNodeTraitSigningRelay {
				count++
			}
		}
		if got := slices.Contains(agent.Capabilities, FleetNodeTraitSigningRelay); got != tc.want || count > 1 {
			t.Errorf("%s: capabilities = %v, want relay=%v once", name, agent.Capabilities, tc.want)
		}
	}
}

// TestReconcileAgentBackends_SigningTraits: a heartbeat that reports the list
// replaces the record's signing traits, an empty list clears them, and one
// that reports nothing keeps them — with the gpu trait kept throughout.
func TestReconcileAgentBackends_SigningTraits(t *testing.T) {
	t.Parallel()
	const oldID, newID = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	record := func() *FleetNode {
		return &FleetNode{Backend: "codex", Capabilities: []string{"codex", FleetNodeTraitGPU, SigningAgentTrait(oldID)}}
	}
	cases := map[string]struct {
		signing []string
		want    []string
	}{
		"unreported keeps": {signing: nil, want: []string{"codex", FleetNodeTraitGPU, SigningAgentTrait(oldID)}},
		"empty clears":     {signing: []string{}, want: []string{"codex", FleetNodeTraitGPU}},
		"list replaces":    {signing: []string{newID}, want: []string{"codex", FleetNodeTraitGPU, SigningAgentTrait(newID)}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			agent := record()
			reconcileFleetNodeBackends(agent, &FleetNodeObservation{Backends: []string{"codex"}, SigningAgents: tc.signing})
			if strings.Join(agent.Capabilities, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("capabilities = %v, want %v", agent.Capabilities, tc.want)
			}
		})
	}
	bad := &FleetNodeObservation{Backends: []string{"codex"}, SigningAgents: []string{"not-an-id"}}
	if err := bad.Validate(); !errors.Is(err, ErrFleetRegistryInvalidInput) {
		t.Fatalf("a malformed signing identifier: %v, want refused", err)
	}
}

// seedCorruptAgent writes bytes that are not a valid agent record at the key
// the registry itself derives for (tenantID, agentID), so the corruption is
// observed exactly where the registry looks for the record.
func seedCorruptAgent(t *testing.T, kv interfaces.KVStore, tenantID, agentID string) {
	t.Helper()
	key, err := fleetNodeKey(tenantID, agentID)
	if err != nil {
		t.Fatalf("fleetNodeKey(%s, %s): %v", tenantID, agentID, err)
	}
	if err := kv.Put(context.Background(), key, []byte("{not json")); err != nil {
		t.Fatalf("seed corrupt agent record: %v", err)
	}
}

// TestAgentRegistry_CorruptRecord covers the decode-failure branch on the
// registry's mutating paths. Each one loads the current record before writing
// its successor, so a record the registry cannot decode must abort the mutation
// under the marshal sentinel rather than be silently overwritten. (GetFleetNode's
// read path and the ListFleetNodes skip branch are covered by registry_test.go.)
func TestAgentRegistry_CorruptRecord(t *testing.T) {
	const (
		tenantID = "t"
		agentID  = "a"
	)

	cases := []struct {
		name   string
		invoke func(context.Context, FleetRegistry) error
	}{
		{
			name: "UpdateFleetNode",
			invoke: func(ctx context.Context, reg FleetRegistry) error {
				return reg.UpdateFleetNode(ctx, &FleetNode{ID: agentID, TenantID: tenantID})
			},
		},
		{
			name: "RemoveFleetNode",
			invoke: func(ctx context.Context, reg FleetRegistry) error {
				return reg.RemoveFleetNode(ctx, tenantID, agentID)
			},
		},
		{
			name: "Heartbeat",
			invoke: func(ctx context.Context, reg FleetRegistry) error {
				return reg.Heartbeat(ctx, tenantID, agentID, nil)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kv := qrdbsdk.NewMemoryKVStore()
			seedCorruptAgent(t, kv, tenantID, agentID)

			err := tc.invoke(context.Background(), NewFleetRegistry(kv))
			var re *FleetRegistryError
			if !errors.As(err, &re) || !errors.Is(re, ErrFleetRegistryMarshal) {
				t.Fatalf("want FleetRegistryError(marshal), got %T: %v", err, err)
			}
		})
	}
}
