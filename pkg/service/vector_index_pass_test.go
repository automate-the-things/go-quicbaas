// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// shuffledStore lists a namespace as go-qrdb does: every scan reads the
// vectors in a fresh random order and then cuts the offset page, so offset
// pages skip some vectors and repeat others. onScan runs before each scan.
type shuffledStore struct {
	mu     sync.Mutex
	ids    []uint64
	onScan func(scan int)
	scans  int
	failAt int // the scan that fails, 0 for none
}

func (s *shuffledStore) add(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, id)
}

func (s *shuffledStore) remove(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, have := range s.ids {
		if have == id {
			s.ids = append(s.ids[:i], s.ids[i+1:]...)
			return
		}
	}
}

func (s *shuffledStore) mock() *vecMockStorage {
	m := newVecMockStorage()
	m.getNamespaceInfoFn = func(context.Context, string) (*interfaces.VectorNamespaceInfo, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return &interfaces.VectorNamespaceInfo{Name: "ns", VectorCount: uint64(len(s.ids))}, nil
	}
	m.scanNamespaceFn = func(_ context.Context, _ string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
		s.mu.Lock()
		s.scans++
		scan := s.scans
		s.mu.Unlock()
		if s.onScan != nil {
			s.onScan(scan)
		}
		if s.failAt == scan {
			return nil, errors.New("scan failed")
		}
		s.mu.Lock()
		all := append([]uint64(nil), s.ids...)
		s.mu.Unlock()
		rand.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		if opts.Offset >= len(all) {
			return nil, nil
		}
		all = all[opts.Offset:]
		if len(all) > opts.Limit {
			all = all[:opts.Limit]
		}
		page := make([]*interfaces.VectorValue, 0, len(all))
		for _, id := range all {
			page = append(page, &interfaces.VectorValue{ID: id, Embedding: []float32{float32(id)}})
		}
		return page, nil
	}
	return m
}

// countingIndex records how many times each vector is inserted.
type countingIndex struct {
	interfaces.VectorIndex
	inserts map[uint64]int
	deleted []uint64
}

func (c *countingIndex) Insert(id uint64, _ []float32) error {
	c.inserts[id]++
	return nil
}

func (c *countingIndex) Delete(id uint64) error {
	c.deleted = append(c.deleted, id)
	return nil
}

func newPassService(t *testing.T, store *shuffledStore) *vectorService {
	t.Helper()
	svc, err := NewVectorService(store.mock(), newVecTestLogger())
	require.NoError(t, err)
	vs, ok := svc.(*vectorService)
	require.True(t, ok)
	return vs
}

// TestRAGIndexPass_EveryVectorOnceWithInsertsDuringThePass loads a namespace
// of three and a half pages whose listing order changes on every scan, while
// vectors are inserted during the load: every vector, the inserted ones too,
// reaches the index exactly once.
func TestRAGIndexPass_EveryVectorOnceWithInsertsDuringThePass(t *testing.T) {
	store := &shuffledStore{}
	const seeded = 3*indexPassPageSize + indexPassPageSize/2
	for id := uint64(1); id <= seeded; id++ {
		store.add(id)
	}
	next := uint64(seeded)
	store.onScan = func(scan int) {
		if scan <= 6 { // inserts during the first walks
			for range 7 {
				next++
				store.add(next)
			}
		}
	}
	vs := newPassService(t, store)
	idx := &countingIndex{inserts: map[uint64]int{}}

	loaded, err := vs.loadIndexVectors(context.Background(), "ns", idx)
	require.NoError(t, err)
	assert.Equal(t, int(next), loaded)
	require.Len(t, idx.inserts, int(next), "every stored vector is indexed")
	for id := uint64(1); id <= next; id++ {
		assert.Equal(t, 1, idx.inserts[id], "vector %d is indexed exactly once", id)
	}
}

