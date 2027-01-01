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

package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestExecuteOrchestratorAttention_ModuleNotRunning proves both new tools
// answer "unavailable" rather than panicking or reaching for a nil pointer
// when the SDLC module is absent from this node.
func TestExecuteOrchestratorAttention_ModuleNotRunning(t *testing.T) {
	t.Parallel()
	reg := newFactoryRegistry(t, nil)

	if _, err := reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_list",
		map[string]interface{}{"tenant_id": "tenant-a"}); err == nil {
		t.Fatal("attention_list with no SDLC module: want an error, got none")
	}
	if _, err := reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_resolve",
		map[string]interface{}{"tenant_id": "tenant-a", "task_id": "t1", "action": "readmit"}); err == nil {
		t.Fatal("attention_resolve with no SDLC module: want an error, got none")
	}
}

// TestExecuteOrchestratorAttention_InboxNotWired proves both tools answer
// "unavailable" — rather than a nil-pointer panic — for a node whose SDLC
// module is running but whose attention inbox never got constructed (a
// zero-value *service.SDLCService, the same double
// TestSDLCForgesToolIsDispatchable uses for "module present").
func TestExecuteOrchestratorAttention_InboxNotWired(t *testing.T) {
	t.Parallel()
	reg := newFactoryRegistry(t, &service.SDLCService{})

	if _, err := reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_list",
		map[string]interface{}{"tenant_id": "tenant-a"}); err == nil {
		t.Fatal("attention_list with no inbox wired: want an error, got none")
	}
	if _, err := reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_resolve",
		map[string]interface{}{"tenant_id": "tenant-a", "task_id": "t1", "action": "readmit"}); err == nil {
		t.Fatal("attention_resolve with no inbox wired: want an error, got none")
	}
}

// TestAttentionTools_ActForTheBoundTenant: the inbox is read and resolved in
// the caller's bound tenant.
func TestAttentionTools_ActForTheBoundTenant(t *testing.T) {
	t.Parallel()
	reg, _ := newMCPSDLCRegistry(t)
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err := reg.ExecuteTool(ctx, "quicbaas_orchestrator_attention_list",
		map[string]interface{}{"tenant_id": "tenant-a"})
	require.NoError(t, err)

	_, err = reg.ExecuteTool(ctx, "quicbaas_orchestrator_attention_resolve",
		map[string]interface{}{"task_id": "t1", "action": "readmit"})
	var invalid *sdlc.InvalidInputError
	if errors.As(err, &invalid) && invalid.Field == "tenant_id" {
		t.Fatalf("resolve did not act for the bound tenant: %v", err)
	}
}

// TestAttentionTools_RefuseAnUnboundCaller proves both tools refuse a caller
// bound to no tenant, whether or not it names one.
func TestAttentionTools_RefuseAnUnboundCaller(t *testing.T) {
	t.Parallel()
	reg, _ := newMCPSDLCRegistry(t)
	var missing *tenantctx.MissingTenantError

	_, err := reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_list",
		map[string]interface{}{"tenant_id": "tenant-a"})
	require.ErrorAs(t, err, &missing)

	_, err = reg.ExecuteTool(context.Background(), "quicbaas_orchestrator_attention_resolve",
		map[string]interface{}{"task_id": "t1", "action": "readmit"})
	require.ErrorAs(t, err, &missing)
}
