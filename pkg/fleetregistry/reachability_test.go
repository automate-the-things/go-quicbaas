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
	"encoding/json"
	"testing"
)

func TestFleetNodeReachabilityWireValues(t *testing.T) {
	for value, want := range map[FleetNodeReachability]string{
		FleetNodeReachable:              `"reachable"`,
		FleetNodeReachabilityUnverified: `"unverified"`,
	} {
		got, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", value, err)
		}
		if string(got) != want {
			t.Errorf("Marshal(%q) = %s, want %s", value, got, want)
		}
	}
}
