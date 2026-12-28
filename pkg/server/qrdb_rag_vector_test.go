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

//go:build vector && qrdb_vector

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbrag "github.com/jeremyhahn/go-qrdb/pkg/rag"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUnifiedModuleServerOptions_ComposesQRDBRAG checks that the node
// composes go-qrdb's RAG service over its go-qrdb embedding service, once.
func TestUnifiedModuleServerOptions_ComposesQRDBRAG(t *testing.T) {
	srv := newModuleHostTestServer(t)

	first, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	require.NotNil(t, srv.GetQRDBEmbeddingServicer())
	svc := srv.GetQRDBRAGServicer()
	require.NotNil(t, svc)

	second, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	assert.Same(t, svc, srv.GetQRDBRAGServicer())
	assert.Equal(t, len(first), len(second))
}

// TestQRDBRAG_NilWithoutEmbedding checks that no go-qrdb RAG service is
// composed without a go-qrdb embedding service.
func TestQRDBRAG_NilWithoutEmbedding(t *testing.T) {
	srv := &Server{}
	assert.Nil(t, srv.qrdbRAGServerOptions())
	assert.Nil(t, srv.GetQRDBRAGServicer())
}

// TestQRDBRAG_UnboundRefuses checks that the composed service refuses a
// query before the go-qrdb server binds its registry, rather than panicking.
func TestQRDBRAG_UnboundRefuses(t *testing.T) {
	srv := newModuleHostTestServer(t)
	_, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	svc := srv.GetQRDBRAGServicer()
	require.NotNil(t, svc)

	require.NotPanics(t, func() {
		_, err = svc.Query(context.Background(), &qrdbservice.RAGQueryRequest{Query: "q", Namespace: "docs"})
	})
	assert.Error(t, err)
}

// TestQRDBRAG_AdaptersRoundTrip drives go-qrdb's RAG service, built from the
// node's ingestor and retriever adapters, over in-memory pipeline stores: a
// document ingested with a chunk configuration comes back from a query, and
// the model, provider, top-k and filter reach the pipeline.
func TestQRDBRAG_AdaptersRoundTrip(t *testing.T) {
	emb := &fakeRAGEmbedder{}
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	svc := newQRDBRAGServiceOver(emb, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, qrdbRAGTestLeases(kv))
	ctx := context.Background()

	text := "The first paragraph is about apples and orchards.\n\nThe second paragraph is about rivers and boats."
	ing, err := svc.IngestDocument(ctx, &qrdbservice.IngestDocumentRequest{
		DocumentID: "doc-1",
		Text:       text,
		Namespace:  "docs",
		Model:      "m-1",
		Provider:   "p-1",
		Metadata:   map[string]string{"lang": "en"},
		ChunkConfig: &qrdbservice.ChunkConfig{
			Strategy:  "paragraph",
			ChunkSize: 60,
			MinSize:   1,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "doc-1", ing.DocumentID)
	assert.Equal(t, "docs", ing.Namespace)
	assert.Equal(t, 2, ing.ChunkCount, "the paragraph chunk configuration reaches the pipeline")
	assert.Len(t, vec.vecs, ing.ChunkCount, "the response reports the chunks the pipeline stored")

	resp, err := svc.Query(ctx, &qrdbservice.RAGQueryRequest{
		Query:     "apples",
		Namespace: "docs",
		TopK:      2,
		Model:     "m-2",
		Provider:  "p-2",
		Filter:    map[string]string{"lang": "en"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, resp.Results)
	var texts []string
	for _, r := range resp.Results {
		assert.Equal(t, "doc-1", r.DocumentID)
		texts = append(texts, r.ChunkText)
	}
	assert.Contains(t, strings.Join(texts, "\n"), "apples and orchards")

	emb.mu.Lock()
	assert.Contains(t, emb.calls, [2]string{"m-1", "p-1"}, "the ingest model and provider reach the embedder")
	assert.Contains(t, emb.calls, [2]string{"m-2", "p-2"}, "the query model and provider reach the embedder")
	emb.mu.Unlock()
	assert.Equal(t, 2, vec.lastK, "top-k reaches the vector search")
	assert.Equal(t, "en", vec.lastFilter["lang"], "the filter reaches the vector search")
}

// qrdbRAGTestStores builds the wrapped go-qrdb RAG service over fresh fakes.
func qrdbRAGTestStores() (qrdbservice.RAGServicer, *fakeRAGVectors, *fakeRAGKV) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	return qrdbRAGTestNode(vec, kv), vec, kv
}

// qrdbRAGTestNode is one node's RAG service over storage the nodes share:
// each call builds its own document locks, as each node does.
func qrdbRAGTestNode(vec *fakeRAGVectors, kv *fakeRAGKV) qrdbservice.RAGServicer {
	return newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, qrdbRAGTestLeases(kv))
}

// qrdbRAGTestLeases keeps the document leases in kv.
func qrdbRAGTestLeases(kv *fakeRAGKV) *qrdbRAGDocLeases {
	return &qrdbRAGDocLeases{kv: func(context.Context) (qrdbRAGLeaseKV, error) { return kv, nil }}
}

// qrdbRAGTestIngest ingests text as doc-1 in namespace docs, one chunk per
// paragraph.
func qrdbRAGTestIngest(t *testing.T, svc qrdbservice.RAGServicer, text string) *qrdbservice.IngestDocumentResponse {
	t.Helper()
	ing, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        text,
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.NoError(t, err)
	return ing
}

// qrdbRAGTestKeys lists the fake KV's keys under prefix.
func qrdbRAGTestKeys(kv *fakeRAGKV, prefix string) []string {
	kv.mu.Lock()
	defer kv.mu.Unlock()
	var keys []string
	for k := range kv.m {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys
}

// qrdbRAGTestVectorIDs lists the fake vector store's IDs.
func qrdbRAGTestVectorIDs(vec *fakeRAGVectors) []uint64 {
	vec.mu.Lock()
	defer vec.mu.Unlock()
	var ids []uint64
	for id := range vec.vecs {
		ids = append(ids, id)
	}
	return ids
}

const qrdbRAGTwoParagraphs = "The first paragraph is about apples and orchards.\n\nThe second paragraph is about rivers and boats."

// TestQRDBRAG_MirrorsMatchGoQRDBIngest pins the node's copies of go-qrdb's
// unexported chunk key, metadata key and vector ID formats to what go-qrdb's
// Ingestor writes; it fails if go-qrdb changes a format.
func TestQRDBRAG_MirrorsMatchGoQRDBIngest(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ing := qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)
	require.Equal(t, 2, ing.ChunkCount)

	assert.ElementsMatch(t,
		[]uint64{qrdbRAGChunkVectorID("docs", "doc-1", 0), qrdbRAGChunkVectorID("docs", "doc-1", 1)},
		qrdbRAGTestVectorIDs(vec))
	keys := qrdbRAGTestKeys(kv, "")
	assert.Contains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 0))
	assert.Contains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 1))
	assert.Contains(t, keys, qrdbRAGDocMetaKey("docs", "doc-1"))
}

// TestQRDBRAG_DeleteRemovesVectorsAndChunks pins that a delete removes the
// document's vectors as well as its chunk entries and metadata.
func TestQRDBRAG_DeleteRemovesVectorsAndChunks(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ctx := context.Background()
	qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)

	del, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, "doc-1", del.DocumentID)
	assert.Equal(t, 2, del.ChunksRemoved)
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
	assert.Empty(t, qrdbRAGTestKeys(kv, "rag:docs:doc-1:"))

	resp, err := svc.Query(ctx, &qrdbservice.RAGQueryRequest{Query: "apples", Namespace: "docs", TopK: 5})
	require.NoError(t, err)
	assert.Empty(t, resp.Results)
}

