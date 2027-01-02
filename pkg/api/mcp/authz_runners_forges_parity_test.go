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

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// sdlcRunningQuicBaaS is a node whose SDLC module is up. executeSDLCForges
// reads the process-wide forge registry rather than the service, so the service
// only has to be present — which is exactly the distinction the tool gates on.
type sdlcRunningQuicBaaS struct {
	service.QuicBaaS
}

func (sdlcRunningQuicBaaS) SDLC() *service.SDLCService { return &service.SDLCService{} }

// newSDLCToolRegistry builds a tool registry over a node whose SDLC module is
// running or absent.
func newSDLCToolRegistry(t *testing.T, moduleRunning bool) *ToolRegistry {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	var svc service.QuicBaaS = testutil.NewMockQuicBaaS()
	if moduleRunning {
		svc = sdlcRunningQuicBaaS{QuicBaaS: svc}
	}
	return NewToolRegistry(svc, log)
}

// =============================================================================
// go-quicbaas#606 — the MCP half of ListRunners / ListForges parity.
//
// quicbaas_orchestrator_list_runners already existed here; ListForges is
// served on the tool the node derives from SDLCService.ListForges. This file
// pins MCP's gate on the runners tool to the same contract the other planes
// pin in their own packages:
//
//	REST: pkg/api/rest/routes_runners_forges_parity_test.go
//	gRPC: pkg/api/grpc/authz_runners_forges_parity_test.go
// =============================================================================

// TestRunnersForgesMCPPermissions pins the MCP gate on the runners tool.
func TestRunnersForgesMCPPermissions(t *testing.T) {
	want := map[string]qrdbToolResource{
		// Mirrors GET /api/v1/orchestrator/runners and
		// /quicbaas.orchestrator.v1.OrchestratorService/ListRunners.
		"quicbaas_orchestrator_list_runners": {"orchestrator", "status"},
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
