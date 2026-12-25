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

//go:build integration
// +build integration

package grpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// mockQuicBaaSServer is a mock implementation of the QuicBaaS gRPC server for testing
type mockQuicBaaSServer struct {
	proto.UnimplementedQuicBaaSServer
	putFunc           func(context.Context, *proto.PutRequest) (*proto.PutResponse, error)
	getFunc           func(context.Context, *proto.GetRequest) (*proto.GetResponse, error)
	deleteFunc        func(context.Context, *proto.DeleteRequest) (*proto.DeleteResponse, error)
	listFunc          func(*proto.ListRequest, grpc.ServerStreamingServer[proto.ListResponse]) error
	queryFunc         func(*proto.QueryRequest, grpc.ServerStreamingServer[proto.QueryResponse]) error
	clusterStatusFunc func(context.Context, *proto.ClusterStatusRequest) (*proto.ClusterStatusResponse, error)
	healthFunc        func(context.Context, *proto.HealthRequest) (*proto.HealthResponse, error)
}

func (m *mockQuicBaaSServer) Put(ctx context.Context, req *proto.PutRequest) (*proto.PutResponse, error) {
	if m.putFunc != nil {
		return m.putFunc(ctx, req)
	}
	return &proto.PutResponse{
		Id:        req.Id,
		Version:   1,
		Timestamp: time.Now().UnixNano(),
		LeaderId:  1,
	}, nil
}

func (m *mockQuicBaaSServer) Get(ctx context.Context, req *proto.GetRequest) (*proto.GetResponse, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, req)
	}
	return &proto.GetResponse{
		Id:        req.Id,
		Data:      []byte("test data"),
		Version:   1,
		Timestamp: time.Now().UnixNano(),
		Found:     true,
	}, nil
}

func (m *mockQuicBaaSServer) Delete(ctx context.Context, req *proto.DeleteRequest) (*proto.DeleteResponse, error) {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, req)
	}
	return &proto.DeleteResponse{
		Deleted:   true,
		Timestamp: time.Now().UnixNano(),
	}, nil
}

func (m *mockQuicBaaSServer) List(req *proto.ListRequest, stream grpc.ServerStreamingServer[proto.ListResponse]) error {
	if m.listFunc != nil {
		return m.listFunc(req, stream)
	}

	// Send a single response with test data
	entities := []*proto.Entity{
		{
			Id:         1,
			EntityType: req.EntityType,
			Data:       []byte("entity 1"),
			Version:    1,
			Timestamp:  time.Now().UnixNano(),
		},
		{
			Id:         2,
			EntityType: req.EntityType,
			Data:       []byte("entity 2"),
			Version:    1,
			Timestamp:  time.Now().UnixNano(),
		},
	}

	return stream.Send(&proto.ListResponse{
		Entities:      entities,
		NextPageToken: "",
		TotalCount:    2,
	})
}

func (m *mockQuicBaaSServer) Query(req *proto.QueryRequest, stream grpc.ServerStreamingServer[proto.QueryResponse]) error {
	if m.queryFunc != nil {
		return m.queryFunc(req, stream)
	}

	entities := []*proto.Entity{
		{
			Id:         1,
			EntityType: req.EntityType,
			Data:       []byte("query result"),
			Version:    1,
			Timestamp:  time.Now().UnixNano(),
		},
	}

	return stream.Send(&proto.QueryResponse{
		Entities:   entities,
		TotalCount: 1,
	})
}

func (m *mockQuicBaaSServer) ClusterStatus(ctx context.Context, req *proto.ClusterStatusRequest) (*proto.ClusterStatusResponse, error) {
	if m.clusterStatusFunc != nil {
		return m.clusterStatusFunc(ctx, req)
	}
	return &proto.ClusterStatusResponse{
		ClusterId: "test-cluster",
		Nodes: []*proto.NodeInfo{
			{
				NodeId:       1,
				Address:      "localhost:50051",
				RaftAddress:  "localhost:9000",
				IsLeader:     true,
				HealthStatus: proto.HealthStatus_HEALTH_STATUS_HEALTHY,
				Version:      "1.0.0",
			},
		},
		Shards: []*proto.ShardInfo{
			{
				ShardId:     1,
				LeaderId:    1,
				Replicas:    []uint64{1},
				EntityTypes: []string{"user"},
				Status:      proto.HealthStatus_HEALTH_STATUS_HEALTHY,
			},
		},
		Timestamp: time.Now().UnixNano(),
	}, nil
}

func (m *mockQuicBaaSServer) Health(ctx context.Context, req *proto.HealthRequest) (*proto.HealthResponse, error) {
	if m.healthFunc != nil {
		return m.healthFunc(ctx, req)
	}
	return &proto.HealthResponse{
		Status:        proto.HealthStatus_HEALTH_STATUS_HEALTHY,
		NodeId:        1,
		Version:       "1.0.0",
		UptimeSeconds: 3600,
	}, nil
}