// TestQRDBRAG_DeleteSurfacesStorageFailure pins that a failed chunk delete
// is reported, leaves the document's metadata for a retry, and that the
// retry finishes the delete.
func TestQRDBRAG_DeleteSurfacesStorageFailure(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ctx := context.Background()
	qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)

	kv.mu.Lock()
	kv.failDelete = map[string]bool{qrdbRAGChunkKey("docs", "doc-1", 1): true}
	kv.mu.Unlock()
	_, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.Error(t, err)
	var delErr *qrdbservice.RAGDeleteError
	require.True(t, errors.As(err, &delErr), "got %T: %v", err, err)
	assert.Contains(t, qrdbRAGTestKeys(kv, ""), qrdbRAGDocMetaKey("docs", "doc-1"), "the metadata stays for a retry")

	kv.mu.Lock()
	kv.failDelete = nil
	kv.mu.Unlock()
	del, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 2, del.ChunksRemoved)
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
}

// TestQRDBRAG_DeleteUnknownDocumentIsNotFound pins the typed not-found error.
func TestQRDBRAG_DeleteUnknownDocumentIsNotFound(t *testing.T) {
	svc, _, _ := qrdbRAGTestStores()
	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "nope", Namespace: "docs"})
	var nf *qrdbservice.RAGDocumentNotFoundError
	require.True(t, errors.As(err, &nf), "got %T: %v", err, err)
	assert.Equal(t, "nope", nf.ID)
}

// A write journal read that fails is not a missing document: the delete
// reports a delete error, not "not found", and neither the delete nor a
// re-ingest touches the stored chunks while the journal is unreadable.
func TestQRDBRAG_JournalReadFailureIsNotAbsence(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ctx := context.Background()
	qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)
	keysBefore := qrdbRAGTestKeys(kv, "")
	idsBefore := qrdbRAGTestVectorIDs(vec)

	kv.mu.Lock()
	kv.failGet = map[string]error{qrdbRAGJournalPrefix("docs", "doc-1"): errors.New("fake kv: scan refused")}
	kv.mu.Unlock()

	_, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.Error(t, err)
	var delErr *qrdbservice.RAGDeleteError
	assert.True(t, errors.As(err, &delErr), "got %T: %v", err, err)
	var nf *qrdbservice.RAGDocumentNotFoundError
	assert.False(t, errors.As(err, &nf), "a read failure is not absence: %v", err)
	assert.ElementsMatch(t, keysBefore, qrdbRAGTestKeys(kv, ""), "the delete removed nothing")
	assert.ElementsMatch(t, idsBefore, qrdbRAGTestVectorIDs(vec), "the delete removed no vector")

	_, err = svc.IngestDocument(ctx, &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        "One paragraph only.",
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.Error(t, err, "an ingest over unreadable metadata stops")
	assert.ElementsMatch(t, keysBefore, qrdbRAGTestKeys(kv, ""), "the ingest wrote nothing")
	assert.ElementsMatch(t, idsBefore, qrdbRAGTestVectorIDs(vec), "the ingest wrote no vector")

	kv.mu.Lock()
	kv.failGet = nil
	kv.mu.Unlock()
	del, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 2, del.ChunksRemoved)
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
}

// go-qrdb's KV reports a missing key as *KeyNotFoundError: that is absence.
func TestQRDBRAG_KeyNotFoundIsAbsence(t *testing.T) {
	svc, _, kv := qrdbRAGTestStores()
	key := qrdbRAGDocMetaKey("docs", "nope")
	kv.mu.Lock()
	kv.failGet = map[string]error{key: &qrdbservice.KeyNotFoundError{Key: key}}
	kv.mu.Unlock()
	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "nope", Namespace: "docs"})
	var nf *qrdbservice.RAGDocumentNotFoundError
	require.True(t, errors.As(err, &nf), "got %T: %v", err, err)
	assert.Equal(t, "nope", nf.ID)
}

// TestQRDBRAG_ShrinkingReingestDropsStaleChunks pins that re-ingesting a
// document as fewer chunks removes the old ordinals, so a query no longer
// returns replaced text and a later delete leaves nothing behind.
func TestQRDBRAG_ShrinkingReingestDropsStaleChunks(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ctx := context.Background()
	ing := qrdbRAGTestIngest(t, svc, "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph.")
	require.Equal(t, 3, ing.ChunkCount)
	ing = qrdbRAGTestIngest(t, svc, "New orchards paragraph.")
	require.Equal(t, 1, ing.ChunkCount)

	assert.Equal(t, []uint64{qrdbRAGChunkVectorID("docs", "doc-1", 0)}, qrdbRAGTestVectorIDs(vec))
	keys := qrdbRAGTestKeys(kv, "")
	assert.NotContains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 1))
	assert.NotContains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 2))

	resp, err := svc.Query(ctx, &qrdbservice.RAGQueryRequest{Query: "paragraph", Namespace: "docs", TopK: 5})
	require.NoError(t, err)
	require.Len(t, resp.Results, 1)
	assert.Contains(t, resp.Results[0].ChunkText, "New orchards")

	_, err = svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
}

// qrdbRAGTestFailedShrink ingests three chunks of doc-1, then re-ingests one
// chunk while the stale-chunk cleanup's vector delete fails.
func qrdbRAGTestFailedShrink(t *testing.T, svc qrdbservice.RAGServicer, vec *fakeRAGVectors) {
	t.Helper()
	ing := qrdbRAGTestIngest(t, svc, "Old apples paragraph.\n\nOld rivers paragraph.\n\nOld mountains paragraph.")
	require.Equal(t, 3, ing.ChunkCount)
	vec.mu.Lock()
	vec.failDeleteOnce = errors.New("fake vectors: delete refused")
	vec.mu.Unlock()
	_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        "New orchards paragraph.",
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.Error(t, err, "the stale-chunk cleanup failed")
}

// A shrinking re-ingest whose cleanup failed is finished by its retry: the
// old ordinals past the new count are removed even though the new count is
// already published.
func TestQRDBRAG_FailedShrinkCleanupIsRetried(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	ctx := context.Background()
	qrdbRAGTestFailedShrink(t, svc, vec)

	ing := qrdbRAGTestIngest(t, svc, "New orchards paragraph.")
	require.Equal(t, 1, ing.ChunkCount)
	assert.Equal(t, []uint64{qrdbRAGChunkVectorID("docs", "doc-1", 0)}, qrdbRAGTestVectorIDs(vec))
	keys := qrdbRAGTestKeys(kv, "")
	assert.NotContains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 1))
	assert.NotContains(t, keys, qrdbRAGChunkKey("docs", "doc-1", 2))

	_, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
}

// A delete after a failed shrinking cleanup removes the stale ordinals too.
func TestQRDBRAG_DeleteAfterFailedShrinkRemovesStaleChunks(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestFailedShrink(t, svc, vec)

	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
}

