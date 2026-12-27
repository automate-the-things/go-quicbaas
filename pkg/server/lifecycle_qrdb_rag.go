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
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	qrdbrag "github.com/jeremyhahn/go-qrdb/pkg/rag"
	"github.com/jeremyhahn/go-qrdb/pkg/rag/chunker"
	qrdbserver "github.com/jeremyhahn/go-qrdb/pkg/server"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdksrv "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// qrdbRAGMaxDocSize is the largest document go-qrdb's RAG ingestor accepts;
// 0 is unlimited, go-qrdb's own default.
const qrdbRAGMaxDocSize = 0

// qrdbRAGServerOptions composes go-qrdb's RAG service into the node's server
// options, over the node's go-qrdb embedding service. The pipeline resolves
// its vector and KV stores through a RAGBinding the go-qrdb server binds to
// the node's per-(tenant, database) registry at start, so every document a
// caller ingests or queries is in the caller's own database. The service is
// created once. It returns nil when no go-qrdb embedding service is composed,
// so it must run after qrdbEmbeddingServerOptions.
func (s *Server) qrdbRAGServerOptions() []qrdbsdksrv.ServerOption {
	if s.qrdbEmbeddingSvc == nil {
		return nil
	}
	if s.qrdbRAGSvc == nil {
		s.qrdbRAGSvc = newQRDBRAGService(qrdbservice.NewEmbedProviderAdapter(s.qrdbEmbeddingSvc), qrdbservice.NewRAGBinding(), s.isClusterMode())
	}
	return []qrdbsdksrv.ServerOption{qrdbserver.WithRAG(s.qrdbRAGSvc)}
}

// qrdbRAGRegisterOptions registers go-qrdb's RAG service on the broker's
// gRPC servers (the Unix socket among them). Those servers register before
// the node builds its RAG servicer, so the proxy resolves it per call.
func (s *Server) qrdbRAGRegisterOptions() []qrdbsdksrv.GRPCRegisterOption {
	return []qrdbsdksrv.GRPCRegisterOption{qrdbgrpc.WithRegisterRAGService(&qrdbRAGServicerProxy{resolve: s.GetQRDBRAGServicer})}
}

// qrdbRAGServicerProxy forwards each RAG call to the node's servicer as it
// is at call time, and answers that the RAG service is not configured
// while the node has none.
type qrdbRAGServicerProxy struct {
	resolve func() qrdbservice.RAGServicer
}

func (p *qrdbRAGServicerProxy) servicer() (qrdbservice.RAGServicer, error) {
	if p.resolve != nil {
		if svc := p.resolve(); svc != nil {
			return svc, nil
		}
	}
	return nil, &qrdbgrpc.ServiceNotConfiguredError{Service: "rag"}
}

func (p *qrdbRAGServicerProxy) IngestDocument(ctx context.Context, req *qrdbservice.IngestDocumentRequest) (*qrdbservice.IngestDocumentResponse, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.IngestDocument(ctx, req)
}

func (p *qrdbRAGServicerProxy) Query(ctx context.Context, req *qrdbservice.RAGQueryRequest) (*qrdbservice.RAGQueryResponse, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.Query(ctx, req)
}

func (p *qrdbRAGServicerProxy) DeleteDocument(ctx context.Context, req *qrdbservice.DeleteRAGDocumentRequest) (*qrdbservice.DeleteRAGDocumentResponse, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.DeleteDocument(ctx, req)
}

func (p *qrdbRAGServicerProxy) ListDocuments(ctx context.Context, req *qrdbservice.ListRAGDocumentsRequest) (*qrdbservice.ListRAGDocumentsResponse, error) {
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.ListDocuments(ctx, req)
}

// Close is a no-op: the proxy owns nothing, and the node closes its own
// servicer.
func (p *qrdbRAGServicerProxy) Close() error { return nil }

// newQRDBRAGService builds go-qrdb's RAG service over emb, with its vector
// and KV stores scoped through binding.
// newQRDBRAGService builds the node's go-qrdb RAG service. A clustered node
// refuses document ingest and delete (qrdbRAGClusteredMutationError) and
// keeps query and list: see qrdbRAGService.clustered.
func newQRDBRAGService(emb qrdbrag.EmbedProvider, binding *qrdbservice.RAGBinding, clustered bool) qrdbservice.RAGServicer {
	vec := qrdbservice.NewScopedVectorStoreAdapter(binding)
	store := qrdbservice.NewScopedRAGStore(binding)
	// The lease serializes a document's delete and ingest across every
	// service sharing the tenant's storage; the node lock only spares this
	// node's callers the round trips.
	leases := &qrdbRAGDocLeases{kv: qrdbRAGBindingLeaseKV(binding)}
	svc := newQRDBRAGServiceOver(emb, vec, store, store, qrdbRAGScopedVectorDeleter{binding: binding}, leases)
	svc.clustered = clustered
	return svc
}

// newQRDBRAGServiceOver builds go-qrdb's RAG service from its pipeline
// stores; store is the service's document store, kv the pipeline's, and
// vectors removes the pipeline's chunk vectors. The result wraps go-qrdb's
// service with a complete delete, and its ingestor removes the chunks a
// shrinking re-ingest leaves behind.
func newQRDBRAGServiceOver(emb qrdbrag.EmbedProvider, vec qrdbrag.VectorStore, kv qrdbrag.KVStore, store *qrdbservice.ScopedRAGStore, vectors qrdbRAGVectorDeleter, leases *qrdbRAGDocLeases) *qrdbRAGService {
	locks := &qrdbRAGDocLocks{}
	// The mutations write through the fenced stores, which re-read the
	// document lease before each write; with no lease store the fence passes.
	fencedVec := vec
	fencedKV := kv
	var fencedVectors = vectors
	if vec != nil {
		fencedVec = qrdbRAGFencedVectors{vec}
	}
	if kv != nil {
		fencedKV = qrdbRAGFencedKV{kv}
	}
	if vectors != nil {
		fencedVectors = qrdbRAGFencedVectorDeleter{vectors}
	}
	return &qrdbRAGService{
		RAGServicer: qrdbservice.NewRAGService(
			&qrdbRAGIngestor{in: qrdbrag.NewIngestor(emb, fencedVec, fencedKV, qrdbRAGMaxDocSize), kv: fencedKV, vectors: fencedVectors, locks: locks, leases: leases},
			&qrdbRAGRetriever{r: qrdbrag.NewRetriever(emb, vec, kv)},
			store,
		),
		kv:      fencedKV,
		vectors: fencedVectors,
		locks:   locks,
		leases:  leases,
	}
}

