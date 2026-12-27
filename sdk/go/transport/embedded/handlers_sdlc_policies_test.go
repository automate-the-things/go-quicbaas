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

package embedded

import (
	"testing"

	pkgsdlc "github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// TestSDLCEmbedded_ClusteringAndTheOpenPRCapSurviveARebind proves the
// in-process hop carries both throughput policies in both directions: the
// clustering policy and the open-PR cap (SF-TR-01).
func TestSDLCEmbedded_ClusteringAndTheOpenPRCapSurviveARebind(t *testing.T) {
	sdk := &sdlc.ProjectBinding{
		ProjectID:  "p1",
		Clustering: sdlc.ClusteringPolicy{MaxSize: 3},
		OpenPRCap:  3,
	}
	domain := sdlcBindingToDomain(sdk)
	if domain.Clustering != (pkgsdlc.ClusteringPolicy{MaxSize: 3}) {
		t.Fatalf("to the module: %+v", domain.Clustering)
	}
	back := sdlcBindingFromDomain(domain)
	if back.Clustering != sdk.Clustering {
		t.Fatalf("back to the SDK: %+v", back.Clustering)
	}
	if domain.OpenPRCap != 3 || back.OpenPRCap != 3 {
		t.Fatalf("open_pr_cap: to the module %d, back to the SDK %d, want 3", domain.OpenPRCap, back.OpenPRCap)
	}
}
