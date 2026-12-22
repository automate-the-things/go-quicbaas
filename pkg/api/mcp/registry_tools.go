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

// Service registry tool definitions. Lease IDs cross the MCP boundary as
// decimal strings: MCP arguments and results are JSON, and a JSON number
// above 2^53 is silently rounded by every float-based decoder.
var (
	// RegistryWatchTool collects a service's registration changes for a
	// bounded time. MCP is request/response, so a watch is a long poll: the
	// result's revision is the cursor, and calling again with
	// from_revision = revision+1 continues the stream with nothing lost.
	RegistryWatchTool = Tool{
		Name: "quicbaas_registry_watch",
		Description: "Wait up to timeout_seconds for registration changes of a service starting at from_revision, and return them. " +
			"Call again with from_revision = revision+1 to continue without gaps. compacted=true means the start revision is " +
			"older than the retained history: resolve again and watch from its revision",
		InputSchema: InputSchema{
			Type: "object",
			Properties: map[string]Property{
				"service":         {Type: "string", Description: "Service name"},
				"from_revision":   {Type: "integer", Description: "First revision to deliver; 0 watches only changes made during this call"},
				"timeout_seconds": {Type: "integer", Description: "Longest wait for a change, 1 to 30 seconds (default 5)"},
			},
			Required: []string{"service"},
		},
	}
)

// getAllRegistryTools returns the service registry tools the node keeps by
// name: the watch long poll. The unary verbs are the derived tools of
// RegistryService.
func getAllRegistryTools() []Tool {
	return []Tool{
		RegistryWatchTool,
	}
}
