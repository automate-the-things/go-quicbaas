//go:build mcp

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

package mcp

import (
	"testing"
)

// =============================================================================
// go-quicbaas#606 — the MCP half of ListRunners / ListForges parity.
//
// quicbaas_orchestrator_list_runners already existed here; sdlc_forges did not
// exist anywhere but REST. Both are now served on every transport, so this file
// pins MCP's gate and MCP's rendering to the same contract the other planes
// pin in their own packages:
//
//	REST: pkg/api/rest/routes_runners_forges_parity_test.go
//	gRPC: pkg/api/grpc/authz_runners_forges_parity_test.go
// =============================================================================

// TestRunnersForgesMCPPermissions pins the MCP gate on both tools.
func TestRunnersForgesMCPPermissions(t *testing.T) {
	want := map[string]qrdbToolResource{
		// Mirrors GET /api/v1/orchestrator/runners and
		// /quicbaas.orchestrator.v1.OrchestratorService/ListRunners.
		"quicbaas_orchestrator_list_runners": {"orchestrator", "status"},
		// Mirrors GET /api/v1/sdlc/forges and
		// /quicbaas.sdlc.v1.SDLCService/ListForges.
		"sdlc_forges": {"sdlc", "read"},
	}

	for tool, expected := range want {
		got, ok := qrdbToolExactMapping[tool]
		if !ok {
			t.Errorf("tool %q has no permission mapping: the authz gate is default-deny, "+
				"so it would be invisible in tools/list", tool)
			continue
		}
		if got != expected {
			t.Errorf("tool %q is gated %v, but REST and gRPC gate the same verb %v; "+
				"the grant must not depend on which transport carried the call",
				tool, got, expected)
		}
	}
}
