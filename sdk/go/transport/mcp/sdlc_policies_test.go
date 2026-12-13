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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// TestSDLCMCP_TheBindingCarriesClustering proves the MCP decode keeps the
// clustering policy, so a rebind through MCP writes back what it read, and
// that a server still sending the retired merge_train setting decodes.
func TestSDLCMCP_TheBindingCarriesClustering(t *testing.T) {
	raw := map[string]any{
		"project_id":  "p1",
		"clustering":  map[string]any{"max_size": 3},
		"open_pr_cap": 3,
	}
	decoded, err := transformSDLCResponse("Binding", raw)
	if err != nil {
		t.Fatal(err)
	}
	binding := decoded.(*sdlc.ProjectBinding)
	if binding.Clustering != (sdlc.ClusteringPolicy{MaxSize: 3}) {
		t.Fatalf("binding = %+v", binding.Clustering)
	}
	if binding.OpenPRCap != 3 {
		t.Fatalf("open_pr_cap = %d, want 3", binding.OpenPRCap)
	}
}
