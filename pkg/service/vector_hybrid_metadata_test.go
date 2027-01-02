// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestHybridSearch_MetadataOnlyWhenRequested filters by metadata without
// asking for it, and then asks for it.
func TestHybridSearch_MetadataOnlyWhenRequested(t *testing.T) {
	svc, storage, _, index := newVecSvcWithSDK(t, "test-ns", 3)
	index.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.2}}, nil
	}
	stored := map[uint64]*interfaces.VectorValue{
		1: {ID: 1, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"type": "image"}},
		2: {ID: 2, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"type": "document", MetadataKeyOriginalID: "doc-a"}},
	}
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return stored[id], nil
	}
	search := func(include bool) *VectorSearchResult {
		resp, err := svc.HybridSearch(tenantctx.WithSystem(context.Background()), &HybridSearchRequest{
			Namespace: "test-ns", QueryVector: []float32{1, 2, 3}, K: 2,
			MetadataFilter:  map[string]interface{}{"type": "document"},
			IncludeVectors:  true,
			IncludeMetadata: include,
		})
		require.NoError(t, err)
		require.Len(t, resp.Results, 1)
		assert.Equal(t, 2, resp.TotalCandidates)
		assert.Equal(t, 1, resp.TotalFiltered)
		return resp.Results[0]
	}

	want := VectorSearchResult{
		ID: 2, OriginalID: "doc-a", Score: 0.2, Distance: 0.2, Rank: 2, Vector: []float32{1, 2, 3},
	}
	assert.Equal(t, want, *search(false))

	want.Metadata = map[string]interface{}{"type": "document", MetadataKeyOriginalID: "doc-a"}
	assert.Equal(t, want, *search(true))
}
