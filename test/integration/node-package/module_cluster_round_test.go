// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

package nodepackage

import "testing"

// TestNodePackage_NextBarrierStep: a round of unsealTogether leaves an open
// barrier alone, initialises one that never was and unseals the others.
func TestNodePackage_NextBarrierStep(t *testing.T) {
	const initializedAt = "2026-10-13T08:30:00Z"
	for _, tc := range []struct {
		name string
		st   barrierStatus
		want barrierStep
	}{
		{"unsealed", barrierStatus{InitializedAt: initializedAt}, stepNone},
		{"unsealed with no time", barrierStatus{}, stepNone},
		{"sealed and never initialised, no time", barrierStatus{Sealed: true}, stepInit},
		{"sealed and never initialised, the zero time", barrierStatus{Sealed: true, InitializedAt: "0001-01-01T00:00:00Z"}, stepInit},
		{"sealed and initialised", barrierStatus{Sealed: true, InitializedAt: initializedAt}, stepUnseal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextBarrierStep(tc.st); got != tc.want {
				t.Errorf("nextBarrierStep(%+v) = %q, want %q", tc.st, got, tc.want)
			}
		})
	}
}