// A delete that has read the chunk count cannot finish beside an ingest of
// the same document, so no ordinal outlives the metadata.
func TestQRDBRAG_DeleteAndIngestOfOneDocumentDoNotInterleave(t *testing.T) {
	// Two nodes over shared storage: the delete runs on one, the ingest on
	// the other, so only the cluster-wide lease can keep them apart.
	svc, vec, kv := qrdbRAGTestStores()
	other := qrdbRAGTestNode(vec, kv)
	ctx := context.Background()
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")

	metaKey := qrdbRAGDocMetaKey("docs", "doc-1")
	paused := make(chan struct{})
	resume := make(chan struct{})
	// Only the first read pauses; a sync.Once would also block the later
	// readers until the first returned, hiding the overlap.
	var fired atomic.Bool
	kv.mu.Lock()
	kv.getHook = func(key string) {
		if key != qrdbRAGJournalPrefix("docs", "doc-1") || !fired.CompareAndSwap(false, true) {
			return
		}
		close(paused)
		<-resume
	}
	kv.mu.Unlock()

	delDone := make(chan error, 1)
	go func() {
		_, err := svc.DeleteDocument(ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
		delDone <- err
	}()
	<-paused

	ingDone := make(chan error, 1)
	go func() {
		_, err := other.IngestDocument(ctx, &qrdbservice.IngestDocumentRequest{
			DocumentID:  "doc-1",
			Text:        "New apples paragraph.\n\nNew rivers paragraph.\n\nNew mountains paragraph.",
			Namespace:   "docs",
			ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
		})
		ingDone <- err
	}()

	var ingErr error
	ingFinished := false
	select {
	case ingErr = <-ingDone:
		ingFinished = true
	case <-time.After(200 * time.Millisecond):
	}
	close(resume)
	require.NoError(t, <-delDone)
	if !ingFinished {
		ingErr = <-ingDone
	}
	require.NoError(t, ingErr)

	count := 0
	kv.mu.Lock()
	if b, ok := kv.m[metaKey]; ok {
		var meta struct {
			ChunkCount int `json:"ChunkCount"`
		}
		require.NoError(t, json.Unmarshal(b, &meta))
		count = meta.ChunkCount
	}
	kv.mu.Unlock()

	var wantKeys []string
	var wantIDs []uint64
	for i := 0; i < count; i++ {
		wantKeys = append(wantKeys, qrdbRAGChunkKey("docs", "doc-1", i))
		wantIDs = append(wantIDs, qrdbRAGChunkVectorID("docs", "doc-1", i))
	}
	var chunkKeys []string
	for _, k := range qrdbRAGTestKeys(kv, "rag:docs:doc-1:") {
		if k != metaKey {
			chunkKeys = append(chunkKeys, k)
		}
	}
	assert.ElementsMatch(t, wantKeys, chunkKeys, "the chunk keys are exactly the listed count's ordinals (count %d)", count)
	assert.ElementsMatch(t, wantIDs, qrdbRAGTestVectorIDs(vec), "the vectors are exactly the listed count's ordinals (count %d)", count)
}

// TestQRDBRAG_WrapperIsBound pins that the node's RAG service still
// implements RAGRegistryBinder, which go-qrdb's server requires to bind it.
func TestQRDBRAG_WrapperIsBound(t *testing.T) {
	srv := newModuleHostTestServer(t)
	_, err := srv.unifiedModuleServerOptions(nil, false)
	require.NoError(t, err)
	svc := srv.GetQRDBRAGServicer()
	require.NotNil(t, svc)
	_, ok := svc.(qrdbservice.RAGRegistryBinder)
	assert.True(t, ok, "%T does not implement RAGRegistryBinder", svc)
}

// fakeRAGEmbedder embeds every text as a fixed 3-d vector and records the
// model and provider of each call.
type fakeRAGEmbedder struct {
	mu    sync.Mutex
	calls [][2]string
}

var _ qrdbrag.EmbedProvider = (*fakeRAGEmbedder)(nil)

func (f *fakeRAGEmbedder) embed(texts []string, model, provider string) [][]float32 {
	f.mu.Lock()
	f.calls = append(f.calls, [2]string{model, provider})
	f.mu.Unlock()
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0}
	}
	return out
}

func (f *fakeRAGEmbedder) Embed(_ context.Context, req *qrdbrag.EmbedRequest) (*qrdbrag.EmbedResponse, error) {
	return &qrdbrag.EmbedResponse{Embeddings: f.embed(req.Texts, req.Model, req.Provider)}, nil
}

func (f *fakeRAGEmbedder) BatchEmbed(_ context.Context, req *qrdbrag.BatchEmbedRequest) (*qrdbrag.BatchEmbedResponse, error) {
	return &qrdbrag.BatchEmbedResponse{Embeddings: f.embed(req.Texts, req.Model, req.Provider)}, nil
}

type fakeRAGVector struct {
	vec  []float32
	meta map[string]interface{}
}

// fakeRAGVectors is an in-memory vector store whose search returns every
// stored vector at distance 0 and records the last k and filter.
type fakeRAGVectors struct {
	mu         sync.Mutex
	vecs       map[uint64]fakeRAGVector
	lastK      int
	lastFilter map[string]interface{}
	// failDeleteOnce is returned by the next DeleteVectors, once.
	failDeleteOnce error
	// failAfterUpsertOnce is returned by the next UpsertVector of each ID,
	// once, after the vector is stored.
	failAfterUpsertOnce map[uint64]error
	// upsertHook, when set, runs at the start of each UpsertVector, outside
	// the lock.
	upsertHook func(ctx context.Context, id uint64)
}

var _ qrdbrag.VectorStore = (*fakeRAGVectors)(nil)

func (f *fakeRAGVectors) EnsureNamespace(context.Context, string, int, string) error { return nil }

// DeleteVectors implements qrdbRAGVectorDeleter; a missing ID is not an error.
func (f *fakeRAGVectors) DeleteVectors(_ context.Context, _ string, ids []uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.failDeleteOnce; err != nil {
		f.failDeleteOnce = nil
		return err
	}
	for _, id := range ids {
		delete(f.vecs, id)
	}
	return nil
}

// DeleteVector implements qrdbrag.VectorStore; a missing ID is not an error.
func (f *fakeRAGVectors) DeleteVector(ctx context.Context, namespace string, id uint64) error {
	return f.DeleteVectors(ctx, namespace, []uint64{id})
}

func (f *fakeRAGVectors) UpsertVector(ctx context.Context, req *qrdbrag.UpsertVecRequest) (*qrdbrag.UpsertVecResponse, error) {
	if f.upsertHook != nil {
		f.upsertHook(ctx, req.ID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vecs[req.ID] = fakeRAGVector{vec: req.Vector, meta: req.Metadata}
	if err, ok := f.failAfterUpsertOnce[req.ID]; ok {
		delete(f.failAfterUpsertOnce, req.ID)
		return nil, err
	}
	return &qrdbrag.UpsertVecResponse{Success: true}, nil
}

func (f *fakeRAGVectors) SearchSimilar(_ context.Context, req *qrdbrag.SearchVecRequest) (*qrdbrag.SearchVecResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastK = req.K
	f.lastFilter = req.MetadataFilter
	resp := &qrdbrag.SearchVecResponse{}
	for id, v := range f.vecs {
		resp.Results = append(resp.Results, &qrdbrag.VecSearchResult{ID: id, Metadata: v.meta})
	}
	return resp, nil
}

// fakeRAGKV is an in-memory KV store.
type fakeRAGKV struct {
	mu sync.Mutex
	m  map[string][]byte
	// failDelete makes Delete fail for these keys.
	failDelete map[string]bool
	// failPutOnce makes the next Put of each key fail with its error.
	failPutOnce map[string]error
	// failGet makes Get return this error for these keys.
	failGet map[string]error
	// getHook is called by Get after the value is read, outside the lock,
	// so a test can pause a caller that holds a value it has just read.
	getHook func(key string)
	// getCtxHook is getHook with the caller's context.
	getCtxHook func(ctx context.Context, key string)
	// casErr, when it returns an error for a key, makes CompareAndSwap
	// fail with it and change nothing.
	casErr func(key string) error
	// casBlock, when set, makes CompareAndSwap of a lease key wait for it
	// to close or for the caller's context to end.
	casBlock chan struct{}
	// cadBlock, when set, makes CompareAndDelete of a lease key wait for it
	// to close or for the caller's context to end.
	cadBlock chan struct{}
}

var _ qrdbrag.KVStore = (*fakeRAGKV)(nil)

func (f *fakeRAGKV) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := f.get(key)
	f.mu.Lock()
	hook, ctxHook := f.getHook, f.getCtxHook
	f.mu.Unlock()
	if hook != nil {
		hook(key)
	}
	if ctxHook != nil {
		ctxHook(ctx, key)
	}
	return v, err
}

func (f *fakeRAGKV) get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.failGet[key]; ok {
		return nil, err
	}
	v, ok := f.m[key]
	if !ok {
		return nil, nil
	}
	return v, nil
}

