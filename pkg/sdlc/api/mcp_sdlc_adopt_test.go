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
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// TestSDLCAdoptTool_ReachesTheAdopter: the arguments reach the adopter, which
// refuses an unbound project and a request naming no issue.
func TestSDLCAdoptTool_ReachesTheAdopter(t *testing.T) {
	registry, _ := newMCPSDLCRegistry(t)
	ctx := context.Background()
	if _, err := registry.ExecuteTool(ctx, "sdlc_adopt_issue", map[string]interface{}{
		"tenant_id": "tenant-a", "project_id": "p1", "issue": float64(141),
	}); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("an unbound project: %v, want ErrNotFound", err)
	}
	if _, err := registry.ExecuteTool(ctx, "sdlc_adopt_issue", map[string]interface{}{
		"tenant_id": "tenant-a", "project_id": "p1",
	}); !errors.Is(err, sdlc.ErrInvalidInput) {
		t.Fatalf("no issue: %v, want ErrInvalidInput", err)
	}
}
