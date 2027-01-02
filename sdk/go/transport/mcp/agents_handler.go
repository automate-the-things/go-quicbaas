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
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/agents"
)

// SupportsAgents declares the Agents service on the MCP transport. Its verbs
// are served on the node's derived tools (derived_services.go).
func (t *Transport) SupportsAgents() bool { return true }

var _ agents.CapableTransport = (*Transport)(nil)

// isMCPAgentsService reports whether service is the Agents service.
func isMCPAgentsService(service string) bool { return service == agents.ServiceName }
