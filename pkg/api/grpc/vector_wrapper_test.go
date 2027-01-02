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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestNewVectorDBWrapper(t *testing.T) {
	// Create a mock server (nil for this basic test)
	wrapper := NewVectorDBWrapper(nil)
	if wrapper == nil {
		t.Fatal("expected non-nil wrapper")
	}
}

func TestNewVectorAdminWrapper(t *testing.T) {
	wrapper := NewVectorAdminWrapper(nil)
	if wrapper == nil {
		t.Fatal("expected non-nil wrapper")
	}
}

func TestVectorDBWrapper_Health(t *testing.T) {
	// Create a minimal server for the test
	server := &Server{
		nodeID:  12345,
		version: "test-version",
	}

	wrapper := NewVectorDBWrapper(server)

	resp, err := wrapper.Health(context.Background(), &pb.VectorHealthRequest{})
	if err != nil {
		t.Fatalf("Health returned error: %v", err)
	}

	if resp.NodeId != 12345 {
		t.Errorf("expected nodeId 12345, got %d", resp.NodeId)
	}

	if resp.Version != "test-version" {
		t.Errorf("expected version 'test-version', got %s", resp.Version)
	}

	// Service is nil, so health check correctly returns UNHEALTHY
	if resp.Status != pb.VectorHealthStatus_VECTOR_HEALTH_STATUS_UNHEALTHY {
		t.Errorf("expected UNHEALTHY status (service is nil), got %v", resp.Status)
	}
}

// TestVectorDBWrapper_CreateNamespace tests the CreateNamespace delegation.
func TestVectorDBWrapper_CreateNamespace_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.CreateNamespace(ctx, &pb.CreateNamespaceRequest{
		Config: &pb.NamespaceConfig{
			Namespace:  "test-namespace",
			Dimensions: 128,
		},
	})

	// Server should return an error since vectorService is nil
	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_UpdateNamespace tests the UpdateNamespace delegation.
