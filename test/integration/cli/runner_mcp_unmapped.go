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

//go:build integration

package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// mcpUnmappedToolRefusal is the text with which the server refuses an MCP tool
// that has no permission registration (pkg/api/mcp/authz_qrdb_unmapped.go
// lists those tools and why each stays unmapped).
const mcpUnmappedToolRefusal = "tool not permitted (no permission registration)"

// refusedAsUnmappedOnMCP asserts, when the runner's transport is MCP, that the
// command whose result is err and output was refused for having no MCP
// permission registration, and reports whether it asserted that (the caller
// then skips its success-path checks). On every other transport it returns
// false without asserting anything.
func refusedAsUnmappedOnMCP(t *testing.T, runner *TestRunner, err error, output string) bool {
	t.Helper()
	if runner.transport != TransportMCP {
		return false
	}
	require.Error(t, err, "[%s] a tool with no permission registration must be refused: %s", runner.transport, output)
	require.True(t, strings.Contains(output, "FORBIDDEN"),
		"[%s] the refusal should be FORBIDDEN: %s", runner.transport, output)
	require.True(t, strings.Contains(output, mcpUnmappedToolRefusal),
		"[%s] the refusal should name the missing permission registration: %s", runner.transport, output)
	return true
}

// mcpCrossScopeRefusal is the text with which the server refuses, for a caller
// outside the system tenant, an MCP tool whose permission is cross-scope.
const mcpCrossScopeRefusal = "cross-scope permission requires system tenant"

// appRegisterRefusedOnMCP asserts, when the runner's transport is MCP, that the
// runner's caller is refused an app register in tenantID because the MCP tool
// takes a cross-scope permission, and reports whether it asserted that (the
// caller then skips the rest of its app checks). On every other transport it
// runs nothing and returns false.
func appRegisterRefusedOnMCP(t *testing.T, runner *TestRunner, tenantID string) bool {
	t.Helper()
	if runner.transport != TransportMCP {
		return false
	}
	cmd := IAMAppRegisterCommand(tenantID, UniqueKey("mcp-refused-app"))
	cmd.ExpectSuccess = false
	stdout, stderr, err := runner.Run(cmd)
	output := stdout + stderr
	require.Error(t, err, "[%s] app register must be refused: %s", runner.transport, output)
	require.True(t, strings.Contains(output, "FORBIDDEN"),
		"[%s] the refusal should be FORBIDDEN: %s", runner.transport, output)
	require.True(t, strings.Contains(output, mcpCrossScopeRefusal),
		"[%s] the refusal should name the cross-scope permission: %s", runner.transport, output)
	return true
}