func (f *fakeRAGKV) Put(_ context.Context, key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.failPutOnce[key]; ok {
		delete(f.failPutOnce, key)
		return err
	}
	f.m[key] = append([]byte(nil), value...)
	return nil
}

func (f *fakeRAGKV) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDelete[key] {
		return errors.New("fake kv: delete refused")
	}
	delete(f.m, key)
	return nil
}

// Scan is a read of its prefix: failGet keyed by the prefix fails it, and
// getHook and getCtxHook are called with the prefix after the read.
func (f *fakeRAGKV) Scan(ctx context.Context, prefix string) (map[string][]byte, error) {
	f.mu.Lock()
	out := map[string][]byte{}
	err, failed := f.failGet[prefix]
	if !failed {
		for k, v := range f.m {
			if strings.HasPrefix(k, prefix) {
				out[k] = v
			}
		}
	}
	hook, ctxHook := f.getHook, f.getCtxHook
	f.mu.Unlock()
	if hook != nil {
		hook(prefix)
	}
	if ctxHook != nil {
		ctxHook(ctx, prefix)
	}
	if failed {
		return nil, err
	}
	return out, nil
}

func (f *fakeRAGKV) PutIfAbsent(_ context.Context, key string, value []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.m[key]; ok {
		return false, nil
	}
	f.m[key] = append([]byte(nil), value...)
	return true, nil
}

func (f *fakeRAGKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	f.mu.Lock()
	casErr, block := f.casErr, f.casBlock
	f.mu.Unlock()
	if casErr != nil {
		if err := casErr(key); err != nil {
			return false, err
		}
	}
	if block != nil && strings.HasPrefix(key, "raglease:") {
		select {
		case <-block:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if cur, ok := f.m[key]; !ok || !bytes.Equal(cur, expected) {
		return false, nil
	}
	f.m[key] = append([]byte(nil), next...)
	return true, nil
}

func (f *fakeRAGKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	f.mu.Lock()
	block := f.cadBlock
	f.mu.Unlock()
	if block != nil && strings.HasPrefix(key, "raglease:") {
		select {
		case <-block:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if cur, ok := f.m[key]; !ok || !bytes.Equal(cur, expected) {
		return false, nil
	}
	delete(f.m, key)
	return true, nil
}

// qrdbRAGTestLeaseRecord writes a lease on docs/doc-1 held by someone else.
func qrdbRAGTestLeaseRecord(t *testing.T, kv *fakeRAGKV, expires time.Time) {
	t.Helper()
	b, err := json.Marshal(qrdbRAGLeaseRecord{Holder: "other-node", Expires: expires.UnixNano()})
	require.NoError(t, err)
	kv.mu.Lock()
	kv.m[qrdbRAGLeaseKey("docs", "doc-1")] = b
	kv.mu.Unlock()
}

// An expired lease left by a node that died mid-mutation is taken over:
// the delete goes ahead, and the lease is gone afterwards.
func TestQRDBRAG_ExpiredLeaseIsTakenOver(t *testing.T) {
	svc, _, kv := qrdbRAGTestStores()
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")
	qrdbRAGTestLeaseRecord(t, kv, time.Now().Add(-time.Second))

	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Empty(t, qrdbRAGTestKeys(kv, "rag"), "the document and its lease are gone")
}

// A lease another node holds keeps the document's mutations out; past the
// wait they fail as busy and write nothing.
func TestQRDBRAG_BusyDocumentTimesOut(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	leases := qrdbRAGTestLeases(kv)
	leases.wait = 50 * time.Millisecond
	svc := newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, leases)
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")
	before := qrdbRAGTestKeys(kv, "rag:")
	qrdbRAGTestLeaseRecord(t, kv, time.Now().Add(time.Hour))

	var busy *qrdbRAGDocBusyError
	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.ErrorAs(t, err, &busy)
	_, err = svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{DocumentID: "doc-1", Text: "New text.", Namespace: "docs"})
	require.ErrorAs(t, err, &busy)
	assert.ElementsMatch(t, before, qrdbRAGTestKeys(kv, "rag:"), "nothing was written or removed")
	assert.Len(t, qrdbRAGTestVectorIDs(vec), 1)
}

// A mutation whose lease another node takes over has its context cancelled
// and fails, even if its remaining writes went through.
func TestQRDBRAG_LostLeaseCancelsTheMutation(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	leases := qrdbRAGTestLeases(kv)
	leases.ttl = 30 * time.Millisecond
	svc := newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, leases)
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")

	var fired atomic.Bool
	var cause atomic.Value
	kv.mu.Lock()
	kv.getCtxHook = func(ctx context.Context, key string) {
		if key != qrdbRAGJournalPrefix("docs", "doc-1") || !fired.CompareAndSwap(false, true) {
			return
		}
		qrdbRAGTestLeaseRecord(t, kv, time.Now().Add(time.Hour))
		select {
		case <-ctx.Done():
			cause.Store(context.Cause(ctx))
		case <-time.After(5 * time.Second):
		}
	}
	kv.mu.Unlock()

	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.ErrorIs(t, err, errQRDBRAGLeaseLost)
	got, _ := cause.Load().(error)
	assert.ErrorIs(t, got, errQRDBRAGLeaseLost, "the mutation's context was cancelled when the renewal was refused")
	b, _ := kv.get(qrdbRAGLeaseKey("docs", "doc-1"))
	assert.Contains(t, string(b), "other-node", "the release leaves the new holder's lease alone")
}

// qrdbRAGShortLeaseNode is qrdbRAGTestNode with a 30ms lease TTL.
func qrdbRAGShortLeaseNode(vec *fakeRAGVectors, kv *fakeRAGKV) qrdbservice.RAGServicer {
	leases := qrdbRAGTestLeases(kv)
	leases.ttl = 30 * time.Millisecond
	return newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, leases)
}

// qrdbRAGTestHoldOnMeta pauses the first read of doc-1's write journal until
// its context ends (5s cap) and records the context's cause.
func qrdbRAGTestHoldOnMeta(kv *fakeRAGKV, cause *atomic.Value) {
	var fired atomic.Bool
	kv.mu.Lock()
	kv.getCtxHook = func(ctx context.Context, key string) {
		if key != qrdbRAGJournalPrefix("docs", "doc-1") || !fired.CompareAndSwap(false, true) {
			return
		}
		select {
		case <-ctx.Done():
			if c := context.Cause(ctx); c != nil {
				cause.Store(c)
			}
		case <-time.After(5 * time.Second):
		}
	}
	kv.mu.Unlock()
}

// A lease renewal that fails cancels the mutation before its lease can
// expire, and the mutation writes nothing after that.
func TestQRDBRAG_RenewalErrorCancelsTheMutation(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	svc := qrdbRAGShortLeaseNode(vec, kv)
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")

	leaseKey := qrdbRAGLeaseKey("docs", "doc-1")
	kv.mu.Lock()
	kv.casErr = func(key string) error {
		if key == leaseKey {
			return errors.New("store unavailable")
		}
		return nil
	}
	kv.mu.Unlock()
	var cause atomic.Value
	qrdbRAGTestHoldOnMeta(kv, &cause)

	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.ErrorIs(t, err, errQRDBRAGLeaseLost)
	got, _ := cause.Load().(error)
	assert.ErrorIs(t, got, errQRDBRAGLeaseLost, "a failed renewal cancels the mutation's context")
	meta, _ := kv.get(qrdbRAGDocMetaKey("docs", "doc-1"))
	assert.NotNil(t, meta, "the delete wrote nothing once its lease was lost")
}

