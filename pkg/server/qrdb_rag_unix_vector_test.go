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
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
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

	// The node's servicer is replaced by a recording one the proxy resolves
	// per call: the call must reach it and succeed, so an unregistered RPC
	// (Unimplemented) or a failed socket (Unavailable) fails the test.
	rec := &recordingRAGServicer{RAGServicer: srv.qrdbRAGSvc}
	srv.qrdbRAGSvc = rec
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
	require.NoError(t, err, "the RAG RPC reaches the node servicer over the Unix socket")
	assert.Equal(t, []string{"docs"}, rec.listed(), "the node servicer observed the call")
}

// recordingRAGServicer records ListDocuments calls and answers them with an
// empty listing; the other verbs go to the wrapped servicer.
type recordingRAGServicer struct {
	qrdbservice.RAGServicer
	mu         sync.Mutex
	namespaces []string
}

func (r *recordingRAGServicer) ListDocuments(_ context.Context, req *qrdbservice.ListRAGDocumentsRequest) (*qrdbservice.ListRAGDocumentsResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.namespaces = append(r.namespaces, req.Namespace)
	return &qrdbservice.ListRAGDocumentsResponse{}, nil
}

func (r *recordingRAGServicer) listed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.namespaces...)
}
