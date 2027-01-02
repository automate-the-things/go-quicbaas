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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// limitedVectorStore returns at most 1000 vectors a page, as the vector
// service does, whatever limit is asked for.
type limitedVectorStore struct {
	*memoryVectorStore
}

func (s *limitedVectorStore) SearchByMetadata(ctx context.Context, req *SearchByMetadataRequest) (*SearchByMetadataResponse, error) {
	limited := *req
	limited.Limit = min(limited.Limit, 1000)
	return s.memoryVectorStore.SearchByMetadata(ctx, &limited)
}

// A batch size above the page limit must not make the first full page look
// like the last one: every vector is exported, in pages of the limit.
func TestExportVectors_BatchSizeAboveSearchLimitExportsAll(t *testing.T) {
	store := &limitedVectorStore{memoryVectorStore: seededStore(2500)}

	var sizes []int
	var finals []bool
	ids := map[string]struct{}{}
	err := ExportVectors(context.Background(), store, &ExportVectorsRequest{Namespace: "src", BatchSize: 5000},
		func(c *ExportVectorsChunk) error {
			var batch VectorExportBatch
			if err := json.Unmarshal(c.Data, &batch); err != nil {
				return err
			}
			for _, v := range batch.Vectors {
				ids[v.ID] = struct{}{}
			}
			sizes = append(sizes, len(batch.Vectors))
			finals = append(finals, c.IsFinal)
			return nil
		})

	require.NoError(t, err)
	assert.Len(t, ids, 2500, "every vector is exported")
	assert.Equal(t, []int{1000, 1000, 500}, sizes)
	assert.Equal(t, []bool{false, false, true}, finals, "only the last chunk is final")
}

// The vector service refuses a limit above its maximum. An export asks for
// pages of its own size, so any batch size still exports every vector.
func TestExportVectors_ServicePagesKeepTheBatchMaximum(t *testing.T) {
	for _, batchSize := range []int{5000, 20000} {
		store := newExportStore()
		store.put("ns", numberedVectors(2500)...)
		svc := newExportService(t, newPagedExportStore(store))

		chunks, err := collectExport(systemExportContext(), svc, batchSize)
		require.NoError(t, err)

		ids := map[string]struct{}{}
		var sizes []int
		for _, c := range chunks {
			var batch VectorExportBatch
			require.NoError(t, json.Unmarshal(c.Data, &batch))
			for _, v := range batch.Vectors {
				ids[v.ID] = struct{}{}
			}
			sizes = append(sizes, len(batch.Vectors))
		}
		assert.Len(t, ids, 2500, "batch size %d", batchSize)
		assert.Equal(t, []int{1000, 1000, 500}, sizes, "batch size %d", batchSize)
	}
}
