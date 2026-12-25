// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fullScanStore is a storage with the node's verified full scan. Its stored
// count includes overwrites, as go-qrdb's raft count does, and every read
// requires a tenant, as the node's tenant-scoped storage does.
type fullScanStore struct {
	*vecMockStorage
	mu         sync.Mutex
	vecs       map[uint64][]float32
	beforeScan func(s *fullScanStore)
	fullScans  int
	pageScans  int
}

func newFullScanStore(n int) *fullScanStore {
	s := &fullScanStore{vecMockStorage: newVecMockStorage(), vecs: map[uint64][]float32{}}
	for id := uint64(1); id <= uint64(n); id++ {
		s.vecs[id] = []float32{float32(id)}
	}
	s.listNamespacesFn = func(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
		if _, err := tenantctx.FromContext(ctx, "list"); err != nil {
			return nil, err
		}
		return []interfaces.VectorNamespaceInfo{{Name: "ns", VectorCount: uint64(n) + 500}}, nil
	}
	s.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
		return &interfaces.VectorNamespaceInfo{Name: "ns", VectorCount: uint64(n) + 500}, nil
	}
	s.scanNamespaceFn = func(context.Context, string, *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		s.mu.Lock()
		s.pageScans++
		s.mu.Unlock()
		return nil, nil
	}
	return s
}

func (s *fullScanStore) ScanAllVectors(ctx context.Context, _ string, _ *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	if _, err := tenantctx.FromContext(ctx, "vector scan"); err != nil {
		return nil, err
	}
	if s.beforeScan != nil {
		s.beforeScan(s)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fullScans++
	ids := make([]uint64, 0, len(s.vecs))
	for id := range s.vecs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]*interfaces.VectorValue, 0, len(ids))
	for _, id := range ids {
		out = append(out, &interfaces.VectorValue{ID: id, Embedding: slices.Clone(s.vecs[id])})
	}
	return out, nil
}

// embeddingIndex records the embedding each ID holds.
type embeddingIndex struct {
	interfaces.VectorIndex
	held map[uint64][]float32
}

func (e *embeddingIndex) Insert(id uint64, emb []float32) error {
	e.held[id] = slices.Clone(emb)
	return nil
}

func (e *embeddingIndex) Delete(id uint64) error {
	delete(e.held, id)
	return nil
}

// With an inflated count, an overwrite and a delete made after loading
// began, a load through the full scan holds exactly the live vectors at their
// current embeddings, from one read and no offset pages.
func TestRAGIndexPass_FullScanLoadsLiveVectorsAtCurrentEmbedding(t *testing.T) {
	store := newFullScanStore(1500)
	vs := newPassService(t, &shuffledStore{})
	vs.storage = store
	store.beforeScan = func(s *fullScanStore) {
		s.mu.Lock()
		s.vecs[3] = []float32{42}
		delete(s.vecs, 5)
		s.mu.Unlock()
	}
	idx := &embeddingIndex{held: map[uint64][]float32{}}

	loaded, err := vs.loadIndexVectors(tenantctx.WithSystem(context.Background()), "ns", idx)
	require.NoError(t, err)
	assert.Equal(t, 1499, loaded)
	assert.Len(t, idx.held, 1499)
	assert.Equal(t, []float32{42}, idx.held[3], "the overwrite's embedding is indexed")
	assert.NotContains(t, idx.held, uint64(5), "the deleted vector is not indexed")
	assert.Equal(t, 1, store.fullScans, "one full read")
	assert.Zero(t, store.pageScans, "no offset pages")
}

// Construction loads the system tenant's namespaces as the system tenant:
// the index is published by NewVectorService itself, before any search.
func TestRAGIndexPass_StartupLoadPublishesTheIndex(t *testing.T) {
	store := newFullScanStore(1200)
	svc, err := NewVectorService(store, newVecTestLogger(), WithVectorIndexFactory(passIndexFactory{}))
	require.NoError(t, err)
	vs := svc.(*vectorService)

	vs.indexMu.RLock()
	idx, ok := vs.indexes[vectorIndexKey("", "ns")]
	vs.indexMu.RUnlock()
	require.True(t, ok, "construction published the namespace's index")
	assert.Len(t, idx.(*countingIndex).inserts, 1200)
	assert.Equal(t, 1, store.fullScans)
	assert.Zero(t, store.pageScans)
}

// The offset-page loader of a storage without a full scan replaces a
// vector whose embedding changed between walks with the latest one.
func TestRAGIndexPass_PagedLoadReplacesAnOverwrittenEmbedding(t *testing.T) {
	store := &shuffledStore{}
	for id := uint64(1); id <= 10; id++ {
		store.add(id)
	}
	vs := newPassService(t, store)
	m := vs.storage.(*vecMockStorage)
	inner := m.scanNamespaceFn
	scans := 0
	m.scanNamespaceFn = func(ctx context.Context, ns string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		scans++
		page, err := inner(ctx, ns, opts)
		if scans > 1 {
			for _, v := range page {
				if v.ID == 3 {
					v.Embedding = []float32{42}
				}
			}
		}
		return page, err
	}
	idx := &embeddingIndex{held: map[uint64][]float32{}}

	_, err := vs.loadIndexVectors(context.Background(), "ns", idx)
	require.NoError(t, err)
	assert.Equal(t, []float32{42}, idx.held[3])
}
