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
	"fmt"
	"strings"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginset"
	mcptransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// TestToolErrorResult_NotCompiledIsUnimplemented proves MCP answers a plugin
// compiled out with MCPUnimplemented and keeps the plugin id and tag in the
// text, bare or wrapped in an internal error that would otherwise be
// sanitized.
func TestToolErrorResult_NotCompiledIsUnimplemented(t *testing.T) {
	nc := pluginset.NotCompiled("agents", "plugin_agents")
	cases := map[string]error{
		"bare":             nc,
		"fmt-wrapped":      fmt.Errorf("dispatch: %w", nc),
		"internal-qberror": &qberrors.QBError{Code: qberrors.ErrInternal, Op: "dispatch", Err: nc},
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			result := ToolErrorResult(nil, "quicbaas_agents_list", err)

			require.True(t, result.IsError)
			require.Equal(t, mcptransport.ToolError{Code: mcptransport.MCPUnimplemented}, result.StructuredContent)
			require.Len(t, result.Content, 1)
			text, ok := mcpgo.AsTextContent(result.Content[0])
			require.True(t, ok)
			for _, want := range []string{`"agents"`, `"plugin_agents"`} {
				require.True(t, strings.Contains(text.Text, want), "text %q does not name %s", text.Text, want)
			}
		})
	}
}
