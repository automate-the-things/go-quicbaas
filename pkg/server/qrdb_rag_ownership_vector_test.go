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

//go:build vector && qrdb_vector

package server

import (
	"context"
	"strconv"
	"testing"

	qrdbrag "github.com/jeremyhahn/go-qrdb/pkg/rag"
	"github.com/jeremyhahn/go-qrdb/pkg/rag/chunker"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// qrdbRAGTestPoisonJournal writes journal entries for doc-1 that name doc-2's
// chunk key and vector and an unrelated key, as a tenant can through the KV
// service.
func qrdbRAGTestPoisonJournal(t *testing.T, kv *fakeRAGKV) {
	t.Helper()
	ctx := context.Background()
	prefix := qrdbRAGJournalPrefix("docs", "doc-1")
	require.NoError(t, kv.Put(ctx, "tenant:settings", []byte("keep")))
	for _, e := range []string{
		qrdbRAGJournalKV + qrdbRAGChunkKey("docs", "doc-2", 0),
		qrdbRAGJournalKV + qrdbRAGDocMetaKey("docs", "doc-2"),
		qrdbRAGJournalKV + "tenant:settings",
		qrdbRAGJournalVector + strconv.FormatUint(qrdbRAGChunkVectorID("docs", "doc-2", 0), 10),
	} {
		require.NoError(t, kv.Put(ctx, prefix+e, []byte("1")))
	}
}

func qrdbRAGTestAssertDoc2Intact(t *testing.T, vec *fakeRAGVectors, kv *fakeRAGKV) {
	t.Helper()
	keys := qrdbRAGTestKeys(kv, "")
	assert.Contains(t, keys, qrdbRAGChunkKey("docs", "doc-2", 0))
	assert.Contains(t, keys, qrdbRAGDocMetaKey("docs", "doc-2"))
	assert.Contains(t, keys, "tenant:settings")
	assert.Contains(t, qrdbRAGTestVectorIDs(vec), qrdbRAGChunkVectorID("docs", "doc-2", 0))
}

// A journal entry naming another document's key or vector, or an unrelated
// key, removes nothing on delete.
func TestQRDBRAG_DeleteIgnoresForeignJournalEntries(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, svc, "doc-1", "Old apples paragraph.\n\nOld rivers paragraph.")
	qrdbRAGTestIngestDoc(t, svc, "doc-2", "Other orchards paragraph.")
	qrdbRAGTestPoisonJournal(t, kv)

	del, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 2, del.ChunksRemoved)
	qrdbRAGTestAssertDoc2Intact(t, vec, kv)
	assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGDocKeyPrefix("docs", "doc-1")), "doc-1 is gone")
	assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGJournalPrefix("docs", "doc-1")), "doc-1's journal is gone")
}

// A shrinking re-ingest removes only the document's own stale chunks, not
// what a foreign journal entry names.
func TestQRDBRAG_ShrinkingReingestIgnoresForeignJournalEntries(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, svc, "doc-1", "Old apples paragraph.\n\nOld rivers paragraph.")
	qrdbRAGTestIngestDoc(t, svc, "doc-2", "Other orchards paragraph.")
	qrdbRAGTestPoisonJournal(t, kv)

	qrdbRAGTestIngestDoc(t, svc, "doc-1", "New orchards paragraph.")
	qrdbRAGTestAssertDoc2Intact(t, vec, kv)
	assert.NotContains(t, qrdbRAGTestKeys(kv, ""), qrdbRAGChunkKey("docs", "doc-1", 1), "doc-1's stale chunk is gone")
}

// qrdbRAGTestSeedUnwrapped ingests text as docID through go-qrdb's own
// Ingestor, which writes no QuicBaaS journal.
func qrdbRAGTestSeedUnwrapped(t *testing.T, vec *fakeRAGVectors, kv *fakeRAGKV, docID, text string) {
	t.Helper()
	_, err := qrdbrag.NewIngestor(&fakeRAGEmbedder{}, vec, kv, 0).Ingest(context.Background(), &qrdbrag.IngestRequest{
		Document:    &qrdbrag.Document{ID: docID, Text: text},
		Namespace:   "docs",
		ChunkConfig: &chunker.Config{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.NoError(t, err)
	require.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGJournalPrefix("docs", docID)))
}

// A document go-qrdb's own ingestor wrote is deleted through the wrapper:
// its chunks, metadata and vectors all go.
func TestQRDBRAG_DeleteRemovesDocumentSeededByGoQRDBIngestor(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	qrdbRAGTestSeedUnwrapped(t, vec, kv, "doc-1", "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph.")
	svc := qrdbRAGTestNode(vec, kv)

	del, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 3, del.ChunksRemoved)
	assert.Empty(t, qrdbRAGTestKeys(kv, ""), "no key of doc-1 remains")
	assert.Empty(t, qrdbRAGTestVectorIDs(vec), "no vector of doc-1 remains")
}

// A shorter re-ingest through the wrapper of a document go-qrdb's own
// ingestor wrote leaves what a fresh ingest of the shorter text leaves.
func TestQRDBRAG_ShrinkingReingestOfGoQRDBSeededDocument(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	qrdbRAGTestSeedUnwrapped(t, vec, kv, "doc-1", "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph.")
	svc := qrdbRAGTestNode(vec, kv)
	qrdbRAGTestIngestDoc(t, svc, "doc-1", "New orchards paragraph.")

	fresh, freshVec, freshKV := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, fresh, "doc-1", "New orchards paragraph.")
	assert.ElementsMatch(t, qrdbRAGTestStoredKeys(freshKV), qrdbRAGTestStoredKeys(kv))
	assert.ElementsMatch(t, qrdbRAGTestVectorIDs(freshVec), qrdbRAGTestVectorIDs(vec))
}