// go-qrdb's Ingestor writes a document's chunk entries, metadata and chunk
// vectors through the node's fenced stores, so the node records each key and
// vector ID as go-qrdb writes it, in a write journal of its own. The journal
// lives in the tenant's database, which the KV service also exposes, so it is
// only a hint: a delete or a shrinking re-ingest removes a journaled key or
// vector only when it is one of the document's own (go-qrdb's layout below),
// and it also removes what is stored under the document's own key prefix, so a
// document go-qrdb's own ingestor wrote, which has no journal, is removed too.

// qrdbRAGJournalPrefix is the node's own key prefix (not a go-qrdb key) under
// which a document's write journal is kept: one entry per KV key ("k:" and
// the key) and per vector ID ("v:" and the decimal ID) go-qrdb wrote for the
// document. The prefix is outside go-qrdb's "rag:" keyspace, so go-qrdb never
// lists or retrieves an entry. IDs with a colon are refused, so one
// document's prefix never covers another's.
func qrdbRAGJournalPrefix(namespace, docID string) string {
	return "ragwrites:" + namespace + ":" + docID + ":"
}

// go-qrdb v0.30.1-alpha keeps its document layout unexported (rag.chunkKVKey,
// rag.docMetaKVKey, rag.chunkVectorID). The node uses it to check that a
// target it removes belongs to the document, and to find a document's stored
// chunks; TestQRDBRAG_KeyFormatsMatchGoQRDBIngestorExactly pins it to what
// go-qrdb's Ingestor writes.

// qrdbRAGDocKeyPrefix prefixes every KV key go-qrdb writes for a document.
// IDs with a colon are refused, so one document's prefix never covers
// another's.
func qrdbRAGDocKeyPrefix(namespace, docID string) string {
	return "rag:" + namespace + ":" + docID + ":"
}

// qrdbRAGChunkKey is go-qrdb's rag.chunkKVKey: the KV key of chunk i.
func qrdbRAGChunkKey(namespace, docID string, i int) string {
	return qrdbRAGDocKeyPrefix(namespace, docID) + strconv.Itoa(i)
}

// qrdbRAGDocMetaKey is go-qrdb's rag.docMetaKVKey: a document's metadata.
func qrdbRAGDocMetaKey(namespace, docID string) string {
	return qrdbRAGDocKeyPrefix(namespace, docID) + "meta"
}

// qrdbRAGChunkVectorID is go-qrdb's rag.chunkVectorID: FNV-64a over the
// namespace, the document ID and the ordinal, NUL-separated.
func qrdbRAGChunkVectorID(namespace, docID string, i int) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(docID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(i)))
	return h.Sum64()
}

// qrdbRAGChunkOrdinal returns the ordinal of key when key is one of the
// document's chunk keys, exactly as go-qrdb writes it.
func qrdbRAGChunkOrdinal(namespace, docID, key string) (int, bool) {
	rest, ok := strings.CutPrefix(key, qrdbRAGDocKeyPrefix(namespace, docID))
	if !ok || rest == "" || len(rest) > 9 {
		return 0, false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	i, err := strconv.Atoi(rest)
	if err != nil || strconv.Itoa(i) != rest {
		return 0, false
	}
	return i, true
}

// qrdbRAGStoredEntries reconstructs a document's write entries from what is
// stored under its own key prefix: each chunk key, the metadata, and each
// stored chunk's vector. It finds a document go-qrdb's own ingestor wrote,
// which has no journal, and what a lost journal entry left behind.
func qrdbRAGStoredEntries(ctx context.Context, kv qrdbrag.KVStore, namespace, docID string) (map[string]int64, error) {
	keys, err := kv.Scan(ctx, qrdbRAGDocKeyPrefix(namespace, docID))
	if err != nil {
		return nil, fmt.Errorf("read stored document: %w", err)
	}
	out := map[string]int64{}
	for key := range keys {
		if key == qrdbRAGDocMetaKey(namespace, docID) {
			out[qrdbRAGJournalKV+key] = 0
			continue
		}
		if i, ok := qrdbRAGChunkOrdinal(namespace, docID, key); ok {
			out[qrdbRAGJournalKV+key] = 0
			out[qrdbRAGJournalVector+strconv.FormatUint(qrdbRAGChunkVectorID(namespace, docID, i), 10)] = 0
		}
	}
	return out, nil
}

const (
	qrdbRAGJournalKV     = "k:"
	qrdbRAGJournalVector = "v:"
)

// qrdbRAGJournalKey keys the write journal an ingest context carries.
type qrdbRAGJournalKey struct{}

// qrdbRAGJournal records, ahead of each write, the KV keys and vector IDs
// go-qrdb writes for one document during one ingest. An entry is durable
// before the write it names, so an ingest that stops part way leaves every
// key and vector it wrote in the journal, for the retry or a delete.
type qrdbRAGJournal struct {
	kv     qrdbrag.KVStore // unfenced: the fenced store checks the lease first
	prefix string

	namespace, docID string
	nextOrdinal      int // the ordinal go-qrdb writes next, as it writes them in order

	mu       sync.Mutex
	recorded map[string]int64 // entry -> write sequence, from earlier ingests and this one
	touched  map[string]bool  // entries this ingest wrote through
	lastKV   string           // the KV entry go-qrdb wrote last
	next     int64
}

// qrdbRAGLoadJournal reads a document's journal. The entry values are their
// write sequence numbers.
func qrdbRAGLoadJournal(ctx context.Context, kv qrdbrag.KVStore, namespace, docID string) (map[string]int64, error) {
	prefix := qrdbRAGJournalPrefix(namespace, docID)
	entries, err := kv.Scan(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("read write journal: %w", err)
	}
	out := make(map[string]int64, len(entries))
	for key, v := range entries {
		entry := strings.TrimPrefix(key, prefix)
		if entry == key || entry == "" {
			continue
		}
		seq, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("decode write journal entry %q: %w", key, err)
		}
		out[entry] = seq
	}
	return out, nil
}

// newQRDBRAGJournal starts an ingest's journal over the entries an earlier
// ingest recorded.
func newQRDBRAGJournal(kv qrdbrag.KVStore, namespace, docID string, recorded map[string]int64) *qrdbRAGJournal {
	j := &qrdbRAGJournal{kv: kv, prefix: qrdbRAGJournalPrefix(namespace, docID), namespace: namespace, docID: docID, recorded: map[string]int64{}, touched: map[string]bool{}}
	for e, seq := range recorded {
		j.recorded[e] = seq
		j.next = max(j.next, seq+1)
	}
	return j
}