// A lease renewal that never returns cancels the mutation too: each renewal
// is bounded, and the mutation stops at its lease's last confirmed expiry.
func TestQRDBRAG_HungRenewalCancelsTheMutation(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	svc := qrdbRAGShortLeaseNode(vec, kv)
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	kv.mu.Lock()
	kv.casBlock = block
	kv.mu.Unlock()
	var cause atomic.Value
	qrdbRAGTestHoldOnMeta(kv, &cause)

	errc := make(chan error, 1)
	go func() {
		_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
		errc <- err
	}()
	select {
	case err := <-errc:
		require.ErrorIs(t, err, errQRDBRAGLeaseLost)
	case <-time.After(2 * time.Second):
		t.Fatal("the delete did not stop within 2s of a renewal that never returns")
	}
	meta, _ := kv.get(qrdbRAGDocMetaKey("docs", "doc-1"))
	assert.NotNil(t, meta, "the delete wrote nothing once its lease was lost")
}

// A lease release whose delete never finishes does not hold the document:
// the delete returns, the node's document lock is free, and the next
// mutation takes the unreleased lease over once it has expired.
func TestQRDBRAG_HungReleaseDoesNotHoldTheDocument(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	svc := qrdbRAGShortLeaseNode(vec, kv)
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	kv.mu.Lock()
	kv.cadBlock = block
	kv.mu.Unlock()

	delc := make(chan error, 1)
	go func() {
		_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
		delc <- err
	}()
	select {
	case <-delc:
	case <-time.After(2 * time.Second):
		t.Fatal("the delete did not return within 2s of a release that never finishes")
	}

	ingc := make(chan error, 1)
	go func() {
		_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
			DocumentID:  "doc-1",
			Text:        "New pears paragraph.",
			Namespace:   "docs",
			ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
		})
		ingc <- err
	}()
	select {
	case err := <-ingc:
		require.NoError(t, err, "the next mutation takes the unreleased lease over once expired")
	case <-time.After(2 * time.Second):
		t.Fatal("the ingest did not return within 2s after the delete")
	}
}

// A node whose renewals failed past its lease's TTL writes nothing once
// another node has taken the expired lease over: the document is exactly what
// the new holder wrote.
func TestQRDBRAG_ExpiredLeaseTakeoverDoesNotInterleave(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	nodeA := qrdbRAGShortLeaseNode(vec, kv)
	nodeB := qrdbRAGShortLeaseNode(vec, kv)
	qrdbRAGTestIngest(t, nodeA, "Old apples paragraph.")

	var failRenewals atomic.Bool
	failRenewals.Store(true)
	paused := make(chan struct{})
	resume := make(chan struct{})
	metaKey := qrdbRAGDocMetaKey("docs", "doc-1")
	var fired atomic.Bool
	kv.mu.Lock()
	kv.casErr = func(key string) error {
		if failRenewals.Load() && strings.HasPrefix(key, "raglease:") {
			return errors.New("store unavailable")
		}
		return nil
	}
	kv.getCtxHook = func(ctx context.Context, key string) {
		if key != qrdbRAGJournalPrefix("docs", "doc-1") || !fired.CompareAndSwap(false, true) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		close(paused)
		select {
		case <-resume:
		case <-time.After(5 * time.Second):
		}
	}
	kv.mu.Unlock()

	errA := make(chan error, 1)
	go func() {
		_, err := nodeA.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
		errA <- err
	}()
	select {
	case <-paused:
	case <-time.After(6 * time.Second):
		t.Fatal("node A's delete never reached the meta read")
	}
	time.Sleep(50 * time.Millisecond) // past node A's lease TTL
	failRenewals.Store(false)

	qrdbRAGTestIngest(t, nodeB, "New pears paragraph.")
	snapshot := func() map[string]string {
		out := map[string]string{}
		for _, k := range qrdbRAGTestKeys(kv, "rag:") {
			v, _ := kv.get(k)
			out[k] = string(v)
		}
		return out
	}
	wantKeys := snapshot()
	wantVectors := qrdbRAGTestVectorIDs(vec)
	require.Contains(t, wantKeys, metaKey)
	require.NotEmpty(t, wantVectors)

	close(resume)
	select {
	case err := <-errA:
		require.ErrorIs(t, err, errQRDBRAGLeaseLost)
	case <-time.After(5 * time.Second):
		t.Fatal("node A's delete did not return")
	}
	assert.Equal(t, wantKeys, snapshot(), "doc-1's keys are the ones node B's ingest wrote")
	assert.ElementsMatch(t, wantVectors, qrdbRAGTestVectorIDs(vec), "doc-1's vectors are the ones node B's ingest wrote")
}

// A waiter on a held document lock leaves the queue when its context ends,
// and the entry goes once the holder unlocks.
func TestQRDBRAG_DocLockWaiterHonoursCancel(t *testing.T) {
	locks := &qrdbRAGDocLocks{}
	ctx := tenant.WithDatabase(tenant.WithTenantID(context.Background(), "t-a"), "db1")
	unlock, err := locks.lock(ctx, "docs", "doc-1")
	require.NoError(t, err)

	waitCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	second, err := locks.lock(waitCtx, "docs", "doc-1")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, second)
	assert.Less(t, time.Since(start), time.Second)

	unlock()
	locks.mu.Lock()
	n := len(locks.m)
	locks.mu.Unlock()
	assert.Zero(t, n, "the lock map keeps no entry once the holder unlocks")
}

// The document lock is per tenant and database: holding tenant A's lock on a
// document does not block tenant B's, or another database's, on the same name.
func TestQRDBRAG_DocLockIsPerScope(t *testing.T) {
	locks := &qrdbRAGDocLocks{}
	base := context.Background()
	ctxA := tenant.WithDatabase(tenant.WithTenantID(base, "t-a"), "db1")
	ctxB := tenant.WithDatabase(tenant.WithTenantID(base, "t-b"), "db1")
	ctxA2 := tenant.WithDatabase(tenant.WithTenantID(base, "t-a"), "db2")
	unlockA, err := locks.lock(ctxA, "docs", "doc-1")
	require.NoError(t, err)
	defer unlockA()

	for name, ctx := range map[string]context.Context{"tenant": ctxB, "database": ctxA2} {
		waitCtx, cancel := context.WithTimeout(ctx, time.Second)
		unlock, err := locks.lock(waitCtx, "docs", "doc-1")
		cancel()
		require.NoError(t, err, "another %s's lock on the same document must not wait", name)
		unlock()
	}

	// The same scope still waits.
	waitCtx, cancel := context.WithTimeout(ctxA, 50*time.Millisecond)
	defer cancel()
	_, err = locks.lock(waitCtx, "docs", "doc-1")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// qrdbRAGTestFailMetaOnce makes the next write of doc-1's published count
// fail, as if the node stopped after go-qrdb wrote the chunks.
func qrdbRAGTestFailMetaOnce(kv *fakeRAGKV) {
	kv.mu.Lock()
	kv.failPutOnce = map[string]error{qrdbRAGDocMetaKey("docs", "doc-1"): errors.New("fake kv: node stopped")}
	kv.mu.Unlock()
}

// A first ingest that stops after go-qrdb wrote its chunks but before the
// count was published is still deletable, chunk keys and vectors included.
func TestQRDBRAG_InterruptedFirstIngestIsDeletable(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestFailMetaOnce(kv)
	_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        qrdbRAGTwoParagraphs,
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.Error(t, err)
	require.NotEmpty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 0)), "the chunks were written")
	require.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGDocMetaKey("docs", "doc-1")), "the count was not published")

	resp, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Positive(t, resp.ChunksRemoved)
	assert.Empty(t, qrdbRAGTestKeys(kv, "rag"))
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))

	_, err = svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	var nf *qrdbservice.RAGDocumentNotFoundError
	require.ErrorAs(t, err, &nf, "with neither metadata nor marker the document is not found")
}

