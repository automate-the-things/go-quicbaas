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
	"errors"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const filterNamespace = "filtered"

// kindEven is the filter the seeded vectors with an even ID match.
var kindEven = []interfaces.VectorMetadataFilter{{Field: "kind", Value: "even"}}

// filterVector is the vector seedFilterNamespace stores under id: an even ID
// has the kind "even", an odd one "odd", and a multiple of five has no kind.
func filterVector(id uint64) *interfaces.VectorValue {
	meta := map[string]string{"n": "x"}
	switch {
	case id%5 == 0:
	case id%2 == 0:
		meta["kind"] = "even"
	default:
		meta["kind"] = "odd"
	}
	return &interfaces.VectorValue{ID: id, Embedding: []float32{float32(id), 1}, Metadata: meta}
}

// evenIDs returns the IDs up to n that match kindEven.
func evenIDs(n uint64) []uint64 {
	var ids []uint64
	for id := uint64(2); id <= n; id += 2 {
		if id%5 != 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// newFilterStorage returns a node storage over a fresh embedded node whose
// namespace holds the filter vectors 1..n.
func newFilterStorage(t *testing.T, n uint64) *nodeVectorStorage {
	t.Helper()
	vs := newNodeVectorStorage(newEmbeddedVectorClient(t)).(*nodeVectorStorage)
	require.NoError(t, vs.CreateNamespace(filterContext(), &interfaces.VectorNamespaceInfo{
		Name: filterNamespace, Dimension: 2, DistanceMetric: "cosine", IndexType: "flat",
	}))
	putFilterVectors(t, vs, 1, n)
	return vs
}

func putFilterVectors(t *testing.T, vs *nodeVectorStorage, from, to uint64) {
	t.Helper()
	for start := from; start <= to; start += 500 {
		var batch []*interfaces.VectorValue
		for id := start; id < start+500 && id <= to; id++ {
			batch = append(batch, filterVector(id))
		}
		require.NoError(t, vs.BatchUpsertVectors(filterContext(), filterNamespace, batch))
	}
}

func filterContext() context.Context { return tenantctx.WithSystem(context.Background()) }

// filteredPages reads every page of a filtered scan and returns the IDs in
// the order they came. Each page reports the count wantTotal.
func filteredPages(t *testing.T, vs *nodeVectorStorage, filters []interfaces.VectorMetadataFilter, limit, wantTotal int, vectors bool) []uint64 {
	t.Helper()
	var ids []uint64
	pages := 0
	for offset := 0; offset < wantTotal; offset += limit {
		page, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, filters,
			&interfaces.VectorScanOptions{Limit: limit, Offset: offset, IncludeVectors: vectors})
		require.NoError(t, err)
		assert.Equal(t, uint64(wantTotal), total, "count of the page at offset %d", offset)
		for _, v := range page {
			ids = append(ids, v.ID)
			if vectors {
				assert.Equal(t, []float32{float32(v.ID), 1}, v.Embedding, "embedding of vector %d", v.ID)
			} else {
				assert.Empty(t, v.Embedding, "embedding of vector %d", v.ID)
			}
		}
		pages++
	}
	require.GreaterOrEqual(t, pages, 3)
	return ids
}

// TestScanByMultipleFilters_PagesHoldEveryMatchOnce pages through the matches
// of a namespace larger than one page of the library: each match comes once,
// in the order of the IDs, every page reports the number of all matches, and
// an offset at or past the end gives an empty page with the same number.
func TestScanByMultipleFilters_PagesHoldEveryMatchOnce(t *testing.T) {
	const n = 2300
	vs := newFilterStorage(t, n)

	for name, tc := range map[string]struct {
		filters []interfaces.VectorMetadataFilter
		want    []uint64
	}{
		"filtered":   {kindEven, evenIDs(n)},
		"unfiltered": {nil, idRange(1, n)},
	} {
		t.Run(name, func(t *testing.T) {
			for _, vectors := range []bool{false, true} {
				assert.Equal(t, tc.want, filteredPages(t, vs, tc.filters, 300, len(tc.want), vectors))
			}
			for _, offset := range []int{len(tc.want), len(tc.want) + 7} {
				page, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, tc.filters,
					&interfaces.VectorScanOptions{Limit: 300, Offset: offset, IncludeVectors: true})
				require.NoError(t, err)
				assert.Empty(t, page, "page at offset %d", offset)
				assert.Equal(t, uint64(len(tc.want)), total, "count at offset %d", offset)
			}
		})
	}
}

// TestScanByMultipleFilters_CountIgnoresOldVersions writes some vectors again:
// the library counts each stored version, the scan counts each vector once.
func TestScanByMultipleFilters_CountIgnoresOldVersions(t *testing.T) {
	const n = 1200
	vs := newFilterStorage(t, n)
	putFilterVectors(t, vs, 1, 400)
	putFilterVectors(t, vs, 1, 200)

	want := evenIDs(n)
	assert.Equal(t, want, filteredPages(t, vs, kindEven, 150, len(want), false))
	assert.Equal(t, idRange(1, n), filteredPages(t, vs, nil, 400, n, false))
}

// TestScanByMultipleFilters_EveryFilterMustMatch checks that a vector matches
// only when it has each field with an equal value.
func TestScanByMultipleFilters_EveryFilterMustMatch(t *testing.T) {
	vs := newFilterStorage(t, 10)
	for name, tc := range map[string]struct {
		filters []interfaces.VectorMetadataFilter
		want    int
	}{
		"both match":           {append([]interfaces.VectorMetadataFilter{{Field: "n", Value: "x"}}, kindEven...), 4},
		"one differs":          {append([]interfaces.VectorMetadataFilter{{Field: "n", Value: "y"}}, kindEven...), 0},
		"missing field":        {[]interfaces.VectorMetadataFilter{{Field: "absent", Value: "x"}}, 0},
		"missing field, empty": {[]interfaces.VectorMetadataFilter{{Field: "absent", Value: ""}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			page, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, tc.filters, nil)
			require.NoError(t, err)
			assert.Len(t, page, tc.want)
			assert.Equal(t, uint64(tc.want), total)
		})
	}
}