// TestRAGIndexPass_FailingPassKeepsThePublishedIndex fails a rebuild's load
// midway: the namespace keeps the index it had, not the partial one.
func TestRAGIndexPass_FailingPassKeepsThePublishedIndex(t *testing.T) {
	store := &shuffledStore{failAt: 3}
	for id := uint64(1); id <= 3*indexPassPageSize; id++ {
		store.add(id)
	}
	vs := newPassService(t, store)
	old := &countingIndex{inserts: map[uint64]int{}}
	vs.indexes[vectorIndexKey("", "ns")] = old

	_, err := vs.loadIndexVectors(context.Background(), "ns", &countingIndex{inserts: map[uint64]int{}})
	require.Error(t, err)

	store.failAt = store.scans + 2 // the rebuild's load fails on its second page
	vs.indexFactory = passIndexFactory{}
	vs.rebuildJobs["job"] = &RebuildJobState{InProgress: true}
	require.Error(t, vs.performIndexRebuild(context.Background(), "job", "ns", nil))
	assert.Same(t, old, vs.indexes[vectorIndexKey("", "ns")], "a failed pass publishes nothing")
}

// TestRAGIndexPass_UnverifiedCoverageIsRefused: a namespace whose unordered
// offset pages keep omitting a live vector (here ID 11 is never listed) lists
// fewer IDs than its stored count on every walk. The load cannot tell that
// from an over-reported count, so it fails with IndexPassIncompleteError
// rather than reporting success with a partial index searches would miss
// the vector from.
func TestRAGIndexPass_UnverifiedCoverageIsRefused(t *testing.T) {
	store := &shuffledStore{}
	for id := uint64(1); id <= 10; id++ {
		store.add(id)
	}
	vs := newPassService(t, store)
	inner := vs.storage.(*vecMockStorage).getNamespaceInfoFn
	vs.storage.(*vecMockStorage).getNamespaceInfoFn = func(ctx context.Context, ns string) (*interfaces.VectorNamespaceInfo, error) {
		info, err := inner(ctx, ns)
		info.VectorCount++ // vector 11 is live but the pages never list it
		return info, err
	}
	idx := &countingIndex{inserts: map[uint64]int{}}

	_, err := vs.loadIndexVectors(context.Background(), "ns", idx)
	var incomplete *IndexPassIncompleteError
	require.ErrorAs(t, err, &incomplete)
	assert.Equal(t, "ns", incomplete.Namespace)
	assert.Equal(t, 10, incomplete.Loaded)
	assert.Equal(t, uint64(11), incomplete.Stored)
	assert.Equal(t, indexPassMaxRounds, incomplete.Walks)
}

// TestRAGIndexPass_IncompleteLoadIsRefused gives up, with a typed error, on a
// namespace that gains a vector during every walk, so no walk is quiet.
func TestRAGIndexPass_IncompleteLoadIsRefused(t *testing.T) {
	store := &shuffledStore{}
	for id := uint64(1); id <= 10; id++ {
		store.add(id)
	}
	next := uint64(10)
	store.onScan = func(int) {
		next++
		store.add(next)
	}
	vs := newPassService(t, store)

	_, err := vs.loadIndexVectors(context.Background(), "ns", &countingIndex{inserts: map[uint64]int{}})
	var incomplete *IndexPassIncompleteError
	require.ErrorAs(t, err, &incomplete)
	assert.Equal(t, indexPassMaxRounds, incomplete.Walks)
	assert.Equal(t, "ns", incomplete.Namespace)
}

// A store whose count stays the same while its IDs change (10 deleted, 11
// added between walks) must not end the load on the count alone: the index
// holds the stored set, 11 inserted and stale 10 deleted.
func TestRAGIndexPass_CountMatchWithDifferentIDsLoadsTheStoredSet(t *testing.T) {
	store := &shuffledStore{}
	for id := uint64(1); id <= 10; id++ {
		store.add(id)
	}
	store.onScan = func(scan int) {
		if scan == 2 {
			store.remove(10)
			store.add(11)
		}
	}
	vs := newPassService(t, store)
	idx := &countingIndex{inserts: map[uint64]int{}}

	loaded, err := vs.loadIndexVectors(context.Background(), "ns", idx)
	require.NoError(t, err)
	assert.Equal(t, 10, loaded)
	assert.Equal(t, 1, idx.inserts[11], "the vector added between walks is indexed")
	assert.Equal(t, []uint64{10}, idx.deleted, "the vector deleted between walks leaves the index")
}

// passIndexFactory builds counting indexes.
type passIndexFactory struct{}

func (passIndexFactory) CreateIndex(*interfaces.VectorIndexConfig) (interfaces.VectorIndex, error) {
	return &countingIndex{inserts: map[uint64]int{}}, nil
}
