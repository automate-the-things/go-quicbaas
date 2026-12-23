//go:build vector && qrdb_vector

package server

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// qrdbRAGTestIngestDoc ingests text as docID in namespace "docs", one chunk
// per paragraph.
func qrdbRAGTestIngestDoc(t *testing.T, svc qrdbservice.RAGServicer, docID, text string) {
	t.Helper()
	_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  docID,
		Text:        text,
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.NoError(t, err)
}

// qrdbRAGTestStoredKeys returns the stored KV keys outside the node's own
// write journal.
func qrdbRAGTestStoredKeys(kv *fakeRAGKV) []string {
	var out []string
	for _, k := range qrdbRAGTestKeys(kv, "") {
		if !strings.HasPrefix(k, "ragwrites:") {
			out = append(out, k)
		}
	}
	return out
}

// The delete removes what go-qrdb's Ingestor wrote, whatever its key layout:
// after doc-1 is deleted the stores hold exactly what an ingest of doc-2
// alone leaves, compared without naming a go-qrdb key.
func TestQRDBRAG_DeleteLeavesNothingTheIngestWrote(t *testing.T) {
	const three = "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph."
	const other = "Other orchards paragraph."
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, svc, "doc-1", three)
	qrdbRAGTestIngestDoc(t, svc, "doc-2", other)

	del, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 3, del.ChunksRemoved)

	want, wantVec, wantKV := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, want, "doc-2", other)
	assert.ElementsMatch(t, qrdbRAGTestKeys(wantKV, ""), qrdbRAGTestKeys(kv, ""), "only doc-2's keys and journal remain")
	assert.ElementsMatch(t, qrdbRAGTestVectorIDs(wantVec), qrdbRAGTestVectorIDs(vec), "only doc-2's vectors remain")
	assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGJournalPrefix("docs", "doc-1")), "doc-1's journal is gone")

	_, err = svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	var nf *qrdbservice.RAGDocumentNotFoundError
	require.ErrorAs(t, err, &nf, "a deleted document is not found")
}

// A shrinking re-ingest leaves exactly what a fresh ingest of the shorter
// text leaves, compared without naming a go-qrdb key.
func TestQRDBRAG_ShrunkDocumentMatchesAFreshIngest(t *testing.T) {
	const three = "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph."
	const one = "New orchards paragraph."
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, svc, "doc-1", three)
	qrdbRAGTestIngestDoc(t, svc, "doc-1", one)

	fresh, freshVec, freshKV := qrdbRAGTestStores()
	qrdbRAGTestIngestDoc(t, fresh, "doc-1", one)
	assert.ElementsMatch(t, qrdbRAGTestStoredKeys(freshKV), qrdbRAGTestStoredKeys(kv))
	assert.ElementsMatch(t, qrdbRAGTestVectorIDs(freshVec), qrdbRAGTestVectorIDs(vec))
	assert.Len(t, qrdbRAGTestKeys(kv, qrdbRAGJournalPrefix("docs", "doc-1")), len(qrdbRAGTestKeys(freshKV, qrdbRAGJournalPrefix("docs", "doc-1"))),
		"the journal records only what the last ingest wrote")
}


// An ingest stopped after a chunk's vector is written but before its chunk
// key leaves nothing behind: the shorter retry ends with exactly what a
// fresh ingest of the retry's text leaves, the stopped chunk's vector gone.
func TestQRDBRAG_InterruptedIngestLeavesNoOrphanVector(t *testing.T) {
	const three = "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph."
	const one = "New orchards paragraph."
	// stopped runs an ingest that stops right after the second chunk's
	// vector is stored, before its chunk key is written.
	stopped := func(t *testing.T) (qrdbservice.RAGServicer, *fakeRAGVectors, *fakeRAGKV) {
		t.Helper()
		svc, vec, kv := qrdbRAGTestStores()
		vec.failAfterUpsertOnce = map[uint64]error{qrdbRAGChunkVectorID("docs", "doc-1", 1): errors.New("node stopped")}
		_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
			DocumentID:  "doc-1",
			Text:        three,
			Namespace:   "docs",
			ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
		})
		require.Error(t, err, "the ingest stops after the second chunk's vector")
		require.Contains(t, qrdbRAGTestVectorIDs(vec), qrdbRAGChunkVectorID("docs", "doc-1", 1), "the second chunk's vector was written")
		require.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 1)), "the second chunk's key was not written")
		return svc, vec, kv
	}

	t.Run("shorter retry", func(t *testing.T) {
		svc, vec, kv := stopped(t)
		qrdbRAGTestIngestDoc(t, svc, "doc-1", one)

		fresh, freshVec, freshKV := qrdbRAGTestStores()
		qrdbRAGTestIngestDoc(t, fresh, "doc-1", one)
		assert.ElementsMatch(t, qrdbRAGTestVectorIDs(freshVec), qrdbRAGTestVectorIDs(vec), "no vector of the stopped ingest remains")
		assert.ElementsMatch(t, qrdbRAGTestStoredKeys(freshKV), qrdbRAGTestStoredKeys(kv))
	})

	t.Run("delete", func(t *testing.T) {
		svc, vec, kv := stopped(t)
		_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
		require.NoError(t, err)
		assert.Empty(t, qrdbRAGTestVectorIDs(vec), "no vector of the stopped ingest remains")
		assert.Empty(t, qrdbRAGTestKeys(kv, "rag"), "no key of the stopped ingest remains")
	})
}
