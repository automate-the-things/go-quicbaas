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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQRDBRAG_LeaseTakeoverFencesTheExpiredHolder: holder A's lease expires
// and holder B takes it over; A's later writes are refused with a typed
// error carrying the lost lease's document, and B's writes are accepted.
func TestQRDBRAG_LeaseTakeoverFencesTheExpiredHolder(t *testing.T) {
	kv := &fakeRAGKV{m: map[string][]byte{}}
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	var clock atomic.Int64
	start := time.Now()
	clock.Store(start.UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()) }
	nodeA, nodeB := qrdbRAGTestLeases(kv), qrdbRAGTestLeases(kv)
	for _, l := range []*qrdbRAGDocLeases{nodeA, nodeB} {
		l.ttl = time.Hour
		l.now = now
	}

	ctxA, releaseA, err := nodeA.acquire(context.Background(), "docs", "doc-1")
	require.NoError(t, err)
	defer releaseA()
	require.NoError(t, qrdbRAGFence(ctxA), "A holds a fresh lease")

	// A stalls past its expiry; B takes the expired lease over.
	clock.Store(start.Add(time.Hour + time.Second).UnixNano())
	ctxB, releaseB, err := nodeB.acquire(context.Background(), "docs", "doc-1")
	require.NoError(t, err)
	defer releaseB()

	fencedKV := qrdbRAGFencedKV{kv}
	fencedVec := qrdbRAGFencedVectorDeleter{vec}
	keyA := qrdbRAGChunkKey("docs", "doc-1", 0)
	keyB := qrdbRAGChunkKey("docs", "doc-1", 1)

	for name, write := range map[string]func() error{
		"put":           func() error { return fencedKV.Put(ctxA, keyA, []byte("a")) },
		"delete":        func() error { return fencedKV.Delete(ctxA, keyA) },
		"vector delete": func() error { return fencedVec.DeleteVectors(ctxA, "docs", []uint64{1}) },
	} {
		err := write()
		var lost *qrdbRAGLeaseLostError
		require.True(t, errors.As(err, &lost), "A's %s is refused with a typed error, got %v", name, err)
		assert.Equal(t, "docs", lost.Namespace)
		assert.Equal(t, "doc-1", lost.DocID)
		assert.ErrorIs(t, err, errQRDBRAGLeaseLost)
	}
	assert.Empty(t, qrdbRAGTestKeys(kv, keyA), "A's refused Put wrote nothing")

	require.NoError(t, fencedKV.Put(ctxB, keyB, []byte("b")), "B holds the lease: its write is accepted")
	got, err := kv.get(keyB)
	require.NoError(t, err)
	assert.Equal(t, []byte("b"), got)
}
