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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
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

// pagedVectorService answers SearchByMetadata as the vector service does over
// count vectors with IDs from 1: at most 1000 vectors a page, and an offset
// at or past the end gives the first page again.
type pagedVectorService struct {
	*MockVectorService
	count  int
	failOn int // the call that fails, counted from 1; 0 is none
	calls  int
}

// SearchByMetadata returns one page. It fails after ten calls, so a reader
// that does not see the end stops.
func (p *pagedVectorService) SearchByMetadata(_ context.Context, req *service.SearchByMetadataRequest) (*service.SearchByMetadataResponse, error) {
	p.calls++
	if p.calls == p.failOn || p.calls > 10 {
		return nil, &errors.QBError{
			Code: errors.ErrInternal,
			Op:   "search",
			Err:  &errors.MessageError{Message: "read failed"},
		}
	}
	limit := min(req.Limit, 1000)
	first := 0
	if req.Offset < p.count {
		first = req.Offset
	}
	resp := &service.SearchByMetadataResponse{}
	for i := first; i < p.count && len(resp.Results) < limit; i++ {
		resp.Results = append(resp.Results, &service.VectorData{
			ID:     uint64(i + 1),
			Vector: []float32{float32(i + 1), 1},
		})
	}
	return resp, nil
}

// exportVectors posts an export request for vectors served by vectorSvc.
func exportVectors(t *testing.T, vectorSvc *pagedVectorService, body ExportVectorsRequest) *httptest.ResponseRecorder {
	t.Helper()
	server, mockSvc, cleanup := setupMockServer(t)
	defer cleanup()
	vectorSvc.MockVectorService = &MockVectorService{}
	mockSvc.VectorService = vectorSvc

	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vector/admin/export/test-ns", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	server.GetRouter().ServeHTTP(w, req)
	return w
}

// requireExportedOnce checks that an export answered 200 with count lines,
// each a different vector.
func requireExportedOnce(t *testing.T, w *httptest.ResponseRecorder, count int) {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code)
	ids := make(map[string]struct{}, count)
	lines := 0
	for dec := json.NewDecoder(w.Body); dec.More(); lines++ {
		var v VectorEntity
		require.NoError(t, dec.Decode(&v))
		assert.Len(t, v.Vector, 2, "vector %s", v.ID)
		ids[v.ID] = struct{}{}
	}
	assert.Equal(t, count, lines, "exported lines")
	assert.Len(t, ids, count, "different IDs")
}

// TestHandleExportVectors_BatchSizeAbovePageLimit checks that a batch size
// above the service's page limit does not end the export after one page.
func TestHandleExportVectors_BatchSizeAbovePageLimit(t *testing.T) {
	w := exportVectors(t, &pagedVectorService{count: 1500}, ExportVectorsRequest{BatchSize: 2000})
	requireExportedOnce(t, w, 1500)
}

// TestHandleExportVectors_ExactMultipleEnds checks that an export whose
// length is a multiple of the batch size ends and repeats no vector.
func TestHandleExportVectors_ExactMultipleEnds(t *testing.T) {
	w := exportVectors(t, &pagedVectorService{count: 4}, ExportVectorsRequest{
		BatchSize:       2,
		MetadataFilters: map[string]string{"k": "v"},
	})
	requireExportedOnce(t, w, 4)
}

// TestHandleExportVectors_ReadErrorIsNotOK checks that a failed read is
// answered as an error, not as a short file with status 200.
func TestHandleExportVectors_ReadErrorIsNotOK(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failOn int
	}{
		{"first read", 1},
		{"second read", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := exportVectors(t, &pagedVectorService{count: 4, failOn: tc.failOn}, ExportVectorsRequest{BatchSize: 2})
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Empty(t, w.Header().Get("Content-Disposition"))
		})
	}
}