// setupTestServer creates a test gRPC server
func setupTestServer(t *testing.T, mock *mockQuicBaaSServer) (string, *tls.Config, func()) {
	t.Helper()

	certFile, keyFile, caFile := generateTestCertificates(t)

	creds, err := credentials.NewServerTLSFromFile(certFile, keyFile)
	require.NoError(t, err)

	caPEM, err := os.ReadFile(caFile)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(caPEM), "the test CA should parse")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	server := grpc.NewServer(grpc.Creds(creds))
	proto.RegisterQuicBaaSServer(server, mock)

	go func() {
		if err := server.Serve(listener); err != nil {
			t.Logf("server error: %v", err)
		}
	}()

	cleanup := func() {
		server.Stop()
		listener.Close()
	}

	clientTLS := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}

	return listener.Addr().String(), clientTLS, cleanup
}

// setupTestClient creates a test client with default options
func setupTestClient(t *testing.T, address string, opts ...ClientOption) (*Client, func()) {
	t.Helper()

	// Create test logger
	logConfig := logger.LogConfig{
		Level:  "error",
		Format: "json",
		Output: "stdout",
	}
	log, err := logger.New(logConfig)
	require.NoError(t, err)

	// Add logger to options
	allOpts := append([]ClientOption{
		WithLogger(log),
		WithTimeout(5 * time.Second),
	}, opts...)

	client, err := NewClient(address, allOpts...)
	require.NoError(t, err)

	cleanup := func() {
		client.Close()
	}

	return client, cleanup
}

func TestNewClient(t *testing.T) {
	mock := &mockQuicBaaSServer{}
	addr, cfg, cleanup := setupTestServer(t, mock)
	defer cleanup()

	client, clientCleanup := setupTestClient(t, addr, WithTLSConfig(cfg))
	defer clientCleanup()

	assert.NotNil(t, client)
	assert.Equal(t, addr, client.address)
	assert.True(t, client.isConnected())

	// The dial does not wait for the handshake: a call proves it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.client.Health(ctx, &proto.HealthRequest{})
	require.NoError(t, err)
}

func TestClientConnectionManagement(t *testing.T) {
	t.Run("Disconnect", func(t *testing.T) {
		mock := &mockQuicBaaSServer{}
		addr, cfg, cleanup := setupTestServer(t, mock)
		defer cleanup()

		client, _ := setupTestClient(t, addr, WithTLSConfig(cfg))

		assert.True(t, client.isConnected())

		err := client.Disconnect()
		assert.NoError(t, err)
		assert.False(t, client.isConnected())
	})

	t.Run("Close", func(t *testing.T) {
		mock := &mockQuicBaaSServer{}
		addr, cfg, cleanup := setupTestServer(t, mock)
		defer cleanup()

		client, _ := setupTestClient(t, addr, WithTLSConfig(cfg))

		err := client.Close()
		assert.NoError(t, err)
		assert.False(t, client.isConnected())

		// Closing again should be safe
		err = client.Close()
		assert.NoError(t, err)
	})
}

func TestNewClient_ConnectionFailure(t *testing.T) {
	t.Run("no TLS configuration", func(t *testing.T) {
		client, err := NewClient("localhost:99999",
			WithTimeout(100*time.Millisecond),
			WithRetry(1, 10*time.Millisecond),
		)

		assert.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "TLS configuration is required")
	})

	t.Run("server gone", func(t *testing.T) {
		mock := &mockQuicBaaSServer{}
		addr, cfg, cleanup := setupTestServer(t, mock)

		client, clientCleanup := setupTestClient(t, addr,
			WithTLSConfig(cfg),
			WithDialOptions(grpc.WithBlock()),
		)
		defer clientCleanup()

		// Stop the server, then drop the connection without closing the client.
		cleanup()
		client.mu.Lock()
		require.NoError(t, client.conn.Close())
		client.connected = false
		client.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		err := client.Connect(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to connect")
		assert.False(t, client.isConnected())
	})
}

func TestClient_ConnectWhenClosed(t *testing.T) {
	mock := &mockQuicBaaSServer{}
	addr, cfg, cleanup := setupTestServer(t, mock)
	defer cleanup()

	client, clientCleanup := setupTestClient(t, addr, WithTLSConfig(cfg))
	clientCleanup() // This closes the client

	// Try to connect when closed
	err := client.Connect(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
}

func TestClient_EnsureConnectedReconnects(t *testing.T) {
	mock := &mockQuicBaaSServer{}
	addr, cfg, cleanup := setupTestServer(t, mock)
	defer cleanup()

	client, clientCleanup := setupTestClient(t, addr, WithTLSConfig(cfg))
	defer clientCleanup()

	// Drop the connection without closing the client: ensureConnected
	// reconnects.
	client.mu.Lock()
	require.NoError(t, client.conn.Close())
	client.connected = false
	client.mu.Unlock()

	err := client.ensureConnected(context.Background())
	assert.NoError(t, err)
	assert.True(t, client.isConnected())

	// Disconnect is Close, and a closed client does not reconnect.
	err = client.Disconnect()
	assert.NoError(t, err)

	err = client.ensureConnected(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
	assert.False(t, client.isConnected())
}