// record makes entry durable before the write it names. An entry an
// earlier ingest recorded is not written again.
func (j *qrdbRAGJournal) record(ctx context.Context, entry string) error {
	j.mu.Lock()
	j.touched[entry] = true
	if strings.HasPrefix(entry, qrdbRAGJournalKV) {
		j.lastKV = entry
	}
	if _, ok := j.recorded[entry]; ok {
		j.mu.Unlock()
		return nil
	}
	seq := j.next
	j.next++
	j.mu.Unlock()
	if err := j.kv.Put(ctx, j.prefix+entry, []byte(strconv.FormatInt(seq, 10))); err != nil {
		return fmt.Errorf("record write journal entry: %w", err)
	}
	j.mu.Lock()
	j.recorded[entry] = seq
	j.mu.Unlock()
	return nil
}

// vectorOrdinal returns the chunk ordinal req's vector ID is derived from.
// The ordinal comes from the vector's chunk_index metadata or from go-qrdb
// writing chunks in order, and is used only when the ID derived from it is
// req.ID, so the journal never ties a vector to a chunk it is not.
func (j *qrdbRAGJournal) vectorOrdinal(req *qrdbrag.UpsertVecRequest) (int, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	candidates := []int{j.nextOrdinal}
	if raw, ok := req.Metadata["chunk_index"].(string); ok {
		if i, err := strconv.Atoi(raw); err == nil && i >= 0 {
			candidates = append([]int{i}, candidates...)
		}
	}
	for _, i := range candidates {
		if qrdbRAGChunkVectorID(j.namespace, j.docID, i) == req.ID {
			j.nextOrdinal = i + 1
			return i, true
		}
	}
	return 0, false
}

// finish moves the KV entry go-qrdb wrote last (its document record) to the
// end of the write order, so a delete removes it last and a failed delete
// leaves the document listed.
func (j *qrdbRAGJournal) finish(ctx context.Context) error {
	j.mu.Lock()
	last := j.lastKV
	seq, ok := j.recorded[last]
	if last == "" || !ok || seq == j.next-1 {
		j.mu.Unlock()
		return nil
	}
	seq = j.next
	j.next++
	j.mu.Unlock()
	if err := j.kv.Put(ctx, j.prefix+last, []byte(strconv.FormatInt(seq, 10))); err != nil {
		return fmt.Errorf("record write journal entry: %w", err)
	}
	j.mu.Lock()
	j.recorded[last] = seq
	j.mu.Unlock()
	return nil
}

// stale returns the entries an earlier ingest recorded that this one did not
// write: what a shrinking re-ingest leaves behind.
func (j *qrdbRAGJournal) stale() map[string]int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]int64{}
	for e, seq := range j.recorded {
		if !j.touched[e] {
			out[e] = seq
		}
	}
	return out
}

// untouched returns the entries this ingest did not write.
func (j *qrdbRAGJournal) untouched(entries map[string]int64) map[string]int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]int64{}
	for e, seq := range entries {
		if !j.touched[e] {
			out[e] = seq
		}
	}
	return out
}

// qrdbRAGJournalFrom returns the journal of the ingest ctx belongs to, or nil.
func qrdbRAGJournalFrom(ctx context.Context) *qrdbRAGJournal {
	j, _ := ctx.Value(qrdbRAGJournalKey{}).(*qrdbRAGJournal)
	return j
}

