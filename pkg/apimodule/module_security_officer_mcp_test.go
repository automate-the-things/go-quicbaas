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
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// cacheClearTool is the MCP tool of the flush of the response cache every
// tenant shares.
const cacheClearTool = "quicbaas_cache_clear"

// mcpFlushTool returns the cache-clear tool handler m registers on an MCP
// server, the handler the unified server dispatches a tool call to.
func mcpFlushTool(t *testing.T, m *Module) mcpserver.ToolHandlerFunc {
	t.Helper()
	srv := mcpserver.NewMCPServer("quicbaas-test", "1.0.0")
	m.RegisterMCP(srv)
	tool := srv.GetTool(cacheClearTool)
	require.NotNil(t, tool, "the module does not register %s", cacheClearTool)
	return tool.Handler
}

// The MCP flush answers a decision the module could not make as service
// unavailable and a refusal as permission denied, each with the code the SDK
// turns back into its typed error, never as an internal error.
func TestStandaloneModule_MCPFlushClassifiesTheDecision(t *testing.T) {
	store := newSeededRoleStore(t)
	backend := func() *mcpapi.Server { return nil }

	unwired := mcpFlushTool(t, standaloneModule(t, WithMCPServer(backend)))
	result, err := unwired(store.caller(t, qrdbsdk.RoleNameSO), mcpgo.CallToolRequest{})
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPServiceUnavailable}, result.StructuredContent)

	wired := mcpFlushTool(t, standaloneModule(t, WithMCPServer(backend),
		WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store })))
	result, err = wired(store.caller(t, qrdbsdk.RoleNameOwner), mcpgo.CallToolRequest{})
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPPermissionDenied}, result.StructuredContent)
}

// The flush tool the module registers on the host's MCP server reaches the
// backend for the Security Officer alone: the seeded Owner, whom the host's
// tool authorization admits, is refused by the registered handler.
func TestStandaloneModule_RegisteredMCPFlushNeedsTheSecurityOfficer(t *testing.T) {
	store := newSeededRoleStore(t)
	svc := testutil.NewMockQuicBaaS()
	svc.On("ClearCache", mock.Anything, mock.Anything).Return(&service.ClearCacheResponse{}, nil)
	backend := mcpapi.NewServer(svc, mcpapi.DefaultConfig(), newMCPTestLogger(t))
	flush := mcpFlushTool(t, standaloneModule(t, WithMCPServer(func() *mcpapi.Server { return backend }),
		WithSecurityOfficerRoles(func() qrdbsdk.RoleNameResolver { return store })))

	result, err := flush(store.caller(t, qrdbsdk.RoleNameOwner), mcpgo.CallToolRequest{})
	require.NoError(t, err)
	require.True(t, result.IsError)
	assert.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPPermissionDenied}, result.StructuredContent)
	svc.AssertNotCalled(t, "ClearCache", mock.Anything, mock.Anything)

	result, err = flush(store.caller(t, qrdbsdk.RoleNameSO), mcpgo.CallToolRequest{})
	require.NoError(t, err)
	require.False(t, result.IsError, "the Security Officer's flush is served: %v", result.Content)
	svc.AssertNumberOfCalls(t, "ClearCache", 1)
}
