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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestHandleListVectors_IncludeVectors checks that include_vectors reaches
// the service and that the reply holds the vectors only when it is set.
func TestHandleListVectors_IncludeVectors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		want  bool
	}{
		{"with include_vectors", "?include_vectors=true", true},
		{"without include_vectors", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, mockSvc, cleanup := setupMockServer(t)
			defer cleanup()

			item := &service.VectorData{ID: 1}
			if tc.want {
				item.Vector = []float32{0.5, 0.25}
			}
			var got *service.SearchByMetadataRequest
			vectorSvc := &MockVectorService{}
			vectorSvc.On("SearchByMetadata", mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
				got = args.Get(1).(*service.SearchByMetadataRequest)
			}).Return(&service.SearchByMetadataResponse{
				Results:    []*service.VectorData{item},
				TotalCount: 1,
			}, nil).Once()
			mockSvc.VectorService = vectorSvc

			req := httptest.NewRequest(http.MethodGet, "/api/v1/vector/namespaces/test-ns/vectors"+tc.query, nil)
			w := httptest.NewRecorder()
			server.GetRouter().ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.IncludeVectors)

			var resp struct {
				Vectors []map[string]interface{} `json:"vectors"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Len(t, resp.Vectors, 1)
			if tc.want {
				assert.Equal(t, []interface{}{0.5, 0.25}, resp.Vectors[0]["vector"])
			} else {
				assert.NotContains(t, resp.Vectors[0], "vector")
			}
		})
	}
}