// qrdbRAGRemoveJournaled removes the vectors, then the KV keys, of the
// journal entries given, then the entries themselves. KV keys go in the
// order go-qrdb wrote them, so the document's record, written last, goes
// last. A key or vector already gone is not a failure, so a retry after a
// partial removal finishes it. It returns how many vectors were removed.
func qrdbRAGRemoveJournaled(ctx context.Context, kv qrdbrag.KVStore, vectors qrdbRAGVectorDeleter, namespace, docID string, entries map[string]int64) (int, error) {
	// Only the document's own keys and chunk vectors are removed: an entry
	// naming anything else (the journal is tenant-writable) is dropped with
	// its journal entry, and nothing it names is touched.
	meta := qrdbRAGDocMetaKey(namespace, docID)
	type kvEntry struct {
		key string
		seq int64
	}
	var keys []kvEntry
	owned := map[uint64]bool{}
	for e, seq := range entries {
		key, ok := strings.CutPrefix(e, qrdbRAGJournalKV)
		if !ok {
			continue
		}
		if key == meta {
			keys = append(keys, kvEntry{key: key, seq: seq})
			continue
		}
		if i, ok := qrdbRAGChunkOrdinal(namespace, docID, key); ok {
			keys = append(keys, kvEntry{key: key, seq: seq})
			owned[qrdbRAGChunkVectorID(namespace, docID, i)] = true
		}
	}
	var ids []uint64
	for e := range entries {
		raw, ok := strings.CutPrefix(e, qrdbRAGJournalVector)
		if !ok {
			continue
		}
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || !owned[id] {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// The metadata goes last, so a failed delete leaves the document listed.
	slices.SortFunc(keys, func(a, b kvEntry) int {
		if (a.key == meta) != (b.key == meta) {
			if a.key == meta {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.seq, b.seq), cmp.Compare(a.key, b.key))
	})
	for start := 0; start < len(ids); start += qrdbRAGRemoveBatch {
		if err := context.Cause(ctx); err != nil {
			return 0, err
		}
		if err := vectors.DeleteVectors(ctx, namespace, ids[start:min(start+qrdbRAGRemoveBatch, len(ids))]); err != nil {
			return 0, err
		}
	}
	var nf *qrdbservice.KeyNotFoundError
	for _, k := range keys {
		if err := context.Cause(ctx); err != nil {
			return 0, err
		}
		if err := kv.Delete(ctx, k.key); err != nil && !errors.As(err, &nf) {
			return 0, fmt.Errorf("delete %q: %w", k.key, err)
		}
	}
	prefix := qrdbRAGJournalPrefix(namespace, docID)
	for e := range entries {
		if err := context.Cause(ctx); err != nil {
			return 0, err
		}
		if err := kv.Delete(ctx, prefix+e); err != nil && !errors.As(err, &nf) {
			return 0, fmt.Errorf("delete write journal entry: %w", err)
		}
	}
	return len(ids), nil
}

// qrdbRAGRemoveBatch is the most vector IDs qrdbRAGRemoveJournaled deletes
// in one call.
const qrdbRAGRemoveBatch = 1000

// qrdbRAGDocLocks serialises the wrapper's ingest and delete of one document
// on this node. The key is the caller's scope as go-qrdb resolves it (tenant
// ID, empty when none is bound, and database) plus the namespace and
// document ID, so the same document name in another tenant or database never
// waits on it. A waiter whose context ends leaves the queue.
type qrdbRAGDocLocks struct {
	mu sync.Mutex
	m  map[qrdbRAGDocLockKey]*qrdbRAGDocLock
}

// qrdbRAGDocLockKey names one document in one tenant and database.
type qrdbRAGDocLockKey struct {
	tenantID, database, namespace, docID string
}

// qrdbRAGDocLock is one document's lock: the holder owns the channel's one
// slot, and refs counts the holder and its waiters.
type qrdbRAGDocLock struct {
	ch   chan struct{}
	refs int
}

// lock takes the document's lock and returns its unlock.
func (l *qrdbRAGDocLocks) lock(ctx context.Context, namespace, docID string) (unlock func(), err error) {
	tenantID, _ := tenant.IDFromContext(ctx)
	key := qrdbRAGDocLockKey{
		tenantID:  tenantID,
		database:  tenant.DatabaseFromContext(ctx),
		namespace: namespace,
		docID:     docID,
	}
	l.mu.Lock()
	if l.m == nil {
		l.m = map[qrdbRAGDocLockKey]*qrdbRAGDocLock{}
	}
	d := l.m[key]
	if d == nil {
		d = &qrdbRAGDocLock{ch: make(chan struct{}, 1)}
		l.m[key] = d
	}
	d.refs++
	l.mu.Unlock()

	release := func() {
		l.mu.Lock()
		d.refs--
		if d.refs == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
	if err := context.Cause(ctx); err != nil {
		release()
		return nil, err
	}
	select {
	case d.ch <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, context.Cause(ctx)
	}
	return func() {
		<-d.ch
		release()
	}, nil
}

// qrdbRAGLeaseKV is the guarded part of go-qrdb's KV (qrdbservice.KVServicer)
// a document lease needs. Its writes are decided by the store (inside the
// Raft state machine on a clustered node), so every node sees one holder.
type qrdbRAGLeaseKV interface {
	Get(ctx context.Context, key string) ([]byte, error)
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

// qrdbRAGLeaseKVFunc resolves the lease store for a request: the same
// (tenant, database) keyspace the document's records are in.
type qrdbRAGLeaseKVFunc func(ctx context.Context) (qrdbRAGLeaseKV, error)

// qrdbRAGBindingLeaseKV resolves the lease store through the node's RAG
// binding, as the chunk and metadata records are.
func qrdbRAGBindingLeaseKV(binding *qrdbservice.RAGBinding) qrdbRAGLeaseKVFunc {
	return func(ctx context.Context) (qrdbRAGLeaseKV, error) {
		kv, err := binding.KV(ctx)
		if err != nil {
			return nil, err
		}
		return kv, nil
	}
}

const (
	// qrdbRAGLeaseTTL is how long a document lease lasts unless renewed; the
	// holder renews it every third of it.
	qrdbRAGLeaseTTL = 30 * time.Second
	// qrdbRAGLeaseWait bounds how long a mutation waits for another node's
	// mutation of the same document.
	qrdbRAGLeaseWait = 2 * time.Minute
)

// qrdbRAGDocBusyError reports a document another mutation held for longer
// than the lease wait.
type qrdbRAGDocBusyError struct{ Namespace, DocumentID string }

func (e *qrdbRAGDocBusyError) Error() string {
	return fmt.Sprintf("rag document %q in namespace %q is being changed by another request; retry", e.DocumentID, e.Namespace)
}

// errQRDBRAGLeaseLost cancels a mutation whose document lease another holder
// took over: it must stop writing.
var errQRDBRAGLeaseLost = errors.New("rag document lease lost")

// qrdbRAGLeaseLostError refuses a write, or cancels a mutation, of a holder
// whose document lease is no longer its own: the lease record names another
// holder token, is gone or unreadable, is about to expire, or could not be
// read or renewed (Err). It matches errQRDBRAGLeaseLost under errors.Is.
type qrdbRAGLeaseLostError struct {
	Namespace string
	DocID     string
	Reason    string
	Err       error
}

func (e *qrdbRAGLeaseLostError) Error() string {
	msg := errQRDBRAGLeaseLost.Error() + " for document " + strconv.Quote(e.DocID) + " in namespace " + strconv.Quote(e.Namespace) + ": " + e.Reason
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *qrdbRAGLeaseLostError) Unwrap() error { return e.Err }

func (e *qrdbRAGLeaseLostError) Is(target error) bool { return target == errQRDBRAGLeaseLost }

// qrdbRAGLeaseRecord is the stored lease: who holds it and until when.
type qrdbRAGLeaseRecord struct {
	Holder  string `json:"holder"`
	Expires int64  `json:"expires"` // unix nanoseconds
}

// qrdbRAGDocLeases serializes the mutations (ingest, delete) of one document
// across every node that shares its storage. A delete and an ingest each read
// the stored chunk count and then write several keys and vectors; a per-node
// mutex cannot keep another node's mutation of the same document out of that
// window. The lease is one key in the document's keyspace, created with
// PutIfAbsent, renewed with CompareAndSwap while the mutation runs, taken over
// with CompareAndSwap only once expired, and released with CompareAndDelete.
// The mutation runs under a context the lease cancels when a renewal finds
// another holder, when a renewal fails, and when a renewal cannot finish
// before the lease would expire, so a holder that lost its lease, or cannot
// confirm it still holds it, stops writing. Every write of a mutation also
// re-reads the lease first and is refused once the lease is lost or about to
// expire, which narrows the window of a holder that stalled after its last
// check to that one read; a fully atomic fence needs a conditional write in
// the store.
type qrdbRAGDocLeases struct {
	kv   qrdbRAGLeaseKVFunc
	ttl  time.Duration
	wait time.Duration
	now  func() time.Time
}

func qrdbRAGLeaseKey(namespace, docID string) string {
	return "raglease:" + namespace + ":" + docID
}

// acquire waits for the document's lease and returns the context the
// mutation must run under and the release. A nil lease store (no shared
// storage) serializes nothing beyond the node's own locks.
func (l *qrdbRAGDocLeases) acquire(ctx context.Context, namespace, docID string) (context.Context, func(), error) {
	if l == nil || l.kv == nil {
		return ctx, func() {}, nil
	}
	kv, err := l.kv(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := l.now
	if now == nil {
		now = time.Now
	}
	ttl, wait := l.ttl, l.wait
	if ttl <= 0 {
		ttl = qrdbRAGLeaseTTL
	}
	if wait <= 0 {
		wait = qrdbRAGLeaseWait
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, nil, fmt.Errorf("rag document lease holder: %w", err)
	}
	holder := hex.EncodeToString(raw[:])
	encode := func() ([]byte, error) {
		return json.Marshal(qrdbRAGLeaseRecord{Holder: holder, Expires: now().Add(ttl).UnixNano()})
	}
	key := qrdbRAGLeaseKey(namespace, docID)
	lostErr := func(reason string, err error) error {
		return &qrdbRAGLeaseLostError{Namespace: namespace, DocID: docID, Reason: reason, Err: err}
	}
	deadline := now().Add(wait)
	backoff := 5 * time.Millisecond

	var held []byte
	for held == nil {
		rec, err := encode()
		if err != nil {
			return nil, nil, err
		}
		stored, err := kv.PutIfAbsent(ctx, key, rec)
		if err != nil {
			return nil, nil, fmt.Errorf("rag document lease: %w", err)
		}
		if stored {
			held = rec
			break
		}
		cur, err := kv.Get(ctx, key)
		var nf *qrdbservice.KeyNotFoundError
		switch {
		case errors.As(err, &nf) || (err == nil && cur == nil):
			continue // released between the two calls
		case err != nil:
			return nil, nil, fmt.Errorf("rag document lease: %w", err)
		}
		var other qrdbRAGLeaseRecord
		if err := json.Unmarshal(cur, &other); err != nil {
			return nil, nil, fmt.Errorf("rag document lease: decode: %w", err)
		}
		if other.Holder == holder {
			held = cur // an earlier PutIfAbsent of ours whose outcome was lost
			break
		}
		if now().UnixNano() > other.Expires {
			swapped, err := kv.CompareAndSwap(ctx, key, cur, rec)
			if err != nil {
				return nil, nil, fmt.Errorf("rag document lease: %w", err)
			}
			if swapped {
				held = rec
			}
			continue
		}
		if now().After(deadline) {
			return nil, nil, &qrdbRAGDocBusyError{Namespace: namespace, DocumentID: docID}
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 200*time.Millisecond)
	}

	opCtx, cancel := context.WithCancelCause(ctx)
	stop := make(chan struct{})
	done := make(chan struct{})
	// A renewal the holder cannot confirm leaves the lease to expire, so the
	// holder stops before it does: another node may take an expired lease
	// over, and the two must never write the same document at once
	// (go-quicbaas#1672 review). The mutation is cancelled when a renewal
	// fails or does not finish within its bound, and when local time reaches
	// the expiry the store last confirmed, less a margin, which also covers a
	// renewer that cannot run.
	margin := ttl / 10
	confirmed := func(rec []byte) time.Duration {
		var r qrdbRAGLeaseRecord
		if err := json.Unmarshal(rec, &r); err != nil {
			return 0
		}
		return time.Unix(0, r.Expires).Sub(now()) - margin
	}
	// The fence: every write of the mutation re-reads the lease first and is
	// refused once the lease names another holder or is about to expire, so
	// a holder that stalled past its last context check does not write over
	// the mutation of a node that took the lease over.
	leaseCtx := opCtx
	check := func(wctx context.Context) error {
		if cause := context.Cause(leaseCtx); cause != nil {
			return qrdbRAGLeaseErr(leaseCtx, cause)
		}
		cur, err := kv.Get(wctx, key)
		var nf *qrdbservice.KeyNotFoundError
		if err != nil && !errors.As(err, &nf) {
			return lostErr("fence read failed", err)
		}
		var lost error
		var r qrdbRAGLeaseRecord
		switch {
		case err != nil || cur == nil:
			lost = lostErr("lease record is gone", nil)
		case json.Unmarshal(cur, &r) != nil:
			lost = lostErr("lease record is unreadable", nil)
		case r.Holder != holder:
			lost = lostErr("lease is held by another node", nil)
		case r.Expires-int64(margin) <= now().UnixNano():
			lost = lostErr("lease is about to expire", nil)
		default:
			return nil
		}
		cancel(lost)
		return lost
	}
	opCtx = context.WithValue(opCtx, qrdbRAGFenceKey{}, check)
	expiry := time.AfterFunc(confirmed(held), func() {
		cancel(lostErr("lease expiry reached without a confirmed renewal", nil))
	})
	// Only the renewer writes held until release has waited for it to stop.
	go func() {
		defer close(done)
		defer expiry.Stop()
		ticker := time.NewTicker(ttl / 3)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-opCtx.Done():
				return
			case <-ticker.C:
			}
			next, err := encode()
			if err != nil {
				cancel(lostErr("renewal failed", err))
				return
			}
			rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), ttl/3)
			swapped, err := kv.CompareAndSwap(rctx, key, held, next)
			rcancel()
			if err != nil {
				cancel(lostErr("renewal failed", err))
				return
			}
			if !swapped {
				cancel(lostErr("renewal found the lease taken over", nil))
				return
			}
			held = next
			expiry.Reset(confirmed(held))
		}
	}()
	release := func() {
		close(stop)
		<-done
		cancel(nil)
		// A failed release leaves the lease to expire; the mutation's own
		// outcome is already decided. The release is bounded by a third of
		// the TTL, as each renewal is: its callers hold the node's document
		// lock until it returns.
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), ttl/3)
		defer rcancel()
		_, _ = kv.CompareAndDelete(rctx, key, held)
	}
	return opCtx, release, nil
}

