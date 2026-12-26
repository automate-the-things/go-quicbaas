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

//go:build !integration && raft && local && quic && rest && mcp && vector && qrdb_vector && timeseries && rag

package server

import (
	"context"
	"encoding/json"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const pagingVectorCount = 250

// pagingEmbedding is unique per id, so under the euclidean metric each
// vector's exact nearest neighbour is itself.
func pagingEmbedding(i int) []float32 {
	return []float32{float32(i), float32(i % 7), 1}
}

// seedPagingNamespace creates a euclidean namespace on the node and upserts
// vectors with IDs 1..pagingVectorCount.
func seedPagingNamespace(t *testing.T, ctx context.Context, vs interfaces.VectorStorage, ns string) {
	t.Helper()
	require.NoError(t, vs.CreateNamespace(ctx, &interfaces.VectorNamespaceInfo{
		Name:           ns,
		Dimension:      3,
		DistanceMetric: "euclidean",
		IndexType:      "flat",
	}))
	batch := make([]*interfaces.VectorValue, 0, pagingVectorCount)
	for i := 1; i <= pagingVectorCount; i++ {
		batch = append(batch, &interfaces.VectorValue{ID: uint64(i), Embedding: pagingEmbedding(i)})
	}
	require.NoError(t, vs.BatchUpsertVectors(ctx, ns, batch))
}

// TestNodeVectorStorage_ScanNamespaceOffsetPages checks that the node adapter
// passes VectorScanOptions.Offset to the node: pages of 100 at offsets 0, 100
// and 200 of 250 vectors hold 100, 100 and 50. Without the offset every page
// is the first one, 100 long. The node's scan does not keep one order between
// calls, so the test checks page sizes, not which IDs each page holds.
func TestNodeVectorStorage_ScanNamespaceOffsetPages(t *testing.T) {
	client := newEmbeddedVectorClient(t)
	vs := newNodeVectorStorage(client)
	ctx := tenantctx.WithSystem(context.Background())

	const ns = "paging"
	seedPagingNamespace(t, ctx, vs, ns)

	for _, tc := range []struct {
		offset int
		want   int
	}{{0, 100}, {100, 100}, {200, 50}} {
		page, err := vs.ScanNamespace(ctx, ns, &interfaces.VectorScanOptions{
			Limit:  100,
			Offset: tc.offset,
		})
		require.NoError(t, err)
		assert.Len(t, page, tc.want, "page at offset %d", tc.offset)
		ids := make(map[uint64]struct{}, len(page))
		for _, v := range page {
			assert.GreaterOrEqual(t, v.ID, uint64(1))
			assert.LessOrEqual(t, v.ID, uint64(pagingVectorCount))
			ids[v.ID] = struct{}{}
		}
		assert.Len(t, ids, len(page), "a page holds no duplicate at offset %d", tc.offset)
	}
}

// TestVectorService_IndexLoadsEveryPage checks that the vector service's
// index, built from the node, holds vectors beyond the node's first page.
func TestVectorService_IndexLoadsEveryPage(t *testing.T) {
	client := newEmbeddedVectorClient(t)
	storage := newNodeVectorStorage(client)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)

	const ns = "paging-index"
	seedPagingNamespace(t, ctx, storage, ns)

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(log),
		service.WithVectorIndexFactory(NewVectorIndexFactory()))
	require.NoError(t, err)

	for _, id := range []int{pagingVectorCount, 150, 1} {
		resp, err := svc.SearchSimilar(ctx, &service.SearchSimilarRequest{
			Namespace:   ns,
			QueryVector: pagingEmbedding(id),
			K:           1,
		})
		require.NoError(t, err)
		require.Len(t, resp.Results, 1, "search for vector %d", id)
		assert.Equal(t, uint64(id), resp.Results[0].ID, "nearest neighbour of vector %d", id)
	}
}

