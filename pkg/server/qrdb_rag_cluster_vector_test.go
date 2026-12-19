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
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestQRDBRAG_ClusteredNodeRefusesMutations pins that a clustered node
// refuses document ingest and delete before any write, since go-qrdb has no
// write fenced by the document lease, while query keeps answering; a
// standalone node over the same storage still ingests and deletes.
func TestQRDBRAG_ClusteredNodeRefusesMutations(t *testing.T) {
	ctx := context.Background()
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	standalone := qrdbRAGTestNode(vec, kv)
	qrdbRAGTestIngest(t, standalone, qrdbRAGTwoParagraphs)
	keys, ids := qrdbRAGTestKeys(kv, ""), qrdbRAGTestVectorIDs(vec)

	clustered := qrdbRAGTestNode(vec, kv).(*qrdbRAGService)
	clustered.clustered = true

	_, err := clustered.IngestDocument(ctx, &qrdbservice.IngestDocumentRequest{
		DocumentID: "doc-2", Text: qrdbRAGTwoParagraphs, Namespace: "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	var refused *qrdbRAGClusteredMutationError
	require.True(t, errors.As(err, &refused), "ingest on a clustered node: got %T: %v", err, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Equal(t, "doc-2", refused.DocumentID)

	_, err = clustered.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.True(t, errors.As(err, &refused), "delete on a clustered node: got %T: %v", err, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))

	assert.ElementsMatch(t, keys, qrdbRAGTestKeys(kv, ""), "the refused calls write no key")
	assert.ElementsMatch(t, ids, qrdbRAGTestVectorIDs(vec), "the refused calls write no vector")

	resp, err := clustered.Query(ctx, &qrdbservice.RAGQueryRequest{Query: "apples", Namespace: "docs", TopK: 5})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Results, "a clustered node still answers queries")

	del, err := standalone.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err, "a standalone node still deletes")
	assert.Equal(t, 2, del.ChunksRemoved)
}

// TestQRDBRAG_ClusterModeRefusesMutationsOverGRPC pins that the node built
// in cluster mode wires the refusal into the servicer it registers, and
// that go-qrdb's RPCs carry it to the caller as FailedPrecondition.
func TestQRDBRAG_ClusterModeRefusesMutationsOverGRPC(t *testing.T) {
	srv := newModuleHostTestServer(t)
	srv.config.Server.Mode = config.ServerModeCluster
	_, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	require.NotNil(t, srv.GetQRDBRAGServicer())

	node := ggrpc.NewServer()
	qrdbsdkserver.RegisterGRPCService(node, nil, nil, srv.buildQRDBRegisterOptions()...)

	dir, err := os.MkdirTemp("/tmp", "qbragc")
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
	client := qrdbv1.NewQRDBServiceClient(conn)

	_, err = client.RAGIngestDocument(ctx, &qrdbv1.RAGIngestDocumentRequest{DocumentId: "doc-1", Namespace: "docs", Text: qrdbRAGTwoParagraphs})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "ingest: %v", err)
	assert.Contains(t, err.Error(), "clustered node")

	_, err = client.RAGDeleteDocument(ctx, &qrdbv1.RAGDeleteDocumentRequest{DocumentId: "doc-1", Namespace: "docs"})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "delete: %v", err)
	assert.Contains(t, err.Error(), "clustered node")
}