// qrdbRAGLeaseErr reports why a mutation's context ended: a lost lease by
// name, otherwise err.
func qrdbRAGLeaseErr(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errQRDBRAGLeaseLost) {
		return cause
	}
	return err
}

// qrdbRAGFenceKey keys the lease fence check a mutation context carries.
type qrdbRAGFenceKey struct{}

// qrdbRAGFence checks the document lease of the mutation ctx belongs to. A
// context with no lease (no shared storage) carries no fence and passes.
func qrdbRAGFence(ctx context.Context) error {
	check, ok := ctx.Value(qrdbRAGFenceKey{}).(func(context.Context) error)
	if !ok || check == nil {
		return nil
	}
	return check(ctx)
}

// qrdbRAGFencedKV refuses a KV write once the mutation's lease is lost. In
// an ingest it records each key in the document's write journal before
// writing it.
type qrdbRAGFencedKV struct {
	qrdbrag.KVStore
}

func (f qrdbRAGFencedKV) Put(ctx context.Context, key string, value []byte) error {
	if err := qrdbRAGFence(ctx); err != nil {
		return err
	}
	if j := qrdbRAGJournalFrom(ctx); j != nil {
		if err := j.record(ctx, qrdbRAGJournalKV+key); err != nil {
			return err
		}
	}
	return f.KVStore.Put(ctx, key, value)
}

func (f qrdbRAGFencedKV) Delete(ctx context.Context, key string) error {
	if err := qrdbRAGFence(ctx); err != nil {
		return err
	}
	return f.KVStore.Delete(ctx, key)
}

