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

package grpc

import (
	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// facetsToProto renders a page's facet counts as the neutral
// quicbaas.common.v1.FacetCounts the engine and the SDLC responses share;
// nil stays nil, as a response the server did not page carries none.
func facetsToProto(facets orchestration.Facets) map[string]*pb.FacetCounts {
	if facets == nil {
		return nil
	}
	out := make(map[string]*pb.FacetCounts, len(facets))
	for field, values := range facets {
		counts := make(map[string]int32, len(values))
		for value, n := range values {
			counts[value] = pageInt32(n)
		}
		out[field] = &pb.FacetCounts{Counts: counts}
	}
	return out
}
