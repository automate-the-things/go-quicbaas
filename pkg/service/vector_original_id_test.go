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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newTextIDVectorService returns a service with two stored vectors: 1 was
// stored under the text ID "doc-a", 2 under its number.
func newTextIDVectorService(t *testing.T) *vectorService {
	t.Helper()
	svc, storage, _, index := newVecSvcWithSDK(t, "test-ns", 3)
	stored := map[uint64]*interfaces.VectorValue{
		1: {ID: 1, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"kind": "x", MetadataKeyOriginalID: "doc-a"}},
		2: {ID: 2, Embedding: []float32{1, 2, 3}, Metadata: map[string]string{"kind": "x"}},
	}
	index.searchFn = func(_ []float32, _ int, _ *interfaces.SearchParams) ([]*interfaces.SearchResult, error) {
		return []*interfaces.SearchResult{{ID: 1, Distance: 0.1}, {ID: 2, Distance: 0.2}}, nil
	}
	storage.getVectorFn = func(_ context.Context, _ string, id uint64) (*interfaces.VectorValue, error) {
		return stored[id], nil
	}
	all := []*interfaces.VectorValue{stored[1], stored[2]}
	storage.scanNamespaceFn = func(context.Context, string, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		return all, nil
	}
	storage.scanByMultiFiltersFn = func(context.Context, string, []interfaces.VectorMetadataFilter, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		return all, uint64(len(all)), nil
	}
	return svc
}

// TestVectorReads_OriginalID reads a vector with a text ID and one with a
// number, with and without their metadata.
func TestVectorReads_OriginalID(t *testing.T) {
	type read struct {
		id         uint64
		originalID string
		metadata   map[string]interface{}
	}
	query := []float32{1, 2, 3}
	fromResults := func(results []*VectorSearchResult) []read {
		var reads []read
		for _, r := range results {
			reads = append(reads, read{r.ID, r.OriginalID, r.Metadata})
		}
		return reads
	}
	fromData := func(results []*VectorData) []read {
		var reads []read
		for _, r := range results {
			reads = append(reads, read{r.ID, r.OriginalID, r.Metadata})
		}
		return reads
	}

	calls := map[string]func(ctx context.Context, svc *vectorService, include bool) ([]read, error){
		"GetVector": func(ctx context.Context, svc *vectorService, include bool) ([]read, error) {
			var reads []read
			for _, id := range []uint64{1, 2} {
				r, err := svc.GetVector(ctx, &GetVectorRequest{Namespace: "test-ns", ID: id, IncludeMetadata: include})
				if err != nil {
					return nil, err
				}
				reads = append(reads, read{r.ID, r.OriginalID, r.Metadata})
			}
			return reads, nil
		},
		"SearchSimilar": func(ctx context.Context, svc *vectorService, include bool) ([]read, error) {
			resp, err := svc.SearchSimilar(ctx, &SearchSimilarRequest{Namespace: "test-ns", QueryVector: query, K: 2, IncludeMetadata: include})
			if err != nil {
				return nil, err
			}
			return fromResults(resp.Results), nil
		},
		"SearchByID": func(ctx context.Context, svc *vectorService, include bool) ([]read, error) {
			resp, err := svc.SearchByID(ctx, &SearchByIDRequest{Namespace: "test-ns", ID: 2, K: 2, IncludeMetadata: include})
			if err != nil {
				return nil, err
			}
			return fromResults(resp.Results), nil
		},
		"SearchByMetadata": func(ctx context.Context, svc *vectorService, include bool) ([]read, error) {
			resp, err := svc.SearchByMetadata(ctx, &SearchByMetadataRequest{
				Namespace: "test-ns", Filters: map[string]interface{}{"kind": "x"}, IncludeMetadata: include,
			})
			if err != nil {
				return nil, err
			}
			return fromData(resp.Results), nil
		},
		"ListVectors": func(ctx context.Context, svc *vectorService, include bool) ([]read, error) {
			resp, err := svc.ListVectors(ctx, &ListVectorsRequest{Namespace: "test-ns", IncludeMetadata: include})
			if err != nil {
				return nil, err
			}
			return fromData(resp.Vectors), nil
		},
	}

	for name, call := range calls {
		for _, include := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/metadata=%t", name, include), func(t *testing.T) {
				reads, err := call(tenantctx.WithSystem(context.Background()), newTextIDVectorService(t), include)

				require.NoError(t, err)
				require.Len(t, reads, 2)
				assert.Equal(t, uint64(1), reads[0].id)
				assert.Equal(t, "doc-a", reads[0].originalID)
				assert.Equal(t, uint64(2), reads[1].id)
				assert.Empty(t, reads[1].originalID)
				for _, r := range reads {
					if include {
						assert.Equal(t, "x", r.metadata["kind"])
					} else {
						assert.Nil(t, r.metadata)
					}
				}
			})
		}
	}
}