// qrdbRAGFencedVectors refuses a vector write once the mutation's lease is
// lost. In an ingest it records each vector ID in the document's write
// journal before writing it.
type qrdbRAGFencedVectors struct {
	qrdbrag.VectorStore
}

func (f qrdbRAGFencedVectors) UpsertVector(ctx context.Context, req *qrdbrag.UpsertVecRequest) (*qrdbrag.UpsertVecResponse, error) {
	if err := qrdbRAGFence(ctx); err != nil {
		return nil, err
	}
	if j := qrdbRAGJournalFrom(ctx); j != nil && req != nil {
		// The chunk key is journaled ahead of its vector: a removal owns a
		// vector only through its chunk's ordinal, so an ingest stopped
		// between the vector and the chunk key leaves a vector the retry or
		// a delete still removes.
		i, ok := j.vectorOrdinal(req)
		if !ok {
			return nil, fmt.Errorf("vector %d is not a chunk vector of document %q", req.ID, j.docID)
		}
		if err := j.record(ctx, qrdbRAGJournalKV+qrdbRAGChunkKey(j.namespace, j.docID, i)); err != nil {
			return nil, err
		}
		if err := j.record(ctx, qrdbRAGJournalVector+strconv.FormatUint(req.ID, 10)); err != nil {
			return nil, err
		}
	}
	return f.VectorStore.UpsertVector(ctx, req)
}

func (f qrdbRAGFencedVectors) EnsureNamespace(ctx context.Context, namespace string, dimension int, metric string) error {
	if err := qrdbRAGFence(ctx); err != nil {
		return err
	}
	return f.VectorStore.EnsureNamespace(ctx, namespace, dimension, metric)
}

// qrdbRAGFencedVectorDeleter refuses a vector delete once the mutation's
// lease is lost.
type qrdbRAGFencedVectorDeleter struct {
	qrdbRAGVectorDeleter
}

func (f qrdbRAGFencedVectorDeleter) DeleteVectors(ctx context.Context, namespace string, ids []uint64) error {
	if err := qrdbRAGFence(ctx); err != nil {
		return err
	}
	return f.qrdbRAGVectorDeleter.DeleteVectors(ctx, namespace, ids)
}

// qrdbRAGInvalidIDError refuses a namespace or document ID with a colon: the
// colon separates them in every chunk key and scan prefix, so such an ID
// would share keys with another document.
type qrdbRAGInvalidIDError struct {
	Field, Value string
}

func (e *qrdbRAGInvalidIDError) Error() string {
	return fmt.Sprintf("rag %s %q must not contain a colon", e.Field, e.Value)
}

// qrdbRAGCheckIDs refuses a namespace or document ID with a colon.
func qrdbRAGCheckIDs(namespace, docID string) error {
	if strings.Contains(namespace, ":") {
		return &qrdbRAGInvalidIDError{Field: "namespace", Value: namespace}
	}
	if strings.Contains(docID, ":") {
		return &qrdbRAGInvalidIDError{Field: "document ID", Value: docID}
	}
	return nil
}

// qrdbRAGVectorDeleter removes a document's chunk vectors. A vector that is
// already gone is not a failure, so a retry after a partial delete finishes.
type qrdbRAGVectorDeleter interface {
	DeleteVectors(ctx context.Context, namespace string, ids []uint64) error
}

// qrdbRAGVectorDeleteError reports chunk vectors the vector service could
// not remove.
type qrdbRAGVectorDeleteError struct {
	Namespace string
	FailedIDs []uint64
	Cause     error
}

func (e *qrdbRAGVectorDeleteError) Error() string {
	return fmt.Sprintf("delete %d RAG chunk vector(s) in namespace %q: %v", len(e.FailedIDs), e.Namespace, e.Cause)
}

func (e *qrdbRAGVectorDeleteError) Unwrap() error { return e.Cause }

// qrdbRAGScopedVectorDeleter removes chunk vectors through the vector
// service the RAG binding resolves for the caller's database.
type qrdbRAGScopedVectorDeleter struct {
	binding *qrdbservice.RAGBinding
}

var _ qrdbRAGVectorDeleter = qrdbRAGScopedVectorDeleter{}

