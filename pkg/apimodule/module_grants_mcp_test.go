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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
)

// TestMCPToolContributor_MatchesTheToolTable proves the MCP share of the
// derived permission set is exactly the resource:action of every mapped tool,
// read from the tool table itself, and never the identity-gated sentinel the
// public and the caller-owned tools carry.
func TestMCPToolContributor_MatchesTheToolTable(t *testing.T) {
	want := map[string]struct{}{}
	var public int
	for _, spec := range mcpapi.ModuleTools() {
		switch {
		case spec.Public:
			public++
		case spec.Resource != "" && spec.Action != "":
			want[spec.Resource+":"+spec.Action] = struct{}{}
		}
	}
	require.NotEmpty(t, want, "the tool table must carry mapped tools, or this proves nothing")
	require.NotZero(t, public, "the tool table must carry public tools, or this proves nothing")

	require.NotNil(t, mcpToolContributor)
	got := map[string]struct{}{}
	mcpToolContributor(got)

	assert.Equal(t, want, got)
	assert.NotContains(t, got, string(qrdbsdk.PermissionIdentityGated))
}
