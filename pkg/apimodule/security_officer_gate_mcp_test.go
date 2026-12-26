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

package apimodule

import (
	"context"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestSecurityOfficerGate_MCPTools proves every tool reserved for the Security
// Officer refuses the system Owner before its backend is resolved, and lets
// the Security Officer through to it.
func TestSecurityOfficerGate_MCPTools(t *testing.T) {
	resolved := 0
	m := newMCPModule(t, func() *mcpapi.Server {
		resolved++
		return nil
	})

	call := func(spec mcpapi.ToolSpec, roleName string) mcptransport.ToolError {
		ctx := qrdbsdk.WithIdentity(context.Background(), systemRoleIdentity(qrdbsdk.SystemTenantID, roleName))
		result, err := m.mcpToolHandler(spec)(ctx, mcpgo.CallToolRequest{})
		require.NoError(t, err)
		require.True(t, result.IsError)
		toolErr, ok := result.StructuredContent.(mcptransport.ToolError)
		require.True(t, ok, "structured content is %T", result.StructuredContent)
		return toolErr
	}

	reserved := map[string]bool{}
	for _, spec := range mcpapi.ModuleTools() {
		if !permission.SecurityOfficerOnly(qrdbsdk.Permission(spec.Resource + ":" + spec.Action)) {
			continue
		}
		reserved[spec.Name] = true

		resolved = 0
		assert.Equal(t, mcptransport.MCPPermissionDenied, call(spec, qrdbsdk.RoleNameOwner).Code, spec.Name)
		assert.Zero(t, resolved, "%s: the Owner's call reached the backend", spec.Name)

		assert.Equal(t, mcptransport.MCPServiceUnavailable, call(spec, qrdbsdk.RoleNameSO).Code, spec.Name)
		assert.Equal(t, 1, resolved, "%s: the Security Officer's call did not reach the backend", spec.Name)
	}
	for _, tool := range []string{
		"quicbaas_cache_clear",
		"quicbaas_cache_config_update",
		"quicbaas_embedding_cache_clear",
		"quicbaas_embedding_set_default",
	} {
		assert.True(t, reserved[tool], "%s is not reserved", tool)
	}
}