// TestQRDBRAG_VectorWithoutChunkKeyIsRemoved: go-qrdb writes chunk i's vector
// before its chunk key, so an ingest interrupted at chunk key 1 leaves vector 1
// with no chunk key. Delete and the retry re-ingest must both remove it.
func TestQRDBRAG_VectorWithoutChunkKeyIsRemoved(t *testing.T) {
	interrupt := func(t *testing.T) (*fakeRAGVectors, *fakeRAGKV, func(text string) error, func() error) {
		t.Helper()
		svc, vec, kv := qrdbRAGTestStores()
		ingest := func(text string) error {
			_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
				DocumentID:  "doc-1",
				Text:        text,
				Namespace:   "docs",
				ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
			})
			return err
		}
		del := func() error {
			_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
			return err
		}
		kv.mu.Lock()
		kv.failPutOnce = map[string]error{qrdbRAGChunkKey("docs", "doc-1", 1): errors.New("fake kv: node stopped")}
		kv.mu.Unlock()
		require.Error(t, ingest(qrdbRAGTwoParagraphs))
		require.NotEmpty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 0)), "chunk key 0 was written")
		require.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 1)), "chunk key 1 was not written")
		require.Len(t, qrdbRAGTestVectorIDs(vec), 2, "vector 1 was written before its chunk key")
		return vec, kv, ingest, del
	}

	t.Run("delete", func(t *testing.T) {
		vec, kv, _, del := interrupt(t)
		require.NoError(t, del())
		assert.Empty(t, qrdbRAGTestKeys(kv, "rag"))
		assert.Empty(t, qrdbRAGTestVectorIDs(vec))
	})

	t.Run("retry re-ingest", func(t *testing.T) {
		vec, kv, ingest, _ := interrupt(t)
		require.NoError(t, ingest("The first paragraph is about apples and orchards."))
		require.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 1)))
		assert.Len(t, qrdbRAGTestVectorIDs(vec), 1, "only the retry's one chunk keeps a vector")
	})
}

// A growing re-ingest that stops before publishing its count leaves ordinals
// past the old count; a shorter retry removes them all.
func TestQRDBRAG_InterruptedGrowingReingestRetryShrinks(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngest(t, svc, "Old apples paragraph.")
	qrdbRAGTestFailMetaOnce(kv)
	_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        "Grown apples paragraph.\n\nGrown rivers paragraph.\n\nGrown mountains paragraph.",
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.Error(t, err)
	require.Len(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 2)), 1, "the third ordinal was written")

	ing := qrdbRAGTestIngest(t, svc, "Retried orchards paragraph.")
	require.Equal(t, 1, ing.ChunkCount)
	assert.Equal(t, []string{qrdbRAGChunkKey("docs", "doc-1", 0)}, qrdbRAGTestKeys(kv, "rag:docs:doc-1:0"))
	assert.Len(t, qrdbRAGTestKeys(kv, "rag:docs:doc-1:1"), 0)
	assert.Len(t, qrdbRAGTestKeys(kv, "rag:docs:doc-1:2"), 0)
	assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGJournalPrefix("docs", "doc-1")+qrdbRAGJournalKV+"rag:docs:doc-1:1"), "the stale entry left the journal")
	assert.Len(t, qrdbRAGTestVectorIDs(vec), 1)
}

// qrdbRAGScopeKey names one (tenant, database) scope of the isolation test.
type qrdbRAGScopeKey struct{ tenant, db string }

// qrdbRAGScopedRegistry resolves each (tenant, database) to its own fake KV
// and vector store, so a scope dropped anywhere shows up as cross-talk.
type qrdbRAGScopedRegistry struct {
	qrdbservice.Registry
	mu  sync.Mutex
	kvs map[qrdbRAGScopeKey]*fakeRAGKV
	vec map[qrdbRAGScopeKey]*qrdbRAGScopedVectors
}

func (r *qrdbRAGScopedRegistry) stores(tenantID, db string) (*fakeRAGKV, *qrdbRAGScopedVectors) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := qrdbRAGScopeKey{tenantID, db}
	if r.kvs[k] == nil {
		r.kvs[k] = &fakeRAGKV{m: map[string][]byte{}}
		r.vec[k] = &qrdbRAGScopedVectors{ns: map[string]uint32{}, vecs: map[string]map[uint64]*qrdbservice.VectorData{}}
	}
	return r.kvs[k], r.vec[k]
}

func (r *qrdbRAGScopedRegistry) KVService(tenantID, db string) (qrdbservice.KVServicer, error) {
	kv, _ := r.stores(tenantID, db)
	return qrdbRAGScopedKV{kv: kv}, nil
}

func (r *qrdbRAGScopedRegistry) VectorService(tenantID, db string) (qrdbservice.VectorServicer, error) {
	_, vec := r.stores(tenantID, db)
	return vec, nil
}

// qrdbRAGScopedKV is one scope's KV servicer over a fakeRAGKV.
type qrdbRAGScopedKV struct {
	qrdbservice.KVServicer
	kv *fakeRAGKV
}

func (s qrdbRAGScopedKV) Get(ctx context.Context, key string) ([]byte, error) {
	return s.kv.Get(ctx, key)
}

func (s qrdbRAGScopedKV) Put(ctx context.Context, key string, value []byte) error {
	return s.kv.Put(ctx, key, value)
}

func (s qrdbRAGScopedKV) Delete(ctx context.Context, key string) error {
	return s.kv.Delete(ctx, key)
}

func (s qrdbRAGScopedKV) Scan(ctx context.Context, prefix string) (map[string][]byte, error) {
	return s.kv.Scan(ctx, prefix)
}

func (s qrdbRAGScopedKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.kv.PutIfAbsent(ctx, key, value)
}

func (s qrdbRAGScopedKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return s.kv.CompareAndSwap(ctx, key, expected, next)
}

func (s qrdbRAGScopedKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return s.kv.CompareAndDelete(ctx, key, expected)
}

// qrdbRAGScopedVectors is one scope's vector service: the methods the RAG
// pipeline calls, over an in-memory map.
type qrdbRAGScopedVectors struct {
	qrdbservice.VectorService
	mu   sync.Mutex
	ns   map[string]uint32
	vecs map[string]map[uint64]*qrdbservice.VectorData
}

func (v *qrdbRAGScopedVectors) ids(namespace string) []uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	var ids []uint64
	for id := range v.vecs[namespace] {
		ids = append(ids, id)
	}
	return ids
}

func (v *qrdbRAGScopedVectors) CreateNamespace(_ context.Context, req *qrdbservice.CreateNamespaceRequest) (*qrdbservice.CreateNamespaceResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ns[req.Namespace] = req.Dimension
	if v.vecs[req.Namespace] == nil {
		v.vecs[req.Namespace] = map[uint64]*qrdbservice.VectorData{}
	}
	return &qrdbservice.CreateNamespaceResponse{}, nil
}

func (v *qrdbRAGScopedVectors) GetNamespaceInfo(_ context.Context, req *qrdbservice.GetNamespaceInfoRequest) (*qrdbservice.GetNamespaceInfoResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	dim, ok := v.ns[req.Namespace]
	if !ok {
		return nil, &qrdbservice.NamespaceNotFoundError{Namespace: req.Namespace}
	}
	return &qrdbservice.GetNamespaceInfoResponse{Namespace: req.Namespace, Dimension: dim, VectorCount: uint64(len(v.vecs[req.Namespace]))}, nil
}

