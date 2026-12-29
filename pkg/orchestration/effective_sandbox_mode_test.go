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
	"testing"

	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// TestSpawnRequest_EffectiveSandboxMode verifies the backend-level request
// helper maps legacy Sandboxed bool to the new mode.
func TestSpawnRequest_EffectiveSandboxMode(t *testing.T) {
	cases := []struct {
		name string
		req  SpawnRequest
		want sandboxpolicy.SandboxMode
	}{
		{"explicit_required_wins", SpawnRequest{SandboxMode: sandboxpolicy.SandboxModeRequired, Sandboxed: false}, sandboxpolicy.SandboxModeRequired},
		{"explicit_none_wins_over_sandboxed_true", SpawnRequest{SandboxMode: sandboxpolicy.SandboxModeNone, Sandboxed: true}, sandboxpolicy.SandboxModeNone},
		{"legacy_sandboxed_true_becomes_required", SpawnRequest{Sandboxed: true}, sandboxpolicy.SandboxModeRequired},
		{"legacy_sandboxed_false_stays_default", SpawnRequest{}, sandboxpolicy.SandboxModeDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.req.EffectiveSandboxMode(); got != tc.want {
				t.Errorf("EffectiveSandboxMode() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSpawnSessionRequest_EffectiveSandboxMode mirrors the backend-level
// check for the orchestrator-facing request type.
func TestSpawnSessionRequest_EffectiveSandboxMode(t *testing.T) {
	cases := []struct {
		name string
		req  SpawnSessionRequest
		want sandboxpolicy.SandboxMode
	}{
		{"explicit_required", SpawnSessionRequest{SandboxMode: sandboxpolicy.SandboxModeRequired}, sandboxpolicy.SandboxModeRequired},
		{"explicit_none_overrides_legacy", SpawnSessionRequest{SandboxMode: sandboxpolicy.SandboxModeNone, Sandboxed: true}, sandboxpolicy.SandboxModeNone},
		{"legacy_sandboxed_true", SpawnSessionRequest{Sandboxed: true}, sandboxpolicy.SandboxModeRequired},
		{"zero_value", SpawnSessionRequest{}, sandboxpolicy.SandboxModeDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.req.EffectiveSandboxMode(); got != tc.want {
				t.Errorf("EffectiveSandboxMode() = %v, want %v", got, tc.want)
			}
		})
	}
}
