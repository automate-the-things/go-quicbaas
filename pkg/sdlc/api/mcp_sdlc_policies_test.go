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

package api

import (
	"context"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCTools_ARebindKeepsClustering is the MCP half of the rebind
// regression for the clustering policy.
func TestSDLCTools_ARebindKeepsClustering(t *testing.T) {
	registry, forge := newMCPSDLCRegistry(t)
	ctx := context.Background()
	sent := profiledToolBinding(t, forge)
	sent["clustering"] = map[string]interface{}{"max_size": 3}

	if _, err := registry.ExecuteTool(ctx, "sdlc_bind", map[string]interface{}{
		"tenant_id": "tenant-a", "project_id": "p1", "binding": sent,
	}); err != nil {
		t.Fatalf("sdlc_bind: %v", err)
	}
	read, err := registry.ExecuteTool(ctx, "sdlc_binding", map[string]interface{}{"tenant_id": "tenant-a", "project_id": "p1"})
	if err != nil {
		t.Fatalf("sdlc_binding: %v", err)
	}
	rebound, err := registry.ExecuteTool(ctx, "sdlc_bind", map[string]interface{}{
		"tenant_id": "tenant-a", "project_id": "p1", "binding": asArgument(t, read),
	})
	if err != nil {
		t.Fatalf("rebind: %v", err)
	}
	got := rebound.(*sdlc.ProjectBinding)
	if got.Clustering != (sdlc.ClusteringPolicy{MaxSize: 3}) {
		t.Fatalf("after a rebind through MCP: %+v", got.Clustering)
	}
	if got.OpenPRCap != 3 {
		t.Fatalf("after a rebind through MCP: open_pr_cap = %d, want 3 (SF-TR-01)", got.OpenPRCap)
	}
}

// TestSDLCBindTool_RefusesABindingWithNoOpenPRCap (SF-TR-01): the cap has no
// default, so a bind through MCP that names none is refused on open_pr_cap.
func TestSDLCBindTool_RefusesABindingWithNoOpenPRCap(t *testing.T) {
	registry, forge := newMCPSDLCRegistry(t)
	sent := profiledToolBinding(t, forge)
	delete(sent, "open_pr_cap")
	_, err := registry.ExecuteTool(context.Background(), "sdlc_bind", map[string]interface{}{
		"tenant_id": "tenant-a", "project_id": "p1", "binding": sent,
	})
	if err == nil || !strings.Contains(err.Error(), "open_pr_cap") {
		t.Fatalf("sdlc_bind with no cap: err = %v, want a refusal naming open_pr_cap", err)
	}
}
