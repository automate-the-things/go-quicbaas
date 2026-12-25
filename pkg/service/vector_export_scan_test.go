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

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var (
	errExportTooManyPages = errors.New("export read too many pages")
	errExportScan         = errors.New("scan could not finish")
)

// pageLikeNode makes the store answer a filtered scan as the node does: from
// a map, so in another order on each call, and with an offset at or past the
// end ignored. It fails after 10 calls, so no export loops without end.
func pageLikeNode(s *fullScanStore) {
	calls := 0
	s.scanByMultiFiltersFn = func(_ context.Context, _ string, _ []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		calls++
		if calls > 10 {
			return nil, errExportTooManyPages
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		values := make([]*interfaces.VectorValue, 0, len(s.vecs))
		for id, emb := range s.vecs {
			values = append(values, &interfaces.VectorValue{ID: id, Embedding: emb})
		}
		if opts.Offset < len(values) {
			values = values[opts.Offset:]
		}
		return values[:min(opts.Limit, len(values))], nil
	}
}

// exportScanStore records the options of a full scan and answers it with
// fixed values or a fixed error.
type exportScanStore struct {
	*fullScanStore
	values    []*interfaces.VectorValue
	err       error
	namespace string
	opts      interfaces.VectorScanOptions
}

func (s *exportScanStore) ScanAllVectors(_ context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	s.namespace = namespace
	s.opts = *opts
	return s.values, s.err
}

// collectExport runs an export of the namespace "ns" and returns its chunks.
func collectExport(ctx context.Context, vs VectorService, batchSize int) ([]*ExportVectorsChunk, error) {
	var chunks []*ExportVectorsChunk
	err := ExportVectors(ctx, vs, &ExportVectorsRequest{Namespace: "ns", BatchSize: batchSize},
		func(c *ExportVectorsChunk) error {
			chunks = append(chunks, c)
			return nil
		})
	return chunks, err
}

func TestExportVectors_FullReadExportsEachVectorOnce(t *testing.T) {
	for _, tc := range []struct {
		vectors, batchSize int
		sizes              []int
	}{
		{2000, 1000, []int{1000, 1000}},
		{2500, 5000, []int{1000, 1000, 500}},
		{1000, 5000, []int{1000}},
		{5, 2, []int{2, 2, 1}},
	} {
		t.Run(fmt.Sprintf("%d vectors by %d", tc.vectors, tc.batchSize), func(t *testing.T) {
			store := newFullScanStore(tc.vectors)
			pageLikeNode(store)
			svc, err := NewVectorService(store, newVecTestLogger())
			require.NoError(t, err)
			before := store.fullScans

			chunks, err := collectExport(tenantctx.WithSystem(context.Background()), svc, tc.batchSize)
			require.NoError(t, err)
			assert.Equal(t, before+1, store.fullScans, "the export reads the namespace once")

			ids := make([]uint64, 0, tc.vectors)
			sizes := make([]int, 0, len(chunks))
			for i, c := range chunks {
				var batch VectorExportBatch
				require.NoError(t, json.Unmarshal(c.Data, &batch))
				for _, v := range batch.Vectors {
					ids = append(ids, ParseVectorID(v.ID))
				}
				sizes = append(sizes, len(batch.Vectors))
				assert.Equal(t, int64(len(batch.Vectors)), c.VectorsExported)
				assert.Equal(t, int32(i+1), c.BatchNumber)
				assert.Equal(t, int32(i+1), batch.BatchNum)
				assert.Equal(t, int64(len(ids)), batch.Total)
				assert.Equal(t, i == len(chunks)-1, c.IsFinal, "only the last chunk is final")
			}
			assert.Equal(t, tc.sizes, sizes)

			want := make([]uint64, tc.vectors)
			for i := range want {
				want[i] = uint64(i + 1)
			}
			assert.Equal(t, want, ids, "every ID once, in rising order")
		})
	}
}

func TestExportVectors_FullReadKeepsTenantAndFields(t *testing.T) {
	store := &exportScanStore{
		fullScanStore: newFullScanStore(0),
		values: []*interfaces.VectorValue{{
			ID: 7, Version: 3, CreatedAt: 11, UpdatedAt: 12,
			Embedding: []float32{1, 2}, Metadata: map[string]string{"label": "v"},
		}},
	}
	svc, err := NewVectorService(store, newVecTestLogger())
	require.NoError(t, err)

	chunks, err := collectExport(tenantctx.WithTenant(context.Background(), "acme-corp"), svc, 0)
	require.NoError(t, err)

	assert.Equal(t, vectorTenantScopedNamespace("acme-corp", "ns"), store.namespace)
	assert.True(t, store.opts.IncludeVectors)
	assert.True(t, store.opts.IncludeMetadata)
	assert.False(t, store.opts.PauseTrackedWrites, "an export does not hold writes")

	require.Len(t, chunks, 1)
	assert.True(t, chunks[0].IsFinal)
	var batch VectorExportBatch
	require.NoError(t, json.Unmarshal(chunks[0].Data, &batch))
	assert.Equal(t, "ns", batch.Namespace)
	assert.Equal(t, []VectorExportEntry{{
		ID: "7", Version: 3, CreatedAt: 11, UpdatedAt: 12,
		Vector: []float32{1, 2}, Metadata: map[string]string{"label": "v"},
	}}, batch.Vectors)
}

func TestExportVectors_FullReadErrors(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	newService := func(t *testing.T, scanErr error) VectorService {
		t.Helper()
		store := &exportScanStore{fullScanStore: newFullScanStore(0), err: scanErr}
		svc, err := NewVectorService(store, newVecTestLogger())
		require.NoError(t, err)
		return svc
	}

	t.Run("scan error", func(t *testing.T) {
		chunks, err := collectExport(ctx, newService(t, errExportScan), 0)
		require.ErrorIs(t, err, errExportScan)
		assert.Empty(t, chunks)
	})

	t.Run("missing namespace", func(t *testing.T) {
		chunks, err := collectExport(ctx, newService(t, &qrdbtransport.NamespaceNotFoundError{Namespace: "ns"}), 0)
		require.NoError(t, err)
		require.Len(t, chunks, 1)
		assert.True(t, chunks[0].IsFinal)
		assert.Empty(t, chunks[0].Data)
		assert.Equal(t, int32(1), chunks[0].BatchNumber)
	})

	t.Run("no tenant", func(t *testing.T) {
		chunks, err := collectExport(context.Background(), newService(t, nil), 0)
		require.Error(t, err)
		assert.Empty(t, chunks)
	})

	t.Run("closed service", func(t *testing.T) {
		svc := newService(t, nil)
		svc.(*vectorService).closed = true
		chunks, err := collectExport(ctx, svc, 0)
		require.Error(t, err)
		assert.Empty(t, chunks)
	})
}
