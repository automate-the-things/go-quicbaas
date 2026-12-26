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
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestMCPSpawn_PinsAccountID asserts account_id survives the MCP tool
// arguments into the service request.
func TestMCPSpawn_PinsAccountID(t *testing.T) {
	var seen *orchestration.SpawnSessionRequest
	agentSvc := &mockAgentService{
		spawnFn: func(ctx context.Context, req *orchestration.SpawnSessionRequest) (*orchestration.SpawnSessionResponse, error) {
			seen = req
			return &orchestration.SpawnSessionResponse{SessionID: "s1", Backend: req.Backend}, nil
		},
	}
	reg := newFleetRegistry(t, agentSvc)

	if _, err := reg.ExecuteTool(tenantctx.WithTenant(context.Background(), "tenant-1"), "quicbaas_orchestrator_spawn", map[string]interface{}{
		"tenant_id":  "tenant-1",
		"project_id": "proj-1",
		"backend":    "claude",
		"account_id": "acct-pinned",
	}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if seen == nil || seen.AccountID != "acct-pinned" {
		t.Fatalf("MCP spawn dropped account_id: %+v", seen)
	}
	if seen.AccountAuto {
		t.Error("MCP spawn invented account_auto")
	}
}

// TestMCPSpawn_CarriesAccountAuto asserts account_auto and the named strategy
// reach the service layer — without them the least-usage strategy is
// unreachable over MCP.
func TestMCPSpawn_CarriesAccountAuto(t *testing.T) {
	var seen *orchestration.SpawnSessionRequest
	agentSvc := &mockAgentService{
		spawnFn: func(ctx context.Context, req *orchestration.SpawnSessionRequest) (*orchestration.SpawnSessionResponse, error) {
			seen = req
			return &orchestration.SpawnSessionResponse{SessionID: "s1", Backend: req.Backend}, nil
		},
	}
	reg := newFleetRegistry(t, agentSvc)

	if _, err := reg.ExecuteTool(tenantctx.WithTenant(context.Background(), "tenant-1"), "quicbaas_orchestrator_spawn", map[string]interface{}{
		"tenant_id":        "tenant-1",
		"project_id":       "proj-1",
		"backend":          "claude",
		"account_auto":     true,
		"account_strategy": "least_usage",
	}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	if seen == nil || !seen.AccountAuto || seen.AccountStrategy != "least_usage" {
		t.Fatalf("MCP spawn dropped account_auto/account_strategy: %+v", seen)
	}
}
