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
	"slices"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	qbErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

var (
	errExportTooManyPages = errors.New("export read too many pages")
	errExportScan         = errors.New("scan could not finish")
	errExportRead         = errors.New("disk could not be read")
)

// pageLikeNode makes the store answer a filtered scan as the node does: from
// a map, so in another order on each call, and with an offset at or past the
// end ignored. It fails after 10 calls, so no export loops without end.
func pageLikeNode(s *fullScanStore) {
	calls := 0
	s.scanByMultiFiltersFn = func(_ context.Context, _ string, _ []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		calls++
		if calls > 10 {
			return nil, 0, errExportTooManyPages
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		values := make([]*interfaces.VectorValue, 0, len(s.vecs))
		for id, emb := range s.vecs {
			values = append(values, &interfaces.VectorValue{ID: id, Embedding: emb})
		}
		total := uint64(len(values))
		if opts.Offset < len(values) {
			values = values[opts.Offset:]
		}
		return values[:min(opts.Limit, len(values))], total, nil
	}
}

// readPoints makes the store answer point reads from its vectors.
func readPoints(s *fullScanStore) {
	s.getVectorFn = func(_ context.Context, ns string, id uint64) (*interfaces.VectorValue, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		emb, ok := s.vecs[id]
		if !ok {
			return nil, &qrdbtransport.VectorNotFoundError{Namespace: ns, ID: fmt.Sprint(id)}
		}
		return &interfaces.VectorValue{ID: id, Embedding: emb}, nil
	}
}

// exportStore keeps vectors by namespace, as the node does: an unknown
// namespace has none. It records what an export asks of it.
type exportStore struct {
	*vecMockStorage
	vecs map[string]map[uint64]*interfaces.VectorValue
	// listed is the order the listing answers in; nil lists the IDs falling.
	listed []uint64
	// onList and onRead run before the store answers; an error is the answer.
	onList func() error
	onRead func(id uint64) error

	listOpts   []interfaces.VectorScanOptions
	namespaces []string
	reads      []uint64
}

func newExportStore() *exportStore {
	return &exportStore{
		vecMockStorage: newVecMockStorage(),
		vecs:           map[string]map[uint64]*interfaces.VectorValue{},
	}
}

func (s *exportStore) put(namespace string, vecs ...*interfaces.VectorValue) {
	if s.vecs[namespace] == nil {
		s.vecs[namespace] = map[uint64]*interfaces.VectorValue{}
	}
	for _, vec := range vecs {
		s.vecs[namespace][vec.ID] = vec
	}
}

func (s *exportStore) ScanAllVectors(_ context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	s.namespaces = append(s.namespaces, namespace)
	s.listOpts = append(s.listOpts, *opts)
	if s.onList != nil {
		if err := s.onList(); err != nil {
			return nil, err
		}
	}
	if s.vecs[namespace] == nil {
		return nil, &qrdbtransport.NamespaceNotFoundError{Namespace: namespace}
	}
	ids := s.listed
	if ids == nil {
		for id := range s.vecs[namespace] {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		slices.Reverse(ids)
	}
	values := make([]*interfaces.VectorValue, len(ids))
	for i, id := range ids {
		values[i] = &interfaces.VectorValue{ID: id}
	}
	return values, nil
}

func (s *exportStore) GetVector(_ context.Context, namespace string, id uint64) (*interfaces.VectorValue, error) {
	s.namespaces = append(s.namespaces, namespace)
	s.reads = append(s.reads, id)
	if s.onRead != nil {
		if err := s.onRead(id); err != nil {
			return nil, err
		}
	}
	vec, ok := s.vecs[namespace][id]
	if !ok {
		return nil, &qrdbtransport.VectorNotFoundError{Namespace: namespace, ID: fmt.Sprint(id)}
	}
	return vec, nil
}

// pagedExportStore is an exportStore that cannot list a whole namespace: it
// answers pages in the order of the IDs.
type pagedExportStore struct {
	*vecMockStorage
	store *exportStore
}

func newPagedExportStore(store *exportStore) *pagedExportStore {
	p := &pagedExportStore{vecMockStorage: newVecMockStorage(), store: store}
	p.scanByMultiFiltersFn = func(_ context.Context, namespace string, _ []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
		store.namespaces = append(store.namespaces, namespace)
		ids := make([]uint64, 0, len(store.vecs[namespace]))
		for id := range store.vecs[namespace] {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		var values []*interfaces.VectorValue
		for i := opts.Offset; i < len(ids) && len(values) < opts.Limit; i++ {
			values = append(values, store.vecs[namespace][ids[i]])
		}
		return values, uint64(len(ids)), nil
	}
	return p
}

// numberedVectors returns vectors with IDs 1..n.
func numberedVectors(n int) []*interfaces.VectorValue {
	vecs := make([]*interfaces.VectorValue, n)
	for i := range vecs {
		vecs[i] = &interfaces.VectorValue{ID: uint64(i + 1), Embedding: []float32{float32(i + 1)}}
	}
	return vecs
}

func newExportService(t *testing.T, storage interfaces.VectorStorage, opts ...VectorServiceOption) *vectorService {
	t.Helper()
	svc, err := NewVectorService(storage, newVecTestLogger(), opts...)
	require.NoError(t, err)
	return svc.(*vectorService)
}

func systemExportContext() context.Context {
	return tenantctx.WithSystem(context.Background())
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

// exportedIDs returns the IDs each chunk holds, and checks that the chunks
// count up and that only the last one is final.
func exportedIDs(t *testing.T, chunks []*ExportVectorsChunk) [][]uint64 {
	t.Helper()
	out := make([][]uint64, len(chunks))
	for i, c := range chunks {
		assert.Equal(t, int32(i+1), c.BatchNumber)
		assert.Equal(t, i == len(chunks)-1, c.IsFinal, "chunk %d", i+1)
		out[i] = []uint64{}
		if len(c.Data) == 0 {
			assert.Zero(t, c.VectorsExported)
			continue
		}
		var batch VectorExportBatch
		require.NoError(t, json.Unmarshal(c.Data, &batch))
		for _, v := range batch.Vectors {
			out[i] = append(out[i], ParseVectorID(v.ID))
		}
	}
	return out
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
			readPoints(store)
			svc, err := NewVectorService(store, newVecTestLogger())
			require.NoError(t, err)
			before := store.fullScans

			chunks, err := collectExport(tenantctx.WithSystem(context.Background()), svc, tc.batchSize)
			require.NoError(t, err)
			assert.Equal(t, before+1, store.fullScans, "the export lists the namespace once")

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
	scoped := vectorTenantScopedNamespace("acme-corp", "ns")
	store := newExportStore()
	store.put(scoped, &interfaces.VectorValue{
		ID: 7, Version: 3, CreatedAt: 11, UpdatedAt: 12,
		Embedding: []float32{1, 2}, Metadata: map[string]string{"label": "v"},
	})

	chunks, err := collectExport(tenantctx.WithTenant(context.Background(), "acme-corp"), newExportService(t, store), 0)
	require.NoError(t, err)

	assert.Equal(t, []string{scoped, scoped}, store.namespaces, "the listing and the read stay in the tenant's scope")
	require.Len(t, store.listOpts, 1)
	assert.False(t, store.listOpts[0].PauseTrackedWrites, "an export does not hold writes")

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

// An export must not hold the namespace: the listing asks for no embedding
// and no metadata, and a batch is read only when the one before it is sent.
func TestExportVectors_ReadsOneBatchAtATime(t *testing.T) {
	store := newExportStore()
	store.put("ns", numberedVectors(5)...)
	svc := newExportService(t, store)

	var readsAtSend []int
	err := ExportVectors(systemExportContext(), svc, &ExportVectorsRequest{Namespace: "ns", BatchSize: 2},
		func(*ExportVectorsChunk) error {
			readsAtSend = append(readsAtSend, len(store.reads))
			return nil
		})
	require.NoError(t, err)

	require.Len(t, store.listOpts, 1)
	assert.False(t, store.listOpts[0].IncludeVectors, "the listing loads no embedding")
	assert.False(t, store.listOpts[0].IncludeMetadata, "the listing loads no metadata")
	assert.Equal(t, []int{2, 4, 5}, readsAtSend, "vectors read when each chunk is sent")
}

// A writer of the service's lock must not wait for an export's storage call
// or for the caller that takes the chunks.
func TestExportVectors_HoldsNoLockWhileItReadsOrSends(t *testing.T) {
	store := newExportStore()
	store.put("ns", numberedVectors(3)...)
	svc := newExportService(t, store)

	var held []string
	check := func(where string) {
		if !svc.mu.TryLock() {
			held = append(held, where)
			return
		}
		svc.mu.Unlock()
	}
	store.onList = func() error { check("list"); return nil }
	store.onRead = func(uint64) error { check("read"); return nil }

	err := ExportVectors(systemExportContext(), svc, &ExportVectorsRequest{Namespace: "ns", BatchSize: 2},
		func(*ExportVectorsChunk) error { check("send"); return nil })
	require.NoError(t, err)
	assert.Len(t, store.reads, 3)
	assert.Empty(t, held, "the lock was held")
}

func TestExportVectors_StopsWhenServiceClosesOrCallerLeaves(t *testing.T) {
	run := func(t *testing.T, afterFirst func(svc *vectorService, cancel context.CancelFunc)) (*exportStore, int, error) {
		t.Helper()
		store := newExportStore()
		store.put("ns", numberedVectors(4)...)
		svc := newExportService(t, store)
		ctx, cancel := context.WithCancel(systemExportContext())
		defer cancel()
		sent := 0
		err := ExportVectors(ctx, svc, &ExportVectorsRequest{Namespace: "ns", BatchSize: 2},
			func(c *ExportVectorsChunk) error {
				sent++
				assert.False(t, c.IsFinal, "an export that stops early sends no final chunk")
				afterFirst(svc, cancel)
				return nil
			})
		return store, sent, err
	}

	t.Run("service closed", func(t *testing.T) {
		store, sent, err := run(t, func(svc *vectorService, _ context.CancelFunc) {
			svc.mu.Lock()
			svc.closed = true
			svc.mu.Unlock()
		})
		var unavailable *api.ServiceUnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Equal(t, 1, sent)
		assert.Len(t, store.reads, 2)
	})

	t.Run("caller gone", func(t *testing.T) {
		store, sent, err := run(t, func(_ *vectorService, cancel context.CancelFunc) { cancel() })
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, sent)
		assert.Len(t, store.reads, 2)
	})
}

// The export orders the IDs itself and drops repeats, whatever the storage's
// listing answers.
func TestExportVectors_OrdersTheListingByID(t *testing.T) {
	store := newExportStore()
	store.put("ns", numberedVectors(5)...)
	store.listed = []uint64{4, 1, 5, 1, 3, 2, 4}

	chunks, err := collectExport(systemExportContext(), newExportService(t, store), 2)
	require.NoError(t, err)
	assert.Equal(t, [][]uint64{{1, 2}, {3, 4}, {5}}, exportedIDs(t, chunks))
}

func TestExportVectors_LeavesOutVectorsDeletedDuringTheExport(t *testing.T) {
	for name, gone := range map[string]error{
		"vector not found":    &qrdbtransport.VectorNotFoundError{Namespace: "ns", ID: "x"},
		"namespace not found": &qrdbtransport.NamespaceNotFoundError{Namespace: "ns"},
		"not-found code":      NewError(qbErrors.ErrNotFound, "vector.Get", "no such vector"),
		"not-found status":    status.Error(codes.NotFound, "no such vector"),
	} {
		for _, tc := range []struct {
			name    string
			deleted []uint64
			want    [][]uint64
		}{
			{"the batch fills from the next vectors", []uint64{2}, [][]uint64{{1, 3}, {4, 5}}},
			{"an empty chunk ends the export", []uint64{3, 4, 5}, [][]uint64{{1, 2}, {}}},
			{"every vector", []uint64{1, 2, 3, 4, 5}, [][]uint64{{}}},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				store := newExportStore()
				store.put("ns", numberedVectors(5)...)
				store.onRead = func(id uint64) error {
					if slices.Contains(tc.deleted, id) {
						return gone
					}
					return nil
				}
				chunks, err := collectExport(systemExportContext(), newExportService(t, store), 2)
				require.NoError(t, err)
				assert.Equal(t, tc.want, exportedIDs(t, chunks))
			})
		}
	}
}

// Only a vector known to be gone may be left out: any other answer fails the
// export, and no final chunk calls it complete.
func TestExportVectors_FailsWhenAVectorCannotBeRead(t *testing.T) {
	failAt := func(cause error) func(*exportStore) {
		return func(s *exportStore) {
			s.onRead = func(id uint64) error {
				if id == 3 {
					return cause
				}
				return nil
			}
		}
	}
	for name, tc := range map[string]struct {
		cause error
		setup func(*exportStore)
	}{
		"storage error":  {errExportRead, failAt(errExportRead)},
		"no vector":      {errExportVectorAnswer, func(s *exportStore) { s.vecs["ns"][3] = nil }},
		"another vector": {errExportVectorAnswer, func(s *exportStore) { s.vecs["ns"][3] = &interfaces.VectorValue{ID: 9} }},
	} {
		t.Run(name, func(t *testing.T) {
			store := newExportStore()
			store.put("ns", numberedVectors(4)...)
			tc.setup(store)
			svc := newExportService(t, store)
			failures := exportFailures(t, "read_failed")

			chunks, err := collectExport(systemExportContext(), svc, 2)
			require.ErrorIs(t, err, tc.cause)
			var readErr *ExportVectorReadError
			require.ErrorAs(t, err, &readErr)
			assert.Equal(t, uint64(3), readErr.ID)
			assert.Contains(t, err.Error(), "read vector 3: "+tc.cause.Error())
			require.Len(t, chunks, 1)
			assert.False(t, chunks[0].IsFinal)
			assert.Equal(t, failures+1, exportFailures(t, "read_failed"))
		})
	}
}

// exportFailures reads the export's error counter of one kind.
func exportFailures(t *testing.T, kind string) float64 {
	t.Helper()
	families, err := metrics.Registry().Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "quicbaas_vector_operation_errors_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["operation"] == exportMetric && labels["error_type"] == kind {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestExportVectors_FullReadErrors(t *testing.T) {
	ctx := systemExportContext()
	newService := func(t *testing.T, scanErr error) *vectorService {
		t.Helper()
		store := newExportStore()
		store.put("ns", numberedVectors(1)...)
		store.onList = func() error { return scanErr }
		return newExportService(t, store)
	}

	t.Run("scan error", func(t *testing.T) {
		svc := newService(t, errExportScan)
		failures := exportFailures(t, "scan_failed")
		chunks, err := collectExport(ctx, svc, 0)
		require.ErrorIs(t, err, errExportScan)
		assert.Empty(t, chunks)
		assert.Equal(t, failures+1, exportFailures(t, "scan_failed"))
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
		require.True(t, IsForbidden(err), "got %v", err)
		assert.Empty(t, chunks)
	})

	t.Run("closed service", func(t *testing.T) {
		svc := newService(t, nil)
		svc.closed = true
		chunks, err := collectExport(ctx, svc, 0)
		var unavailable *api.ServiceUnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Empty(t, chunks)
	})
}

// bothExportStorages runs a test over a storage that can list a namespace and
// over one that can only page through it; store holds the vectors of both.
func bothExportStorages(t *testing.T, run func(t *testing.T, store *exportStore, storage interfaces.VectorStorage)) {
	t.Helper()
	t.Run("storage that lists", func(t *testing.T) {
		store := newExportStore()
		run(t, store, store)
	})
	t.Run("storage that pages", func(t *testing.T) {
		store := newExportStore()
		run(t, store, newPagedExportStore(store))
	})
}

// The service reads one shard: an export of another one is refused instead of
// answered with that shard's vectors.
func TestExportVectors_RefusesAnotherShard(t *testing.T) {
	const other = shards.PlatformShardID + 7
	for _, tc := range []struct {
		name               string
		service, requested uint64
		refused            bool
	}{
		{"no shard asked for", other, 0, false},
		{"the service's shard", other, other, false},
		{"another shard", other, other + 1, true},
		{"the default shard of a service without one", 0, shards.PlatformShardID, false},
		{"another shard of a service without one", 0, other, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bothExportStorages(t, func(t *testing.T, store *exportStore, storage interfaces.VectorStorage) {
				store.put("ns", numberedVectors(1)...)
				svc := newExportService(t, storage, WithVectorShardID(tc.service))
				sent := 0
				err := ExportVectors(systemExportContext(), svc, &ExportVectorsRequest{Namespace: "ns", ShardID: tc.requested},
					func(c *ExportVectorsChunk) error { sent += int(c.VectorsExported); return nil })
				if !tc.refused {
					require.NoError(t, err)
					assert.Equal(t, 1, sent)
					return
				}
				require.True(t, IsInvalidInput(err), "got %v", err)
				var mismatch *ExportShardMismatchError
				require.ErrorAs(t, err, &mismatch)
				assert.Equal(t, tc.requested, mismatch.Requested)
				assert.Zero(t, sent)
				assert.Empty(t, store.namespaces, "the storage is not read")
			})
		})
	}
}

// No namespace name takes a tenant out of its own scope, and an export reads
// exactly the namespace a metadata search of the same name reads.
func TestExportVectors_KeepsEachTenantInItsScope(t *testing.T) {
	for _, name := range []string{"ns", "tenant/other/ns", "../other/ns", "/ns", "../../tenant/other/ns"} {
		t.Run(name, func(t *testing.T) {
			bothExportStorages(t, func(t *testing.T, store *exportStore, storage interfaces.VectorStorage) {
				store.put("tenant/other/ns", numberedVectors(3)...)
				store.put("ns", numberedVectors(3)...)
				svc := newExportService(t, storage)
				ctx := tenantctx.WithTenant(context.Background(), "acme-corp")

				var chunks []*ExportVectorsChunk
				err := ExportVectors(ctx, svc, &ExportVectorsRequest{Namespace: name},
					func(c *ExportVectorsChunk) error { chunks = append(chunks, c); return nil })
				require.NoError(t, err)
				assert.Equal(t, [][]uint64{{}}, exportedIDs(t, chunks), "another tenant's vectors are not exported")
				assert.Equal(t, []string{"tenant/acme-corp/" + name}, store.namespaces)

				paged := newExportStore()
				_, err = newExportService(t, newPagedExportStore(paged)).SearchByMetadata(ctx, &SearchByMetadataRequest{Namespace: name})
				require.NoError(t, err)
				assert.Equal(t, paged.namespaces, store.namespaces)
			})
		})
	}

	t.Run("the owner exports them", func(t *testing.T) {
		bothExportStorages(t, func(t *testing.T, store *exportStore, storage interfaces.VectorStorage) {
			store.put("tenant/other/ns", numberedVectors(3)...)
			chunks, err := collectExport(tenantctx.WithTenant(context.Background(), "other"), newExportService(t, storage), 0)
			require.NoError(t, err)
			assert.Equal(t, [][]uint64{{1, 2, 3}}, exportedIDs(t, chunks))
		})
	})
}

// An export refuses what a metadata search refuses, before it reads.
func TestExportVectors_RefusesWhatASearchRefuses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		namespace string
	}{
		{"no namespace", systemExportContext(), ""},
		{"no tenant", context.Background(), "ns"},
		{"bad tenant", tenantctx.WithTenant(context.Background(), "../other"), "ns"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newExportStore()
			store.put("ns", numberedVectors(1)...)
			svc := newExportService(t, store)

			_, searchErr := svc.SearchByMetadata(tc.ctx, &SearchByMetadataRequest{Namespace: tc.namespace})
			require.Error(t, searchErr)
			next, err := svc.readForExport(tc.ctx, &ExportVectorsRequest{Namespace: tc.namespace}, 1)
			require.Error(t, err)
			assert.Equal(t, searchErr.Error(), err.Error())
			assert.Nil(t, next)
			assert.Empty(t, store.namespaces, "the storage is not read")
		})
	}
}

