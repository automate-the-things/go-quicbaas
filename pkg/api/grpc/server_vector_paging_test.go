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
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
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

func wireIDs(vectors []*pb.VectorEntity) []string {
	ids := make([]string, 0, len(vectors))
	for _, v := range vectors {
		ids = append(ids, v.Id)
	}
	return ids
}

// The cursor of a filtered page, sent back as the offset, gives the next page.
// Both pages have the count of all matches, and the full last page no cursor.
func TestSearchByMetadata_PagesContinue(t *testing.T) {
	srv, mockSvc := newMockTestServer(t)
	vectors := &matchingVectorService{count: 4}
	mockSvc.VectorService = vectors

	search := func(offset int32) *pb.SearchByMetadataResponse {
		stream := NewMockSearchByMetadataStream(tenantctx.WithSystem(context.Background()))
		require.NoError(t, srv.SearchByMetadata(&pb.SearchByMetadataRequest{
			Namespace:       "test-ns",
			MetadataFilters: []*pb.MetadataFilter{{Key: "kind", Value: "even"}},
			Limit:           2,
			Offset:          offset,
		}, stream))
		require.Len(t, stream.GetMessages(), 1)
		return stream.GetMessages()[0]
	}

	first := search(0)
	assert.Equal(t, []string{"1", "2"}, wireIDs(first.Results))
	assert.Equal(t, int64(4), first.TotalCount)
	require.Equal(t, "2", first.NextCursor)

	second := search(2)
	assert.Equal(t, []string{"3", "4"}, wireIDs(second.Results))
	assert.Equal(t, int64(4), second.TotalCount)
	assert.Empty(t, second.NextCursor)
}

// The token of a page continues the list, so a client that follows the tokens
// reads every vector once and ends.
func TestListVectors_PageTokenContinues(t *testing.T) {
	srv, mockSvc := newMockTestServer(t)
	mockSvc.VectorService = &matchingVectorService{count: 4}

	var ids []string
	token := ""
	for pages := 1; ; pages++ {
		stream := NewMockListVectorsStream(tenantctx.WithSystem(context.Background()))
		require.NoError(t, srv.ListVectors(&pb.ListVectorsRequest{Namespace: "test-ns", PageSize: 2, PageToken: token}, stream))
		require.Len(t, stream.GetMessages(), 1)
		page := stream.GetMessages()[0]
		ids = append(ids, wireIDs(page.Vectors)...)
		assert.Equal(t, int64(4), page.TotalCount)
		if token = page.NextPageToken; token == "" {
			break
		}
		require.Less(t, pages, 3, "the list does not end")
	}
	assert.Equal(t, []string{"1", "2", "3", "4"}, ids)
}

func TestListVectors_RefusesBadPageToken(t *testing.T) {
	for _, token := range []string{"abc", "-1", "1.5"} {
		srv, mockSvc := newMockTestServer(t)
		vectors := &matchingVectorService{count: 4}
		mockSvc.VectorService = vectors

		err := srv.ListVectors(&pb.ListVectorsRequest{Namespace: "test-ns", PageToken: token},
			NewMockListVectorsStream(tenantctx.WithSystem(context.Background())))
		assert.Equal(t, codes.InvalidArgument, status.Code(err), token)
		assert.Empty(t, vectors.requests, token)
	}
}
