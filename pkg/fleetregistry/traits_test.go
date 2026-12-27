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
	"strings"
	"testing"
)

func TestSigningTraits(t *testing.T) {
	trait := SigningAgentTrait("ab")
	if trait != "signing-agent:ab" {
		t.Errorf("SigningAgentTrait = %q, want signing-agent:ab", trait)
	}
	if FleetNodeTraitSigningRelay != "signing-relay" {
		t.Errorf("FleetNodeTraitSigningRelay = %q, want signing-relay", FleetNodeTraitSigningRelay)
	}
	for capability, want := range map[string]bool{trait: true, FleetNodeTraitSigningRelay: false, "": false} {
		if got := IsSigningAgentTrait(capability); got != want {
			t.Errorf("IsSigningAgentTrait(%q) = %v, want %v", capability, got, want)
		}
	}
}

func TestValidSigningRootID(t *testing.T) {
	for name, tc := range map[string]struct {
		id   string
		want bool
	}{
		"32 hex characters": {strings.Repeat("0f", 16), true},
		"empty":             {"", false},
		"31 characters":     {strings.Repeat("a", 31), false},
		"33 characters":     {strings.Repeat("a", 33), false},
		"not hex":           {strings.Repeat("g", 32), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ValidSigningRootID(tc.id); got != tc.want {
				t.Errorf("ValidSigningRootID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}