func (v *qrdbRAGScopedVectors) put(namespace string, d *qrdbservice.VectorData) error {
	if _, ok := v.ns[namespace]; !ok {
		return &qrdbservice.NamespaceNotFoundError{Namespace: namespace}
	}
	v.vecs[namespace][d.ID] = d
	return nil
}

func (v *qrdbRAGScopedVectors) UpsertVector(_ context.Context, req *qrdbservice.UpsertVectorRequest) (*qrdbservice.UpsertVectorResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.put(req.Namespace, &qrdbservice.VectorData{ID: req.ID, Vector: req.Vector, Metadata: req.Metadata}); err != nil {
		return nil, err
	}
	return &qrdbservice.UpsertVectorResponse{ID: req.ID, Success: true}, nil
}

func (v *qrdbRAGScopedVectors) BatchUpsert(_ context.Context, req *qrdbservice.BatchUpsertRequest) (*qrdbservice.BatchUpsertResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	resp := &qrdbservice.BatchUpsertResponse{Success: true}
	for _, d := range req.Vectors {
		if err := v.put(req.Namespace, d); err != nil {
			return nil, err
		}
		resp.IDs = append(resp.IDs, d.ID)
		resp.InsertedCount++
	}
	return resp, nil
}

func (v *qrdbRAGScopedVectors) SearchSimilar(_ context.Context, req *qrdbservice.SearchSimilarRequest) (*qrdbservice.SearchSimilarResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.ns[req.Namespace]; !ok {
		return nil, &qrdbservice.NamespaceNotFoundError{Namespace: req.Namespace}
	}
	resp := &qrdbservice.SearchSimilarResponse{}
	for id, d := range v.vecs[req.Namespace] {
		resp.Results = append(resp.Results, &qrdbservice.VectorSearchResult{ID: id, Score: 1, Vector: d.Vector, Metadata: d.Metadata, Rank: len(resp.Results)})
	}
	return resp, nil
}

func (v *qrdbRAGScopedVectors) DeleteVector(_ context.Context, req *qrdbservice.DeleteVectorRequest) (*qrdbservice.DeleteVectorResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.vecs[req.Namespace], req.ID)
	return &qrdbservice.DeleteVectorResponse{}, nil
}

func (v *qrdbRAGScopedVectors) BatchDeleteVectors(_ context.Context, req *qrdbservice.BatchDeleteVectorsRequest) (*qrdbservice.BatchDeleteVectorsResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range req.IDs {
		delete(v.vecs[req.Namespace], id)
	}
	return &qrdbservice.BatchDeleteVectorsResponse{DeletedCount: len(req.IDs), Success: true}, nil
}

// Ingest, re-ingest, query and delete of one document name in one (tenant,
// database) scope read and change only that scope's stores, through the
// production binding.
func TestQRDBRAG_ScopesAreIsolated(t *testing.T) {
	reg := &qrdbRAGScopedRegistry{kvs: map[qrdbRAGScopeKey]*fakeRAGKV{}, vec: map[qrdbRAGScopeKey]*qrdbRAGScopedVectors{}}
	svc := newQRDBRAGService(&fakeRAGEmbedder{}, qrdbservice.NewRAGBinding(), false)
	binder, ok := svc.(qrdbservice.RAGRegistryBinder)
	require.True(t, ok, "the node's RAG service binds no registry")
	binder.BindRegistry(reg)
	defer func() { _ = svc.Close() }()

	base := context.Background()
	scopes := []struct {
		name string
		key  qrdbRAGScopeKey
		ctx  context.Context
		text string
	}{
		{"t-a/db1", qrdbRAGScopeKey{"t-a", "db1"}, tenant.WithDatabase(tenant.WithTenantID(base, "t-a"), "db1"),
			"Alpha apples paragraph.\n\nAlpha rivers paragraph.\n\nAlpha mountains paragraph."},
		{"t-b/db1", qrdbRAGScopeKey{"t-b", "db1"}, tenant.WithDatabase(tenant.WithTenantID(base, "t-b"), "db1"),
			"Bravo apples paragraph.\n\nBravo rivers paragraph."},
		{"t-a/db2", qrdbRAGScopeKey{"t-a", "db2"}, tenant.WithDatabase(tenant.WithTenantID(base, "t-a"), "db2"),
			"Charlie apples paragraph.\n\nCharlie rivers paragraph."},
	}
	marks := map[string]string{"t-a/db1": "Alpha", "t-b/db1": "Bravo", "t-a/db2": "Charlie"}
	ingest := func(ctx context.Context, text string) *qrdbservice.IngestDocumentResponse {
		t.Helper()
		ing, err := svc.IngestDocument(ctx, &qrdbservice.IngestDocumentRequest{
			DocumentID:  "doc-1",
			Text:        text,
			Namespace:   "docs",
			ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
		})
		require.NoError(t, err)
		return ing
	}
	query := func(ctx context.Context) []string {
		t.Helper()
		resp, err := svc.Query(ctx, &qrdbservice.RAGQueryRequest{Query: "apples rivers", Namespace: "docs", TopK: 10})
		require.NoError(t, err)
		var texts []string
		for _, r := range resp.Results {
			texts = append(texts, r.ChunkText)
		}
		return texts
	}
	onlyOwn := func(name string, texts []string) {
		t.Helper()
		require.NotEmpty(t, texts, "%s finds its own document", name)
		for _, txt := range texts {
			assert.Contains(t, txt, marks[name], "%s returned another scope's chunk", name)
		}
	}
	chunkKeys := func(k qrdbRAGScopeKey) []string {
		kv, _ := reg.stores(k.tenant, k.db)
		var keys []string
		for _, key := range qrdbRAGTestKeys(kv, "rag:docs:doc-1:") {
			if rest := strings.TrimPrefix(key, "rag:docs:doc-1:"); strings.Trim(rest, "0123456789") == "" {
				keys = append(keys, key)
			}
		}
		return keys
	}
	vectorCount := func(k qrdbRAGScopeKey) int {
		_, vec := reg.stores(k.tenant, k.db)
		return len(vec.ids("docs"))
	}

	counts := map[string]int{}
	for _, s := range scopes {
		counts[s.name] = ingest(s.ctx, s.text).ChunkCount
		require.Positive(t, counts[s.name])
	}
	for _, s := range scopes {
		onlyOwn(s.name, query(s.ctx))
		assert.Len(t, chunkKeys(s.key), counts[s.name], "%s chunk keys", s.name)
		assert.Equal(t, counts[s.name], vectorCount(s.key), "%s vectors", s.name)
	}

	// A shorter re-ingest in t-a/db1 leaves the other scopes as they were.
	shrunk := ingest(scopes[0].ctx, "Alpha orchards paragraph.")
	require.Equal(t, 1, shrunk.ChunkCount)
	assert.Len(t, chunkKeys(scopes[0].key), 1)
	assert.Equal(t, 1, vectorCount(scopes[0].key))
	onlyOwn(scopes[0].name, query(scopes[0].ctx))
	for _, s := range scopes[1:] {
		assert.Len(t, chunkKeys(s.key), counts[s.name], "%s chunk keys after t-a/db1 re-ingest", s.name)
		assert.Equal(t, counts[s.name], vectorCount(s.key), "%s vectors after t-a/db1 re-ingest", s.name)
		onlyOwn(s.name, query(s.ctx))
	}

	// Deleting t-a/db1's document leaves the same name elsewhere searchable.
	del, err := svc.DeleteDocument(scopes[0].ctx, &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Equal(t, 1, del.ChunksRemoved)
	assert.Empty(t, chunkKeys(scopes[0].key))
	assert.Zero(t, vectorCount(scopes[0].key))
	for _, s := range scopes[1:] {
		kv, _ := reg.stores(s.key.tenant, s.key.db)
		assert.Len(t, chunkKeys(s.key), counts[s.name], "%s chunk keys after t-a/db1 delete", s.name)
		assert.NotEmpty(t, qrdbRAGTestKeys(kv, qrdbRAGDocMetaKey("docs", "doc-1")), "%s metadata after t-a/db1 delete", s.name)
		assert.Equal(t, counts[s.name], vectorCount(s.key), "%s vectors after t-a/db1 delete", s.name)
		onlyOwn(s.name, query(s.ctx))
	}
}

// TestQRDBRAG_StalledWriterIsFencedAfterTakeover: a holder that stalls inside
// the ingest while another node takes its lease over writes nothing more.
func TestQRDBRAG_StalledWriterIsFencedAfterTakeover(t *testing.T) {
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	leases := qrdbRAGTestLeases(kv)
	leases.ttl = time.Hour
	svc := newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, leases)

	var fired atomic.Bool
	vec.upsertHook = func(context.Context, uint64) {
		if fired.CompareAndSwap(false, true) {
			qrdbRAGTestLeaseRecord(t, kv, time.Now().Add(time.Hour))
		}
	}
	_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
		DocumentID:  "doc-1",
		Text:        qrdbRAGTwoParagraphs + "\n\nThe third paragraph is about mountains and snow.",
		Namespace:   "docs",
		ChunkConfig: &qrdbservice.ChunkConfig{Strategy: "paragraph", ChunkSize: 60, MinSize: 1},
	})
	require.True(t, fired.Load(), "the stall hook ran")
	require.ErrorIs(t, err, errQRDBRAGLeaseLost)
	for _, key := range []string{
		qrdbRAGChunkKey("docs", "doc-1", 0),
		qrdbRAGChunkKey("docs", "doc-1", 1),
		qrdbRAGChunkKey("docs", "doc-1", 2),
		qrdbRAGDocMetaKey("docs", "doc-1"),
	} {
		assert.Empty(t, qrdbRAGTestKeys(kv, key), "%s was not written after the takeover", key)
	}
	assert.LessOrEqual(t, len(qrdbRAGTestVectorIDs(vec)), 1, "at most the vector written before the takeover is stored")
	b, _ := kv.get(qrdbRAGLeaseKey("docs", "doc-1"))
	assert.Contains(t, string(b), "other-node", "the new holder's lease is untouched")
}