// DeleteVectors batch-deletes ids. The batch reports a failed ID without its
// cause, so each failed ID is deleted again on its own: an ID the service
// reports as not found (or whose namespace is gone) is already removed.
// ShardID stays unset, as go-qrdb's VectorStoreAdapter.UpsertVector leaves it.
func (d qrdbRAGScopedVectorDeleter) DeleteVectors(ctx context.Context, namespace string, ids []uint64) error {
	if len(ids) == 0 {
		return nil
	}
	svc, err := d.binding.Vector(ctx)
	if err != nil {
		return err
	}
	resp, err := svc.BatchDeleteVectors(ctx, &qrdbservice.BatchDeleteVectorsRequest{Namespace: namespace, IDs: ids})
	if err != nil {
		if qrdbRAGVectorGone(err) {
			return nil
		}
		return err
	}
	if resp == nil || len(resp.FailedIDs) == 0 {
		return nil
	}
	var failed []uint64
	var cause error
	for _, id := range resp.FailedIDs {
		_, delErr := svc.DeleteVector(ctx, &qrdbservice.DeleteVectorRequest{Namespace: namespace, ID: id})
		if delErr == nil || qrdbRAGVectorGone(delErr) {
			continue
		}
		failed = append(failed, id)
		if cause == nil {
			cause = delErr
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &qrdbRAGVectorDeleteError{Namespace: namespace, FailedIDs: failed, Cause: cause}
}

// qrdbRAGVectorGone reports whether err says the vector, or its namespace,
// no longer exists.
func qrdbRAGVectorGone(err error) bool {
	var vecErr *qrdbservice.VectorNotFoundError
	var nsErr *qrdbservice.NamespaceNotFoundError
	return errors.As(err, &vecErr) || errors.As(err, &nsErr)
}

// qrdbRAGService wraps go-qrdb's RAG service. go-qrdb v0.30.1-alpha's
// DeleteDocument removes neither the chunk vectors nor reports a storage
// failure; the wrapper's DeleteDocument does both. Everything else is
// go-qrdb's.
type qrdbRAGService struct {
	qrdbservice.RAGServicer // go-qrdb's service: Ingest, Query, List, Close
	kv                      qrdbrag.KVStore
	vectors                 qrdbRAGVectorDeleter
	locks                   *qrdbRAGDocLocks // shared with the ingestor
	leases                  *qrdbRAGDocLeases
	closed                  atomic.Bool
	// clustered refuses IngestDocument and DeleteDocument. The document
	// lease's fence is a read before an unconditional write, so in a cluster
	// a holder that stalls after the read can still commit a write after
	// another node took the lease over; go-qrdb v0.30.1-alpha has no KV or
	// vector write that checks a fencing token atomically. Until it has,
	// a clustered node keeps the documents read-only.
	clustered bool
}

// qrdbRAGClusteredMutationError refuses a document ingest or delete on a
// clustered node, before any write, as FailedPrecondition.
type qrdbRAGClusteredMutationError struct {
	Op, Namespace, DocumentID string
}

func (e *qrdbRAGClusteredMutationError) Error() string {
	return fmt.Sprintf("rag %s of document %q in namespace %q is unavailable on a clustered node: "+
		"go-qrdb has no write fenced by the document lease, so documents are read-only in a cluster",
		e.Op, e.DocumentID, e.Namespace)
}

// ErrorClass reports the refusal as FailedPrecondition: go-qrdb's
// transports render an error by its class.
func (e *qrdbRAGClusteredMutationError) ErrorClass() errclass.Class {
	return errclass.FailedPrecondition
}

// GRPCStatus reports the refusal as FailedPrecondition to a status reader.
func (e *qrdbRAGClusteredMutationError) GRPCStatus() *status.Status {
	return status.New(codes.FailedPrecondition, e.Error())
}

// IngestDocument refuses on a clustered node and otherwise runs go-qrdb's
// ingest, through the node's fenced, journaled ingestor.
func (s *qrdbRAGService) IngestDocument(ctx context.Context, req *qrdbservice.IngestDocumentRequest) (*qrdbservice.IngestDocumentResponse, error) {
	if s.clustered && !s.closed.Load() {
		e := &qrdbRAGClusteredMutationError{Op: "ingest"}
		if req != nil {
			e.Namespace, e.DocumentID = req.Namespace, req.DocumentID
		}
		return nil, e
	}
	return s.RAGServicer.IngestDocument(ctx, req)
}

var (
	_ qrdbservice.RAGServicer       = (*qrdbRAGService)(nil)
	_ qrdbservice.RAGRegistryBinder = (*qrdbRAGService)(nil)
)

// BindRegistry forwards to go-qrdb's service, which binds the registry the
// stores resolve through. go-qrdb's server binds a RAG service only when it
// implements RAGRegistryBinder, so the wrapper must.
func (s *qrdbRAGService) BindRegistry(reg qrdbservice.Registry, opts ...qrdbservice.RAGBindOption) {
	if b, ok := s.RAGServicer.(qrdbservice.RAGRegistryBinder); ok {
		b.BindRegistry(reg, opts...)
	}
}

// Close closes go-qrdb's service and the wrapper's delete.
func (s *qrdbRAGService) Close() error {
	s.closed.Store(true)
	return s.RAGServicer.Close()
}

// DeleteDocument removes every chunk vector and KV key the document's write
// journal records, the metadata last, then the journal. A failure at any step
// leaves the journal, and a retry finishes the delete. Every failure, an
// unreadable journal included, is returned as a RAGDeleteError.
func (s *qrdbRAGService) DeleteDocument(ctx context.Context, req *qrdbservice.DeleteRAGDocumentRequest) (*qrdbservice.DeleteRAGDocumentResponse, error) {
	if s.closed.Load() {
		return nil, &qrdbservice.RAGServiceClosedError{}
	}
	if req == nil {
		req = &qrdbservice.DeleteRAGDocumentRequest{}
	}
	if s.clustered {
		return nil, &qrdbRAGClusteredMutationError{Op: "delete", Namespace: req.Namespace, DocumentID: req.DocumentID}
	}
	if err := qrdbRAGCheckIDs(req.Namespace, req.DocumentID); err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	unlock, err := s.locks.lock(ctx, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	defer unlock()
	// The cluster-wide lease keeps another node's ingest or delete of the
	// document out between reading its journal and removing what it records.
	opCtx, release, err := s.leases.acquire(ctx, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	defer release()
	resp, err := s.deleteDocument(opCtx, req)
	// A lease lost mid-delete fails it, whatever its writes reported.
	if lost := qrdbRAGLeaseErr(opCtx, nil); lost != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: lost}
	}
	return resp, err
}

// deleteDocument removes the document under the lease's context: every
// chunk vector and KV key the document's write journal records, then the
// journal. A document with no journal entries is not found.
func (s *qrdbRAGService) deleteDocument(ctx context.Context, req *qrdbservice.DeleteRAGDocumentRequest) (*qrdbservice.DeleteRAGDocumentResponse, error) {
	entries, err := qrdbRAGLoadJournal(ctx, s.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	// A document go-qrdb's own ingestor wrote has no journal: what is stored
	// under its key prefix is the document.
	stored, err := qrdbRAGStoredEntries(ctx, s.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	for e, seq := range stored {
		if _, ok := entries[e]; !ok {
			entries[e] = seq
		}
	}
	if len(entries) == 0 {
		return nil, &qrdbservice.RAGDocumentNotFoundError{ID: req.DocumentID, Namespace: req.Namespace}
	}
	removed, err := qrdbRAGRemoveJournaled(ctx, s.kv, s.vectors, req.Namespace, req.DocumentID, entries)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	return &qrdbservice.DeleteRAGDocumentResponse{DocumentID: req.DocumentID, ChunksRemoved: removed}, nil
}

// qrdbRAGIngestor adapts go-qrdb's rag.Ingestor to the service layer's
// RAGIngestor. go-qrdb's Ingestor overwrites a document's chunks and count
// but keeps ordinals past the new count; the adapter removes them, by the
// document's write journal, so a failed cleanup is finished by the retry or a
// delete.
type qrdbRAGIngestor struct {
	in      *qrdbrag.Ingestor
	kv      qrdbrag.KVStore
	vectors qrdbRAGVectorDeleter
	locks   *qrdbRAGDocLocks // shared with the wrapper's DeleteDocument
	leases  *qrdbRAGDocLeases
}

var _ qrdbservice.RAGIngestor = (*qrdbRAGIngestor)(nil)

// Ingest maps the service request onto the pipeline's, chunk configuration
// included, and the pipeline's response back, and removes what a shrinking
// re-ingest leaves behind.
func (a *qrdbRAGIngestor) Ingest(ctx context.Context, req *qrdbservice.IngestDocumentRequest) (*qrdbservice.RAGIngestResult, error) {
	if err := qrdbRAGCheckIDs(req.Namespace, req.DocumentID); err != nil {
		return nil, err
	}
	ragReq := &qrdbrag.IngestRequest{
		Document: &qrdbrag.Document{
			ID:       req.DocumentID,
			Text:     req.Text,
			Metadata: req.Metadata,
		},
		Namespace: req.Namespace,
		Model:     req.Model,
		Provider:  req.Provider,
	}
	if req.ChunkConfig != nil {
		ragReq.ChunkConfig = &chunker.Config{
			Strategy:  req.ChunkConfig.Strategy,
			ChunkSize: req.ChunkConfig.ChunkSize,
			Overlap:   req.ChunkConfig.Overlap,
			MinSize:   req.ChunkConfig.MinSize,
		}
	}
	// Missing metadata is a new document: nothing to replace. Unreadable
	// metadata stops the ingest before anything is written. The document's
	// lock keeps this node's delete of it out until the ingest is done.
	unlock, err := a.locks.lock(ctx, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	defer unlock()
	// The cluster-wide lease keeps another node's delete or ingest of the
	// document out until this one is done.
	opCtx, release, err := a.leases.acquire(ctx, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	defer release()
	res, err := a.ingest(opCtx, req, ragReq)
	if lost := qrdbRAGLeaseErr(opCtx, nil); lost != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, lost)
	}
	return res, err
}

// ingest replaces the document under the lease's context. go-qrdb's
// Ingestor writes through the fenced stores, which record each key and
// vector ID in the document's write journal before writing it; once it is
// done, what an earlier ingest recorded and this one did not write is
// removed. On failure the journal keeps every entry, and the retry or a
// delete finishes the cleanup.
func (a *qrdbRAGIngestor) ingest(ctx context.Context, req *qrdbservice.IngestDocumentRequest, ragReq *qrdbrag.IngestRequest) (*qrdbservice.RAGIngestResult, error) {
	recorded, err := qrdbRAGLoadJournal(ctx, a.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	// What is stored under the document's key prefix counts as written by an
	// earlier ingest, journaled or not (go-qrdb's own ingestor journals nothing).
	stored, err := qrdbRAGStoredEntries(ctx, a.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	inner := a.kv
	if f, ok := a.kv.(qrdbRAGFencedKV); ok {
		inner = f.KVStore
	}
	j := newQRDBRAGJournal(inner, req.Namespace, req.DocumentID, recorded)
	if err := context.Cause(ctx); err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	resp, err := a.in.Ingest(context.WithValue(ctx, qrdbRAGJournalKey{}, j), ragReq)
	if err != nil {
		return nil, err
	}
	if err := qrdbRAGFence(ctx); err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	if err := j.finish(ctx); err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	// The new chunks and metadata are written; drop what only the earlier
	// version had.
	stale := j.stale()
	for e := range j.untouched(stored) {
		if _, ok := stale[e]; !ok {
			stale[e] = 0
		}
	}
	if _, err := qrdbRAGRemoveJournaled(ctx, a.kv, a.vectors, req.Namespace, req.DocumentID, stale); err != nil {
		return nil, fmt.Errorf("document %q re-ingested, but its stale chunks were not removed: %w", req.DocumentID, err)
	}
	return &qrdbservice.RAGIngestResult{
		DocumentID: resp.DocumentID,
		ChunkCount: resp.ChunkCount,
		Namespace:  resp.Namespace,
	}, nil
}

// RemoveChunks removes every chunk vector and chunk key the document's write
// journal records, and what is stored under its key prefix, but leaves the
// document record (and its journal entry): go-qrdb's service removes that
// once RemoveChunks succeeds, so a failed removal is retried by calling it
// again. It runs under the document's lock and lease, as Ingest does.
func (a *qrdbRAGIngestor) RemoveChunks(ctx context.Context, namespace, documentID string) error {
	if err := qrdbRAGCheckIDs(namespace, documentID); err != nil {
		return err
	}
	unlock, err := a.locks.lock(ctx, namespace, documentID)
	if err != nil {
		return fmt.Errorf("document %q: %w", documentID, err)
	}
	defer unlock()
	opCtx, release, err := a.leases.acquire(ctx, namespace, documentID)
	if err != nil {
		return fmt.Errorf("document %q: %w", documentID, err)
	}
	defer release()
	err = a.removeChunks(opCtx, namespace, documentID)
	if lost := qrdbRAGLeaseErr(opCtx, nil); lost != nil {
		return fmt.Errorf("document %q: %w", documentID, lost)
	}
	return err
}

// removeChunks removes the document's chunks under the lease's context.
func (a *qrdbRAGIngestor) removeChunks(ctx context.Context, namespace, documentID string) error {
	entries, err := qrdbRAGLoadJournal(ctx, a.kv, namespace, documentID)
	if err != nil {
		return fmt.Errorf("document %q: %w", documentID, err)
	}
	stored, err := qrdbRAGStoredEntries(ctx, a.kv, namespace, documentID)
	if err != nil {
		return fmt.Errorf("document %q: %w", documentID, err)
	}
	for e, seq := range stored {
		if _, ok := entries[e]; !ok {
			entries[e] = seq
		}
	}
	delete(entries, qrdbRAGJournalKV+qrdbRAGDocMetaKey(namespace, documentID))
	if _, err := qrdbRAGRemoveJournaled(ctx, a.kv, a.vectors, namespace, documentID, entries); err != nil {
		return fmt.Errorf("document %q: %w", documentID, err)
	}
	return nil
}

// qrdbRAGRetriever adapts go-qrdb's rag.Retriever to the service layer's
// RAGRetriever.
type qrdbRAGRetriever struct {
	r *qrdbrag.Retriever
}

var _ qrdbservice.RAGRetriever = (*qrdbRAGRetriever)(nil)

// Retrieve maps the service query onto the pipeline's and each retrieved
// passage back.
func (a *qrdbRAGRetriever) Retrieve(ctx context.Context, req *qrdbservice.RAGQueryRequest) (*qrdbservice.RAGRetrieveResult, error) {
	resp, err := a.r.Retrieve(ctx, &qrdbrag.RetrieveRequest{
		Query:     req.Query,
		Namespace: req.Namespace,
		TopK:      req.TopK,
		Model:     req.Model,
		Provider:  req.Provider,
		Filter:    req.Filter,
	})
	if err != nil {
		return nil, err
	}
	results := make([]*qrdbservice.RAGRetrievalResult, len(resp.Results))
	for i, r := range resp.Results {
		results[i] = &qrdbservice.RAGRetrievalResult{
			ChunkText:  r.ChunkText,
			Score:      r.Score,
			DocumentID: r.DocumentID,
			ChunkIndex: r.ChunkIndex,
			Metadata:   r.Metadata,
		}
	}
	return &qrdbservice.RAGRetrieveResult{Results: results}, nil
}
