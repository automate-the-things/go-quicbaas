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

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

// TestPluginNamespace_CoreMCPOutsideReserved: no tool the module registers,
// nor the permission it declares, falls inside a reserved plugin namespace.
func TestPluginNamespace_CoreMCPOutsideReserved(t *testing.T) {
	specs := mcpapi.ModuleTools()
	if len(specs) == 0 {
		t.Fatal("no MCP tools read")
	}
	var tools, perms []string
	for _, spec := range specs {
		tools = append(tools, spec.Tool)
		if spec.Resource != "" {
			perms = append(perms, spec.Resource+":"+spec.Action)
		}
	}
	if err := coreNamespaceGuard(pluginns.SurfaceMCP, tools); err != nil {
		t.Fatal(err)
	}
	if err := coreNamespaceGuard(pluginns.SurfacePermission, perms); err != nil {
		t.Fatal(err)
	}
}