// TestQRDBRAG_FenceRefusesOwnExpiringLease: a holder whose own lease is
// about to expire is refused before it writes.
func TestQRDBRAG_FenceRefusesOwnExpiringLease(t *testing.T) {
	kv := &fakeRAGKV{m: map[string][]byte{}}
	leases := qrdbRAGTestLeases(kv)
	leases.ttl = time.Hour
	var clock atomic.Int64
	start := time.Now()
	clock.Store(start.UnixNano())
	leases.now = func() time.Time { return time.Unix(0, clock.Load()) }

	opCtx, release, err := leases.acquire(context.Background(), "docs", "doc-1")
	require.NoError(t, err)
	defer release()
	require.NoError(t, qrdbRAGFence(opCtx), "a fresh lease passes the fence")

	clock.Store(start.Add(time.Hour - time.Hour/10 + time.Second).UnixNano())
	require.ErrorIs(t, qrdbRAGFence(opCtx), errQRDBRAGLeaseLost)
	fenced := qrdbRAGFencedKV{kv}
	key := qrdbRAGChunkKey("docs", "doc-1", 0)
	require.ErrorIs(t, fenced.Put(opCtx, key, []byte("x")), errQRDBRAGLeaseLost)
	assert.Empty(t, qrdbRAGTestKeys(kv, key), "the fenced Put wrote nothing")
}

// TestQRDBRAG_NoLeaseStoreHasNoFence: with no shared storage there is no
// lease and no fence, and the service ingests and deletes as before.
func TestQRDBRAG_NoLeaseStoreHasNoFence(t *testing.T) {
	require.NoError(t, qrdbRAGFence(context.Background()))
	vec := &fakeRAGVectors{vecs: map[uint64]fakeRAGVector{}}
	kv := &fakeRAGKV{m: map[string][]byte{}}
	svc := newQRDBRAGServiceOver(&fakeRAGEmbedder{}, vec, kv, qrdbservice.NewScopedRAGStore(qrdbservice.NewRAGBinding()), vec, nil)
	qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)
	assert.NotEmpty(t, qrdbRAGTestKeys(kv, "rag:docs:doc-1:"))
	assert.NotEmpty(t, qrdbRAGTestVectorIDs(vec))
	_, err := svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: "doc-1", Namespace: "docs"})
	require.NoError(t, err)
	assert.Empty(t, qrdbRAGTestKeys(kv, ""))
	assert.Empty(t, qrdbRAGTestVectorIDs(vec))
}

// TestQRDBRAG_ColonInIDsIsRefused: a colon in a namespace or document ID
// would make two documents share keys, so both entry points refuse it.
func TestQRDBRAG_ColonInIDsIsRefused(t *testing.T) {
	for _, tc := range []struct{ namespace, docID string }{
		{"a:b", "c"},
		{"docs", "c:d"},
	} {
		svc, vec, kv := qrdbRAGTestStores()
		_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
			DocumentID: tc.docID,
			Text:       qrdbRAGTwoParagraphs,
			Namespace:  tc.namespace,
		})
		var invalid *qrdbRAGInvalidIDError
		require.ErrorAs(t, err, &invalid, "ingest %q/%q", tc.namespace, tc.docID)
		assert.Empty(t, qrdbRAGTestKeys(kv, ""), "ingest %q/%q wrote no key", tc.namespace, tc.docID)
		assert.Empty(t, qrdbRAGTestVectorIDs(vec), "ingest %q/%q wrote no vector", tc.namespace, tc.docID)

		_, err = svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: tc.docID, Namespace: tc.namespace})
		var del *qrdbservice.RAGDeleteError
		require.ErrorAs(t, err, &del, "delete %q/%q", tc.namespace, tc.docID)
		require.ErrorAs(t, del.Cause, &invalid, "delete %q/%q", tc.namespace, tc.docID)
	}
}

// TestQRDBRAG_RemoveChunksKeepsTheDocumentRecord: go-qrdb v0.58.7's delete
// calls RemoveChunks first and removes the document record itself, so
// RemoveChunks removes every chunk key and vector but leaves the record, and
// a second call (the retry) finds nothing more to remove.
func TestQRDBRAG_RemoveChunksKeepsTheDocumentRecord(t *testing.T) {
	svc, vec, kv := qrdbRAGTestStores()
	qrdbRAGTestIngest(t, svc, qrdbRAGTwoParagraphs)
	require.NotEmpty(t, qrdbRAGTestVectorIDs(vec))
	ing := &qrdbRAGIngestor{kv: kv, vectors: vec, locks: &qrdbRAGDocLocks{}}

	for range 2 {
		require.NoError(t, ing.RemoveChunks(context.Background(), "docs", "doc-1"))
		assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 0)))
		assert.Empty(t, qrdbRAGTestKeys(kv, qrdbRAGChunkKey("docs", "doc-1", 1)))
		assert.Empty(t, qrdbRAGTestVectorIDs(vec))
		assert.NotEmpty(t, qrdbRAGTestKeys(kv, qrdbRAGDocMetaKey("docs", "doc-1")), "the document record stays")
	}
	var invalid *qrdbRAGInvalidIDError
	require.ErrorAs(t, ing.RemoveChunks(context.Background(), "docs", "a:b"), &invalid)
}
