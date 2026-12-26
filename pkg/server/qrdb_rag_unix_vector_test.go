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

//go:build vector && qrdb_vector

package server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// TestQRDBRAG_UnixSocketReachesNodeServicer registers the qrdb gRPC service
// with the broker's register options, as the Unix-only node does, and calls
// a go-qrdb RAG RPC over a Unix socket: the call reaches the node's RAG
// servicer instead of being refused as an unconfigured service.
func TestQRDBRAG_UnixSocketReachesNodeServicer(t *testing.T) {
	srv := newModuleHostTestServer(t)
	_, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	require.NotNil(t, srv.GetQRDBRAGServicer())

	node := ggrpc.NewServer()
	qrdbsdkserver.RegisterGRPCService(node, nil, nil, srv.buildQRDBRegisterOptions()...)

	dir, err := os.MkdirTemp("/tmp", "qbrag")
	require.NoError(t, err)
	socket := filepath.Join(dir, "s.sock")
	lis, err := net.Listen("unix", socket)
	require.NoError(t, err)
	go func() { _ = node.Serve(lis) }()

	conn, err := ggrpc.NewClient("unix://"+socket, ggrpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn.Close()
		node.Stop()
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove socket dir: %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = qrdbv1.NewQRDBServiceClient(conn).RAGListDocuments(ctx, &qrdbv1.RAGListDocumentsRequest{Namespace: "docs"})
	require.Error(t, err, "the unbound node servicer refuses the call")
	assert.NotContains(t, err.Error(), "not configured", "the RAG service is registered on the Unix surface")
}