// TestVectorService_ExportHoldsEveryVectorOnce checks that an export from the
// node holds each vector once when the namespace is an exact multiple of the
// batch size, and that it ends with the last full batch.
func TestVectorService_ExportHoldsEveryVectorOnce(t *testing.T) {
	client := newEmbeddedVectorClient(t)
	storage := newNodeVectorStorage(client)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)

	const ns = "paging-export"
	seedPagingNamespace(t, ctx, storage, ns)

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(log))
	require.NoError(t, err)

	const batchSize = 125
	require.Zero(t, pagingVectorCount%batchSize, "the namespace is an exact multiple of the batch size")

	exported := 0
	ids := make(map[string]struct{}, pagingVectorCount)
	var finals []bool
	err = service.ExportVectors(ctx, svc, &service.ExportVectorsRequest{Namespace: ns, BatchSize: batchSize},
		func(c *service.ExportVectorsChunk) error {
			var batch service.VectorExportBatch
			if err := json.Unmarshal(c.Data, &batch); err != nil {
				return err
			}
			for _, v := range batch.Vectors {
				ids[v.ID] = struct{}{}
			}
			exported += len(batch.Vectors)
			finals = append(finals, c.IsFinal)
			return nil
		})
	require.NoError(t, err)
	assert.Len(t, ids, pagingVectorCount, "every vector is exported")
	assert.Equal(t, pagingVectorCount, exported, "no vector is exported twice")
	require.Len(t, finals, pagingVectorCount/batchSize, "every chunk is a full batch")
	for i, final := range finals {
		assert.Equal(t, i == len(finals)-1, final, "only the last chunk is final, chunk %d", i+1)
	}
}

// readRecorder is a vector client that records the reads an export makes.
type readRecorder struct {
	*fakeScanVectorClient
	lists []qrdbtransport.ListVectorsRequest
	gets  []qrdbtransport.GetVectorRequest
}

func (r *readRecorder) ListVectors(ctx context.Context, req *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	r.lists = append(r.lists, *req)
	return r.fakeScanVectorClient.ListVectors(ctx, req)
}

func (r *readRecorder) GetVector(ctx context.Context, req *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	r.gets = append(r.gets, *req)
	return r.fakeScanVectorClient.GetVector(ctx, req)
}

// TestVectorService_ExportReadsAtStrongConsistency checks that every read an
// export sends to the node asks for the strongest consistency level.
func TestVectorService_ExportReadsAtStrongConsistency(t *testing.T) {
	client := &readRecorder{fakeScanVectorClient: newFakeScanVectorClient(5)}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(&listlessNodeStorage{nodeVectorStorage: &nodeVectorStorage{vc: client}}, logger.NewAdapter(log))
	require.NoError(t, err)

	exported := int64(0)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	err = service.ExportVectors(ctx, svc, &service.ExportVectorsRequest{Namespace: "ns", BatchSize: 2},
		func(c *service.ExportVectorsChunk) error {
			exported += c.VectorsExported
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, int64(5), exported)

	require.NotEmpty(t, client.lists)
	require.NotEmpty(t, client.gets)
	for _, req := range client.lists {
		assert.Equal(t, uint8(qrdbtransport.ConsistencyStrong), req.Consistency)
		assert.False(t, req.IncludeVectors, "the listing loads no embedding")
	}
	for _, req := range client.gets {
		assert.Equal(t, uint8(qrdbtransport.ConsistencyStrong), req.Consistency)
	}
}

// listlessNodeStorage is a node storage that reports no namespaces, which the
// service asks for when it starts and the recording client does not serve.
type listlessNodeStorage struct {
	*nodeVectorStorage
}

func (*listlessNodeStorage) ListNamespaces(context.Context) ([]interfaces.VectorNamespaceInfo, error) {
	return nil, nil
}

// TestVectorService_ExportRefusesAnotherTenantsNamespace checks on the node
// that a tenant's vectors are exported to that tenant only, whatever name
// another tenant gives.
func TestVectorService_ExportRefusesAnotherTenantsNamespace(t *testing.T) {
	storage := newNodeVectorStorage(newEmbeddedVectorClient(t))
	owner := tenantctx.WithTenant(context.Background(), "export-owner")
	seedPagingNamespace(t, owner, storage, "tenant/export-owner/docs")

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(log))
	require.NoError(t, err)

	export := func(ctx context.Context, ns string) int64 {
		exported := int64(0)
		require.NoError(t, service.ExportVectors(ctx, svc, &service.ExportVectorsRequest{Namespace: ns},
			func(c *service.ExportVectorsChunk) error {
				exported += c.VectorsExported
				return nil
			}))
		return exported
	}
	require.Equal(t, int64(pagingVectorCount), export(owner, "docs"), "the owner exports its vectors")

	other := tenantctx.WithTenant(context.Background(), "export-other")
	for _, ns := range []string{"docs", "tenant/export-owner/docs", "../export-owner/docs"} {
		assert.Zero(t, export(other, ns), "another tenant exports %q", ns)
	}
}
