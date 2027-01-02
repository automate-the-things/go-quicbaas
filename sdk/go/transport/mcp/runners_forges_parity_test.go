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

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// =============================================================================
// go-quicbaas#606 — ListRunners / ListForges on the MCP transport.
//
// The MCP surface is a CLOSED set of tools: a method with no tool name is
// refused with a typed Unimplemented before the server is asked for anything.
// That is the fail-closed behaviour a missing verb produces here, and it is
// what these pins prevent.
// =============================================================================

// TestRunnersForgesToolsExist pins both verbs to the tool the server registers.
func TestRunnersForgesToolsExist(t *testing.T) {
	// ListRunners has no orchestratorMethodTools override: the transport's
	// generic service_method derivation already produces the tool the server
	// registers, quicbaas_orchestrator_list_runners.
	if got := ToolName("quicbaas.Orchestrator", "ListRunners"); got != "quicbaas_orchestrator_list_runners" {
		t.Errorf("ListRunners derives the tool %q, but the server registers quicbaas_orchestrator_list_runners", got)
	}
	if _, ok := orchestratorMCPTransforms["ListRunners"]; !ok {
		t.Error("ListRunners has no result decoder: the tool result would not reach the SDK type")
	}

	// ListForges is served on the tool the node derives from
	// SDLCService.ListForges.
	if got := ToolName("quicbaas.SDLC", "ListForges"); got != derivedToolName(pb.SDLCService_ListForges_FullMethodName) {
		t.Errorf("ListForges maps to the tool %q, want the derived ListForges tool", got)
	}
}
