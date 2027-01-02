//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// matchingVectorService answers a metadata search as the vector service does
// over count matching vectors with IDs from 1, and keeps the requests.
type matchingVectorService struct {
	service.VectorService
	count    int
	requests []*service.SearchByMetadataRequest
}

func (m *matchingVectorService) GetNamespaceInfo(_ context.Context, req *service.GetNamespaceInfoRequest) (*service.GetNamespaceInfoResponse, error) {
	return &service.GetNamespaceInfoResponse{Namespace: req.Namespace}, nil
}

func (m *matchingVectorService) SearchByMetadata(_ context.Context, req *service.SearchByMetadataRequest) (*service.SearchByMetadataResponse, error) {
	m.requests = append(m.requests, req)
	resp := &service.SearchByMetadataResponse{TotalCount: uint64(m.count)}
	next := req.Offset
	for ; next < m.count && len(resp.Results) < req.Limit; next++ {
		resp.Results = append(resp.Results, &service.VectorData{ID: uint64(next + 1)})
	}
	if next < m.count {
		resp.NextCursor = strconv.Itoa(next)
	}
	return resp, nil
}

// askVectors sends one request to a server with vectors and decodes its reply.
func askVectors(t *testing.T, vectors service.VectorService, handle func(*Server, http.ResponseWriter, *http.Request), r *http.Request, reply interface{}) {
	t.Helper()
	server, mockSvc, cleanup := setupMockServer(t)
	defer cleanup()
	mockSvc.VectorService = vectors

	w := httptest.NewRecorder()
	handle(server, w, r)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), reply))
}

// The cursor of a filtered page, sent back as the offset, gives the next page.
// Both pages have the count of all matches, and the full last page no cursor.
func TestHandleSearchByMetadata_PagesContinue(t *testing.T) {
	vectors := &matchingVectorService{count: 4}
	for _, tc := range []struct{ offset, first, cursor string }{{"0", "1", "2"}, {"2", "3", ""}} {
		body := `{"namespace":"test-ns","filters":{"kind":"even"},"limit":2,"offset":` + tc.offset + `}`
		var resp SearchByMetadataResponse
		askVectors(t, vectors, (*Server).HandleSearchByMetadata, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), &resp)
		require.Len(t, resp.Results, 2)
		assert.Equal(t, tc.first, resp.Results[0].ID)
		assert.Equal(t, int64(4), resp.TotalCount)
		assert.Equal(t, tc.cursor, resp.NextCursor)
	}
}

// A list whose last page is full has no token after it.
func TestHandleListVectors_FullLastPageHasNoToken(t *testing.T) {
	vectors := &matchingVectorService{count: 4}
	for _, tc := range []struct{ offset, first, token string }{{"0", "1", "2"}, {"2", "3", ""}} {
		var resp ListVectorsResponse
		askVectors(t, vectors, (*Server).HandleListVectors, httptest.NewRequest(http.MethodGet, "/?limit=2&offset="+tc.offset, nil), &resp)
		require.Len(t, resp.Vectors, 2)
		assert.Equal(t, tc.first, resp.Vectors[0].ID)
		assert.Equal(t, int64(4), resp.Pagination.TotalCount)
		assert.Equal(t, tc.token, resp.Pagination.NextPageToken)
	}
}