// TestScanByMultipleFilters_MissingNamespace gives no vectors and no error.
func TestScanByMultipleFilters_MissingNamespace(t *testing.T) {
	vs := newNodeVectorStorage(newEmbeddedVectorClient(t))
	for _, filters := range [][]interfaces.VectorMetadataFilter{nil, kindEven} {
		page, total, err := vs.ScanByMultipleFilters(filterContext(), "no-such-namespace", filters,
			&interfaces.VectorScanOptions{Limit: 10, IncludeVectors: true})
		require.NoError(t, err)
		assert.Empty(t, page)
		assert.Zero(t, total)
	}
}

// TestScanByMultipleFilters_PageHasNoHole changes a listed vector between the
// listing and the read of its embedding, through another client of the node:
// the page is formed again and is full, with the count of what is stored.
func TestScanByMultipleFilters_PageHasNoHole(t *testing.T) {
	for name, change := range map[string]func(ctx context.Context, vc qrdbtransport.VectorClient) error{
		"deleted": func(ctx context.Context, vc qrdbtransport.VectorClient) error {
			_, err := vc.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{Namespace: filterNamespace, ID: 4})
			return err
		},
		"no longer matches": func(ctx context.Context, vc qrdbtransport.VectorClient) error {
			_, err := vc.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{
				Namespace: filterNamespace, ID: 4, Vector: []float32{4, 1}, Metadata: map[string]interface{}{"kind": "odd"},
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			vs := newFilterStorage(t, 20)
			direct := vs.vector()
			vs.vc = &getHookVectorClient{VectorClient: direct, hook: func() {
				require.NoError(t, change(filterContext(), direct))
			}}

			page, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, kindEven,
				&interfaces.VectorScanOptions{Limit: 3, IncludeVectors: true})
			require.NoError(t, err)
			ids := make([]uint64, 0, len(page))
			for _, v := range page {
				ids = append(ids, v.ID)
				assert.Equal(t, []float32{float32(v.ID), 1}, v.Embedding)
				assert.Equal(t, "even", v.Metadata["kind"])
			}
			assert.Equal(t, []uint64{2, 6, 8}, ids)
			assert.Equal(t, uint64(len(evenIDs(20))-1), total)
		})
	}
}

// TestScanByMultipleFilters_FirstPageSeesOtherClientWrite replaces a vector
// through another client, which keeps the namespace's count: the first page
// of a new listing holds the new vector and not the deleted one.
func TestScanByMultipleFilters_FirstPageSeesOtherClientWrite(t *testing.T) {
	for _, vectors := range []bool{false, true} {
		vs := newFilterStorage(t, 10)
		opts := &interfaces.VectorScanOptions{Limit: 10, IncludeVectors: vectors}
		_, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, kindEven, opts)
		require.NoError(t, err)
		require.Equal(t, uint64(4), total)

		_, err = vs.vector().DeleteVector(filterContext(), &qrdbtransport.DeleteVectorRequest{Namespace: filterNamespace, ID: 4})
		require.NoError(t, err)
		_, err = vs.vector().UpsertVector(filterContext(), &qrdbtransport.UpsertVectorRequest{
			Namespace: filterNamespace, ID: 12, Vector: []float32{12, 1}, Metadata: map[string]interface{}{"kind": "even"},
		})
		require.NoError(t, err)

		page, total, err := vs.ScanByMultipleFilters(filterContext(), filterNamespace, kindEven, opts)
		require.NoError(t, err)
		ids := make([]uint64, 0, len(page))
		for _, v := range page {
			ids = append(ids, v.ID)
		}
		assert.Equal(t, []uint64{2, 6, 8, 12}, ids)
		assert.Equal(t, uint64(4), total)
	}
}

// TestScanByMultipleFilters_VectorStaysGone lists a vector that no point read
// finds: the page is formed three times, then the scan fails instead of
// returning a page with a hole.
func TestScanByMultipleFilters_VectorStaysGone(t *testing.T) {
	f := newFakeScanVectorClient(5)
	f.gone = map[uint64]bool{3: true}
	vs := &nodeVectorStorage{vc: f}

	page, total, err := vs.ScanByMultipleFilters(filterContext(), "ns", nil,
		&interfaces.VectorScanOptions{Limit: 5, IncludeVectors: true})
	require.ErrorIs(t, err, errVectorPageChanged)
	assert.Nil(t, page)
	assert.Zero(t, total)
	assert.Equal(t, 3, f.calls, "the namespace is listed again for each try")
}

// TestScanByMultipleFilters_ReadErrorPassesThrough checks that an error of a
// point read other than not found fails the scan at once.
func TestScanByMultipleFilters_ReadErrorPassesThrough(t *testing.T) {
	f := newFakeScanVectorClient(5)
	f.getErr = errors.New("disk could not be read")
	vs := &nodeVectorStorage{vc: f}

	_, _, err := vs.ScanByMultipleFilters(filterContext(), "ns", nil,
		&interfaces.VectorScanOptions{Limit: 5, IncludeVectors: true})
	require.ErrorIs(t, err, f.getErr)
	assert.Equal(t, 1, f.getCalls)
}
