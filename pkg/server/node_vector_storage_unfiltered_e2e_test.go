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
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestVectorService_UnfilteredPagesHoldEveryVectorOnce checks that offset
// pages of a whole namespace are ordered by ID, hold every vector once and
// end: the page at the end of the namespace is empty.
func TestVectorService_UnfilteredPagesHoldEveryVectorOnce(t *testing.T) {
	client := newEmbeddedVectorClient(t)
	storage := newNodeVectorStorage(client)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)

	const ns = "unfiltered-pages"
	seedPagingNamespace(t, ctx, storage, ns)

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(log),
		service.WithVectorIndexFactory(NewVectorIndexFactory()))
	require.NoError(t, err)

	const pageSize = 50
	want := make([]uint64, 0, pagingVectorCount)
	got := make([]uint64, 0, pagingVectorCount)
	for offset := 0; offset < pagingVectorCount; offset += pageSize {
		resp, err := svc.SearchByMetadata(ctx, &service.SearchByMetadataRequest{
			Namespace:      ns,
			Limit:          pageSize,
			Offset:         offset,
			IncludeVectors: true,
		})
		require.NoError(t, err)
		require.Len(t, resp.Results, pageSize, "page at offset %d", offset)
		for i, v := range resp.Results {
			want = append(want, uint64(offset+i+1))
			got = append(got, v.ID)
			assert.Len(t, v.Vector, 3, "vector %d", v.ID)
		}
	}
	assert.Equal(t, want, got)

	resp, err := svc.SearchByMetadata(ctx, &service.SearchByMetadataRequest{
		Namespace:      ns,
		Limit:          pageSize,
		Offset:         pagingVectorCount,
		IncludeVectors: true,
	})
	require.NoError(t, err)
	assert.Empty(t, resp.Results, "page at the end of the namespace")
}

// TestVectorService_UnfilteredPageOfMissingNamespace checks that a namespace
// that does not exist gives an empty page, not an error.
func TestVectorService_UnfilteredPageOfMissingNamespace(t *testing.T) {
	client := newEmbeddedVectorClient(t)
	storage := newNodeVectorStorage(client)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)

	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc, err := service.NewVectorService(storage, logger.NewAdapter(log),
		service.WithVectorIndexFactory(NewVectorIndexFactory()))
	require.NoError(t, err)

	resp, err := svc.SearchByMetadata(ctx, &service.SearchByMetadataRequest{
		Namespace:      "no-such-namespace",
		Limit:          50,
		IncludeVectors: true,
	})
	require.NoError(t, err)
	assert.Empty(t, resp.Results)
}
