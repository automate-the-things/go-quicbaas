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

package grpc

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestVectorReads_ReturnTextID reads, over every gRPC call that returns
// vectors, one stored as "doc-a" and one stored under the number 2.
func TestVectorReads_ReturnTextID(t *testing.T) {
	vectorsOf := func(results []*pb.SimilarityResult) []*pb.VectorEntity {
		var vectors []*pb.VectorEntity
		for _, r := range results {
			vectors = append(vectors, r.Vector)
		}
		return vectors
	}

	calls := map[string]func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity{
		"GetVector": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			var vectors []*pb.VectorEntity
			for _, id := range []string{"doc-a", "2"} {
				resp, err := srv.GetVector(tenantctx.WithSystem(context.Background()),
					&pb.GetVectorRequest{Namespace: "test-ns", Id: id, IncludeMetadata: include})
				require.NoError(t, err)
				vectors = append(vectors, resp.Vector)
			}
			return vectors
		},
		"SearchSimilar": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			stream := NewMockSearchSimilarStream(tenantctx.WithSystem(context.Background()))
			require.NoError(t, srv.SearchSimilar(&pb.SearchSimilarRequest{
				Namespace: "test-ns", QueryVector: []float32{1}, K: 2, IncludeMetadata: include,
			}, stream))
			require.Len(t, stream.GetMessages(), 1)
			return vectorsOf(stream.GetMessages()[0].Results)
		},
		"SearchByID": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			stream := NewMockSearchByIDStream(tenantctx.WithSystem(context.Background()))
			require.NoError(t, srv.SearchByID(&pb.SearchByIDRequest{
				Namespace: "test-ns", Id: "2", K: 2, IncludeSelf: true, IncludeMetadata: include,
			}, stream))
			require.Len(t, stream.GetMessages(), 1)
			return vectorsOf(stream.GetMessages()[0].Results)
		},
		"HybridSearch": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			stream := NewMockHybridSearchStream(tenantctx.WithSystem(context.Background()))
			require.NoError(t, srv.HybridSearch(&pb.HybridSearchRequest{
				Namespace: "test-ns", QueryVector: []float32{1}, K: 2, IncludeMetadata: include,
			}, stream))
			require.Len(t, stream.GetMessages(), 1)
			return vectorsOf(stream.GetMessages()[0].Results)
		},
		"SearchByMetadata": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			stream := NewMockSearchByMetadataStream(tenantctx.WithSystem(context.Background()))
			require.NoError(t, srv.SearchByMetadata(&pb.SearchByMetadataRequest{
				Namespace:       "test-ns",
				MetadataFilters: []*pb.MetadataFilter{{Key: "kind", Value: "x"}},
				IncludeMetadata: include,
			}, stream))
			require.Len(t, stream.GetMessages(), 1)
			return stream.GetMessages()[0].Results
		},
		"ListVectors": func(t *testing.T, srv *Server, include bool) []*pb.VectorEntity {
			stream := NewMockListVectorsStream(tenantctx.WithSystem(context.Background()))
			require.NoError(t, srv.ListVectors(&pb.ListVectorsRequest{Namespace: "test-ns", IncludeMetadata: include}, stream))
			require.Len(t, stream.GetMessages(), 1)
			return stream.GetMessages()[0].Vectors
		},
	}

	for name, call := range calls {
		for _, include := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/metadata=%t", name, include), func(t *testing.T) {
				docID := service.ParseVectorID("doc-a")
				var docMeta, numMeta map[string]interface{}
				if include {
					docMeta = map[string]interface{}{"kind": "x", service.MetadataKeyOriginalID: "doc-a"}
					numMeta = map[string]interface{}{"kind": "x"}
				}
				hits := []*service.VectorSearchResult{
					{ID: docID, OriginalID: "doc-a", Metadata: docMeta, Rank: 1},
					{ID: 2, Metadata: numMeta, Rank: 2},
				}
				data := []*service.VectorData{
					{ID: docID, OriginalID: "doc-a", Metadata: docMeta},
					{ID: 2, Metadata: numMeta},
				}
				srv, mockSvc := newMockTestServer(t)
				mockSvc.On("GetVector", mock.Anything, mock.MatchedBy(func(req *service.GetVectorRequest) bool {
					return req.ID == docID
				})).Return(&service.GetVectorResponse{
					ID: docID, OriginalID: "doc-a", Metadata: docMeta, Vector: []float32{1}, Found: true,
				}, nil).Maybe()
				mockSvc.On("GetVector", mock.Anything, mock.Anything).Return(&service.GetVectorResponse{
					ID: 2, Metadata: numMeta, Vector: []float32{1}, Found: true,
				}, nil).Maybe()
				mockSvc.On("SearchSimilar", mock.Anything, mock.Anything).
					Return(&service.SearchSimilarResponse{Results: hits}, nil).Maybe()
				mockSvc.On("HybridSearch", mock.Anything, mock.Anything).
					Return(&service.HybridSearchResponse{Results: hits}, nil).Maybe()
				mockSvc.On("SearchByMetadata", mock.Anything, mock.Anything).
					Return(&service.SearchByMetadataResponse{Results: data}, nil).Maybe()
				mockSvc.On("GetNamespaceInfo", mock.Anything, mock.Anything).
					Return(&service.GetNamespaceInfoResponse{}, nil).Maybe()

				vectors := call(t, srv, include)

				require.Len(t, vectors, 2)
				assert.Equal(t, "doc-a", vectors[0].Id)
				assert.Equal(t, "2", vectors[1].Id)
				for _, v := range vectors {
					assert.NotContains(t, v.Metadata, service.MetadataKeyOriginalID)
					if include {
						assert.Equal(t, "x", v.Metadata["kind"])
					}
				}
			})
		}
	}
}