func TestVectorDBWrapper_UpdateNamespace_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.UpdateNamespace(ctx, &pb.UpdateNamespaceRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_DeleteNamespace tests the DeleteNamespace delegation.
func TestVectorDBWrapper_DeleteNamespace_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.DeleteNamespace(ctx, &pb.DeleteNamespaceRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_ListNamespaces tests the ListNamespaces delegation.
func TestVectorDBWrapper_ListNamespaces_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.ListNamespaces(ctx, &pb.ListNamespacesRequest{})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_GetNamespaceInfo tests the GetNamespaceInfo delegation.
func TestVectorDBWrapper_GetNamespaceInfo_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetNamespaceInfo(ctx, &pb.GetNamespaceInfoRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_UpsertVector tests the UpsertVector delegation.
func TestVectorDBWrapper_UpsertVector_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.UpsertVector(ctx, &pb.UpsertVectorRequest{
		Vector: &pb.VectorEntity{
			Id:        "vec-1",
			Namespace: "test-namespace",
			Vector:    []float32{1.0, 2.0, 3.0},
		},
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_UpdateMetadata tests the UpdateMetadata delegation.
func TestVectorDBWrapper_UpdateMetadata_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.UpdateMetadata(ctx, &pb.UpdateMetadataRequest{
		Namespace: "test-namespace",
		Id:        "vec-1",
		Metadata:  map[string]string{"key": "value"},
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_GetVector tests the GetVector delegation.
func TestVectorDBWrapper_GetVector_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetVector(ctx, &pb.GetVectorRequest{
		Namespace: "test-namespace",
		Id:        "vec-1",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_DeleteVector tests the DeleteVector delegation.
func TestVectorDBWrapper_DeleteVector_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.DeleteVector(ctx, &pb.DeleteVectorRequest{
		Namespace: "test-namespace",
		Id:        "vec-1",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_BatchDeleteVectors tests the BatchDeleteVectors delegation.
func TestVectorDBWrapper_BatchDeleteVectors_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.BatchDeleteVectors(ctx, &pb.BatchDeleteVectorsRequest{
		Namespace: "test-namespace",
		Ids:       []string{"vec-1", "vec-2"},
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_GetVectorStats tests the GetVectorStats delegation.
func TestVectorDBWrapper_GetVectorStats_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetVectorStats(ctx, &pb.GetVectorStatsRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_RebuildIndex tests the RebuildIndex delegation.
func TestVectorDBWrapper_RebuildIndex_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.RebuildIndex(ctx, &pb.RebuildIndexRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_GetIndexProgress tests the GetIndexProgress delegation.
func TestVectorDBWrapper_GetIndexProgress_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorDBWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetIndexProgress(ctx, &pb.GetIndexProgressRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorAdminWrapper_GetClusterStats tests the GetClusterStats delegation.
func TestVectorAdminWrapper_GetClusterStats_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorAdminWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetClusterStats(ctx, &pb.GetClusterStatsRequest{})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorAdminWrapper_CompactNamespace tests the CompactNamespace delegation.
func TestVectorAdminWrapper_CompactNamespace_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorAdminWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.CompactNamespace(ctx, &pb.CompactNamespaceRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorAdminWrapper_GetCompactionProgress tests the GetCompactionProgress delegation.
func TestVectorAdminWrapper_GetCompactionProgress_Delegation(t *testing.T) {
	log, _ := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	server := &Server{
		logger:  log,
		nodeID:  1,
		version: "1.0.0",
	}

	wrapper := NewVectorAdminWrapper(server)
	ctx := context.Background()

	resp, err := wrapper.GetCompactionProgress(ctx, &pb.GetCompactionProgressRequest{
		Namespace: "test-namespace",
	})

	assert.Error(t, err)
	assert.Nil(t, resp)
}

// TestVectorDBWrapper_Health_Comprehensive tests the Health method with various inputs.
func TestVectorDBWrapper_Health_Comprehensive(t *testing.T) {
	t.Run("with nil request", func(t *testing.T) {
		server := &Server{
			nodeID:  12345,
			version: "1.0.0",
		}
		wrapper := NewVectorDBWrapper(server)

		resp, err := wrapper.Health(context.Background(), nil)
		require.NoError(t, err)
		require.NotNil(t, resp)
		// Service is nil, so health check correctly returns UNHEALTHY
		assert.Equal(t, pb.VectorHealthStatus_VECTOR_HEALTH_STATUS_UNHEALTHY, resp.Status)
	})

	t.Run("with valid request", func(t *testing.T) {
		server := &Server{
			nodeID:  99999,
			version: "2.5.0",
		}
		wrapper := NewVectorDBWrapper(server)

		resp, err := wrapper.Health(context.Background(), &pb.VectorHealthRequest{})
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, uint64(99999), resp.NodeId)
		assert.Equal(t, "2.5.0", resp.Version)
	})
}

// TestVectorDBWrapper_ServesEveryMethod calls every method of the VectorDB
// service description through the registered wrapper. A method the wrapper only
// has from the embedded UnimplementedVectorDBServer answers Unimplemented.
func TestVectorDBWrapper_ServesEveryMethod(t *testing.T) {
	srv, mockSvc := newMockTestServer(t)
	// An empty request passes the validation of the methods that list
	// namespaces, so those reach the service.
	mockSvc.On("ListNamespaces", mock.Anything, mock.Anything).
		Return(&service.ListNamespacesResponse{}, nil)

	lis := bufconn.Listen(testBufSize)
	grpcServer := grpc.NewServer()
	pb.RegisterVectorDBServer(grpcServer, NewVectorDBWrapper(srv))
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	conn, err := createVectorTestClient(lis)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	desc := pb.VectorDB_ServiceDesc
	require.NotEmpty(t, desc.Methods)
	require.NotEmpty(t, desc.Streams)

	for _, method := range desc.Methods {
		t.Run(method.MethodName, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := conn.Invoke(ctx, "/"+desc.ServiceName+"/"+method.MethodName, &emptypb.Empty{}, &emptypb.Empty{})
			requireServedByWrapper(t, method.MethodName, err)
		})
	}
	for i := range desc.Streams {
		streamDesc := &desc.Streams[i]
		t.Run(streamDesc.StreamName, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			stream, err := conn.NewStream(ctx, streamDesc, "/"+desc.ServiceName+"/"+streamDesc.StreamName)
			require.NoError(t, err)
			require.NoError(t, stream.SendMsg(&emptypb.Empty{}))
			require.NoError(t, stream.CloseSend())
			requireServedByWrapper(t, streamDesc.StreamName, stream.RecvMsg(&emptypb.Empty{}))
		})
	}
}

// requireServedByWrapper fails when err says the method is not implemented, or
// when the call did not reach a handler at all.
func requireServedByWrapper(t *testing.T, method string, err error) {
	t.Helper()
	code := status.Code(err)
	require.NotEqual(t, codes.Unimplemented, code, "VectorDBWrapper does not serve %s: %v", method, err)
	require.NotEqual(t, codes.Unavailable, code, "%s did not reach the server: %v", method, err)
	require.NotEqual(t, codes.DeadlineExceeded, code, "%s did not answer: %v", method, err)
}

// TestVectorDBWrapper_HybridSearch_Delegation tests the HybridSearch streaming delegation.
func TestVectorDBWrapper_HybridSearch_Delegation(t *testing.T) {
	srv, mockSvc := newMockTestServer(t)
	mockSvc.On("HybridSearch", mock.Anything, mock.Anything).
		Return(&service.HybridSearchResponse{
			Results: []*service.VectorSearchResult{
				{ID: 7, Score: 0.95, Metadata: map[string]interface{}{"cat": "A"}, Rank: 1},
			},
			TotalCandidates: 1,
		}, nil)

	// The interface is what gRPC registers and calls.
	var wrapper pb.VectorDBServer = NewVectorDBWrapper(srv)
	stream := NewMockHybridSearchStream(tenantctx.WithSystem(context.Background()))
	err := wrapper.HybridSearch(&pb.HybridSearchRequest{
		Namespace:       "test-ns",
		QueryVector:     []float32{1.0},
		K:               10,
		IncludeMetadata: true,
	}, stream)

	require.NoError(t, err)
	msgs := stream.GetMessages()
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0].Results, 1)
	assert.Equal(t, "7", msgs[0].Results[0].Vector.Id)
	assert.Equal(t, "A", msgs[0].Results[0].Vector.Metadata["cat"])
	mockSvc.AssertExpectations(t)
}

// TestVectorDBWrapper_SearchByMetadata_Delegation tests the SearchByMetadata streaming delegation.
func TestVectorDBWrapper_SearchByMetadata_Delegation(t *testing.T) {
	srv, mockSvc := newMockTestServer(t)
	mockSvc.On("SearchByMetadata", mock.Anything, mock.Anything).
		Return(&service.SearchByMetadataResponse{
			Results: []*service.VectorData{
				{ID: 7, Metadata: map[string]interface{}{"category": "test"}},
			},
			TotalCount: 1,
		}, nil)

	// The interface is what gRPC registers and calls.
	var wrapper pb.VectorDBServer = NewVectorDBWrapper(srv)
	stream := NewMockSearchByMetadataStream(tenantctx.WithSystem(context.Background()))
	err := wrapper.SearchByMetadata(&pb.SearchByMetadataRequest{
		Namespace:       "test-ns",
		MetadataFilters: []*pb.MetadataFilter{{Key: "category", Value: "test"}},
	}, stream)

	require.NoError(t, err)
	msgs := stream.GetMessages()
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0].Results, 1)
	assert.Equal(t, "7", msgs[0].Results[0].Id)
	assert.Equal(t, int64(1), msgs[0].TotalCount)
	mockSvc.AssertExpectations(t)
}
