//go:build rest && mcp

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestMCPTool_UnresolvedCertificateIsRefused proves an MCP call follows the
// rule of the other transports: a presented certificate that does not resolve
// is refused, one that resolves is served, and so is a call without one.
func TestMCPTool_UnresolvedCertificateIsRefused(t *testing.T) {
	backend := newMCPBackend(t)
	var probe *mcpapi.ToolSpec
	for _, spec := range mcpapi.ModuleTools() {
		if spec.Public {
			probe = &spec
			break
		}
	}
	require.NotNil(t, probe, "the module has a public tool")

	call := func(ctx context.Context, verifier IssuerVerifierResolver) bool {
		resolved := 0
		m, err := NewModule(func() service.QuicBaaS { return nil }, newMCPTestLogger(t),
			WithMCPServer(func() *mcpapi.Server { resolved++; return backend }), WithIssuerVerifier(verifier))
		require.NoError(t, err)
		result, err := m.mcpToolHandler(*probe)(ctx, toolCallRequest(map[string]any{}))
		require.NoError(t, err)
		require.NotNil(t, result)
		if resolved == 0 {
			assert.True(t, result.IsError, "a refused call answers a tool error")
		}
		return resolved > 0
	}

	presented := qrdbsdk.WithTLSState(context.Background(), presentedLeaf(t, acmeAdminSAN, "acme"))
	for _, tt := range refusedChains() {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, call(presented, tt.resolver), "the call must not reach the tool")
		})
	}
	assert.True(t, call(presented, (&fixedVerifier{}).resolver()))
	assert.True(t, call(context.Background(), nil))
}
