//go:build mcp

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
)

// =============================================================================
// Tools a module serves. This package defines each tool and its permission;
// the module that implements it injects the handler.
// =============================================================================

// ModuleToolHandler answers one call of a module's tool.
type ModuleToolHandler func(ctx context.Context, args map[string]interface{}) (interface{}, error)

// moduleTools names every tool whose handler a module injects.
var moduleTools = map[string]struct{}{
	"sdlc_bind":                               {},
	"sdlc_unbind":                             {},
	"sdlc_binding":                            {},
	"sdlc_delivery":                           {},
	"sdlc_forges":                             {},
	"sdlc_onboard":                            {},
	"sdlc_project_onboard":                    {},
	"sdlc_conformance":                        {},
	"sdlc_open_work":                          {},
	"sdlc_reviewer":                           {},
	"sdlc_reviewer_set":                       {},
	"sdlc_reviewer_clear":                     {},
	"sdlc_issue_create":                       {},
	"sdlc_collaborators":                      {},
	"sdlc_adopt_issue":                        {},
	"quicbaas_sdlc_worker_image":              {},
	"quicbaas_sdlc_worker_image_refresh":      {},
	"quicbaas_orchestrator_attention_list":    {},
	"quicbaas_orchestrator_attention_resolve": {},
}

// isModuleTool reports whether a module serves the tool name.
func isModuleTool(name string) bool {
	_, ok := moduleTools[name]
	return ok
}

// ModuleToolNames returns the names of the tools a module serves, in no
// particular order.
func ModuleToolNames() []string {
	names := make([]string, 0, len(moduleTools))
	for name := range moduleTools {
		names = append(names, name)
	}
	return names
}

// SetModuleTools injects the handlers of the modules' tools, by tool name. It
// is called while the registry is assembled, before the registry serves; a
// name that is not a module's tool is never routed to its handler.
func (r *ToolRegistry) SetModuleTools(handlers map[string]ModuleToolHandler) {
	r.moduleHandlers = handlers
}

// SetModuleTools injects the handlers of the modules' tools into the server's
// tool registry.
func (s *Server) SetModuleTools(handlers map[string]ModuleToolHandler) {
	if s.tools != nil {
		s.tools.SetModuleTools(handlers)
	}
}

// executeModuleTool answers one of the modules' tools with its injected
// handler, and refuses as unavailable when no module serves it on this node.
func (r *ToolRegistry) executeModuleTool(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	if !isModuleTool(name) {
		return nil, api.NewUnknownToolError(name)
	}
	handler := r.moduleHandlers[name]
	if handler == nil {
		return nil, api.NewServiceUnavailableError(name)
	}
	return handler(ctx, args)
}

// ToolString reads the string argument key, or "" when it is absent or of
// another type.
func ToolString(args map[string]interface{}, key string) string { return getString(args, key) }

// ToolInt reads the integer argument key, or 0 when it is absent or of another
// type.
func ToolInt(args map[string]interface{}, key string) int { return getInt(args, key) }

// MarshalToolResult renders v as the orchestrator tools render their results.
func MarshalToolResult(v interface{}) (interface{}, error) { return marshalResult(v) }

// OrchestratorTenantContext resolves the tenant an orchestrator tool acts for:
// the caller's bound tenant, which a tenant_id argument may only repeat.
func OrchestratorTenantContext(ctx context.Context, args map[string]interface{}) (context.Context, string, error) {
	return orchestratorTenantContext(ctx, args)
}
