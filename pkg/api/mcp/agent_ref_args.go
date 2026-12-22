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
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The Agent references the orchestrator, project and SDLC tools take: a
// role slot names exactly one Agent or one pool of the tenant's agent
// catalog. The catalog itself is served on its derived tools.

// agentRefSchema is the input schema of an Agent reference.
func agentRefSchema(description string) map[string]interface{} {
	return map[string]interface{}{
		"type":        "object",
		"description": description + " Exactly one of agent_id or pool_id.",
		"properties": map[string]interface{}{
			"agent_id": map[string]interface{}{"type": "string"},
			"pool_id":  map[string]interface{}{"type": "string"},
		},
	}
}

// getAgentRef reads an Agent reference argument; absent is the zero
// reference.
func getAgentRef(args map[string]interface{}, key string) orchestration.AgentRef {
	raw, ok := args[key].(map[string]interface{})
	if !ok {
		return orchestration.AgentRef{}
	}
	return orchestration.AgentRef{AgentID: getStringFromMap(raw, "agent_id"), PoolID: getStringFromMap(raw, "pool_id")}
}