// pagesStore answers a metadata search with fixed pages, by call.
type pagesStore struct {
	VectorService
	pages [][]uint64
	calls int
}

func (s *pagesStore) SearchByMetadata(context.Context, *SearchByMetadataRequest) (*SearchByMetadataResponse, error) {
	if s.calls == len(s.pages) {
		return nil, errExportTooManyPages
	}
	resp := &SearchByMetadataResponse{}
	for _, id := range s.pages[s.calls] {
		resp.Results = append(resp.Results, &VectorData{ID: id})
	}
	s.calls++
	return resp, nil
}

func TestExportVectors_PagesEndAndDoNotRepeat(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages [][]uint64
		want  [][]uint64
	}{
		{"an offset past the end is ignored", [][]uint64{{1, 2}, {3, 4}, {1, 2}}, [][]uint64{{1, 2}, {3, 4}, {}}},
		{"an offset past the end gives no vector", [][]uint64{{1, 2}, {3, 4}, {}}, [][]uint64{{1, 2}, {3, 4}, {}}},
		{"a page repeats a vector", [][]uint64{{1, 2}, {2, 3}, {4}}, [][]uint64{{1, 2}, {3}, {4}}},
		{"the last page only repeats", [][]uint64{{1, 2}, {2}}, [][]uint64{{1, 2}, {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks, err := collectExport(context.Background(), &pagesStore{pages: tc.pages}, 2)
			require.NoError(t, err)
			assert.Equal(t, tc.want, exportedIDs(t, chunks))
		})
	}
}

// Pages in another order on each call, and an offset past the end ignored,
// must not keep the export going or repeat a vector.
func TestExportVectors_PagesWithoutOrderEnd(t *testing.T) {
	store := newFullScanStore(6)
	pageLikeNode(store)

	chunks, err := collectExport(systemExportContext(), newExportService(t, store.vecMockStorage), 2)
	require.NoError(t, err)
	seen := map[uint64]struct{}{}
	for _, ids := range exportedIDs(t, chunks) {
		for _, id := range ids {
			assert.NotContains(t, seen, id)
			seen[id] = struct{}{}
		}
	}
	assert.NotEmpty(t, seen)
}
