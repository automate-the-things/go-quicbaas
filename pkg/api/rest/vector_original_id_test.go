//go:build rest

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

package rest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestVectorReads_ReturnTextID reads, over every REST call that returns a page
// of vectors, one stored as "doc-a" and one stored under the number 2.
func TestVectorReads_ReturnTextID(t *testing.T) {
	const ns = "/api/v1/vector/namespaces/test-ns"
	for _, tt := range []struct {
		name, method, path, body, list string
	}{
		{"list", http.MethodGet, ns + "/vectors?include_metadata=%t", "", "vectors"},
		{"similar", http.MethodPost, ns + "/search/similar", `{"query_vector":[1],"k":2,"include_metadata":%t}`, "results"},
		{"by ID", http.MethodPost, ns + "/search/by-id/2", `{"k":2,"include_self":true,"include_metadata":%t}`, "results"},
		{
			"hybrid", http.MethodPost, "/api/v1/vector/hybrid-search",
			`{"namespace":"test-ns","query_vector":[1],"k":2,"include_metadata":%t}`, "results",
		},
		{
			"by metadata", http.MethodPost, "/api/v1/vector/search-by-metadata",
			`{"namespace":"test-ns","filters":{"kind":"x"},"include_metadata":%t}`, "results",
		},
	} {
		for _, include := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/metadata=%t", tt.name, include), func(t *testing.T) {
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
				server, mockSvc, cleanup := setupMockServer(t)
				defer cleanup()
				vectorSvc := &MockVectorService{}
				vectorSvc.On("GetVector", mock.Anything, mock.Anything).
					Return(&service.GetVectorResponse{ID: 2, Vector: []float32{1}, Found: true}, nil).Maybe()
				vectorSvc.On("SearchSimilar", mock.Anything, mock.Anything).
					Return(&service.SearchSimilarResponse{Results: hits}, nil).Maybe()
				vectorSvc.On("HybridSearch", mock.Anything, mock.Anything).
					Return(&service.HybridSearchResponse{Results: hits}, nil).Maybe()
				vectorSvc.On("SearchByMetadata", mock.Anything, mock.Anything).
					Return(&service.SearchByMetadataResponse{Results: []*service.VectorData{
						{ID: docID, OriginalID: "doc-a", Metadata: docMeta},
						{ID: 2, Metadata: numMeta},
					}}, nil).Maybe()
				mockSvc.VectorService = vectorSvc

				path, body := tt.path, tt.body
				if body == "" {
					path = fmt.Sprintf(path, include)
				} else {
					body = fmt.Sprintf(body, include)
				}
				w := httptest.NewRecorder()
				server.GetRouter().ServeHTTP(w, httptest.NewRequest(tt.method, path, strings.NewReader(body)))
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())

				var resp map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
				var vectors []struct {
					ID       string            `json:"id"`
					Metadata map[string]string `json:"metadata"`
				}
				require.NoError(t, json.Unmarshal(resp[tt.list], &vectors))
				require.Len(t, vectors, 2)
				assert.Equal(t, "doc-a", vectors[0].ID)
				assert.Equal(t, "2", vectors[1].ID)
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

// TestHandleGetVector_HidesOriginalIDKey reads a vector stored as "doc-a".
func TestHandleGetVector_HidesOriginalIDKey(t *testing.T) {
	server, mockSvc, cleanup := setupMockServer(t)
	defer cleanup()
	vectorSvc := &MockVectorService{}
	vectorSvc.On("GetVector", mock.Anything, mock.Anything).Return(&service.GetVectorResponse{
		ID:         service.ParseVectorID("doc-a"),
		OriginalID: "doc-a",
		Metadata:   map[string]interface{}{"kind": "x", service.MetadataKeyOriginalID: "doc-a"},
		Found:      true,
	}, nil).Once()
	mockSvc.VectorService = vectorSvc

	w := httptest.NewRecorder()
	server.GetRouter().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/vector/namespaces/test-ns/vectors/doc-a", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp GetVectorResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "doc-a", resp.ID)
	assert.Equal(t, map[string]string{"kind": "x"}, resp.Metadata)
}
