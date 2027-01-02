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
	"encoding/json"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
)

// RegisterMCP registers every quicbaas registry tool as a real MCP tool on
// the unified server's shared mcp-go server, carrying the tool's own
// declared input schema (the same schema the bespoke JSON-RPC server
// advertises via tools/list), so the real MCP surface is wire-equivalent to
// the legacy plane tool for tool. Tool names are sanitized into the MCP
// tool-name charset (mcpapi.ToolName); dispatch runs against the original
// registry name.
//
// Dispatch late-binds through the resolver exactly like the gRPC and HTTP
// surfaces: until the MCP wiring composes, every tool answers a tool error.
//
// go-qrdb gives a hand-registered tool no permission: its MCP server refuses
// every call to one unless the module declares it public, and a tool that
// reaches data is never declared public here. Every tool registered below is
// therefore refused on the unified server; the module's operations are
// reached over MCP through the tools go-qrdb derives from its gRPC methods
// (RegisterGRPC), each under its method's (qrdb.v1.permission) option.
func (m *Module) RegisterMCP(srv *mcpserver.MCPServer) {
	if m.resolveMCP == nil {
		return
	}

	for _, spec := range mcpapi.ModuleTools() {
		schema, err := json.Marshal(spec.InputSchema)
		if err != nil || len(spec.InputSchema) == 0 {
			// A tool without a marshalable schema still registers, with
			// an open object schema, so the surface never silently
			// shrinks.
			schema = json.RawMessage(`{"type":"object"}`)
		}
		tool := mcpgo.NewToolWithRawSchema(spec.Tool, spec.Description, schema)
		srv.AddTool(tool, m.mcpToolHandler(spec))
	}
}

// MCPToolPermissions is the permission each module tool requires:
// permission-mapped tools carry their qrdb-canonical resource:action, and
// the discovery and health tools the identity-gated sentinel. Tools with no
// mapping in the canonical MCP authorization tables (authz_qrdb.go) are
// omitted. go-qrdb no longer grants from this table; it reads it only to
// refuse declaring public a tool the table maps to a permission that reaches
// data.
func (m *Module) MCPToolPermissions() map[string]qrdbsdk.Permission {
	specs := mcpapi.ModuleTools()
	perms := make(map[string]qrdbsdk.Permission, len(specs))
	for _, spec := range specs {
		switch {
		case spec.Public:
			perms[spec.Tool] = qrdbsdk.PermissionIdentityGated
		case spec.Resource != "" && spec.Action != "":
			perms[spec.Tool] = qrdbsdk.Permission(spec.Resource + ":" + spec.Action)
		}
	}
	return perms
}

// mcpToolHandler adapts one registry tool to an mcp-go tool handler with
// lazy backend resolution.
func (m *Module) mcpToolHandler(spec mcpapi.ToolSpec) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		if spec.Resource != "" && spec.Action != "" {
			if err := m.requireSecurityOfficer(ctx, qrdbsdk.Permission(spec.Resource+":"+spec.Action)); err != nil {
				return mcpapi.ToolErrorResult(m.log, spec.Name, securityOfficerToolError(err)), nil
			}
		}
		backend := m.resolveMCP()
		if backend == nil {
			return mcpapi.ToolErrorResult(m.log, spec.Name, &SurfaceComposingError{Surface: "mcp surface"}), nil
		}

		result, err := backend.InvokeTool(ctx, spec.Name, mcpapi.ToolArguments(spec.Name, req))
		if err != nil {
			return mcpapi.ToolErrorResult(m.log, spec.Name, err), nil
		}
		out, err := json.Marshal(result)
		if err != nil {
			return mcpgo.NewToolResultError("result encoding failed: " + err.Error()), nil
		}
		return mcpgo.NewToolResultText(string(out)), nil
	}
}
