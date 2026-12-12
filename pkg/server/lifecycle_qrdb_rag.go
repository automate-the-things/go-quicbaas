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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	qrdbrag "github.com/jeremyhahn/go-qrdb/pkg/rag"
	"github.com/jeremyhahn/go-qrdb/pkg/rag/chunker"
	qrdbserver "github.com/jeremyhahn/go-qrdb/pkg/server"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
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
func (s *Server) qrdbRAGServerOptions() []qrdbsdk.ServerOption {
	if s.qrdbEmbeddingSvc == nil {
		return nil
	}
	if s.qrdbRAGSvc == nil {
		s.qrdbRAGSvc = newQRDBRAGService(qrdbservice.NewEmbedProviderAdapter(s.qrdbEmbeddingSvc), qrdbservice.NewRAGBinding())
	}
	return []qrdbsdk.ServerOption{qrdbserver.WithRAG(s.qrdbRAGSvc)}
}

// qrdbRAGRegisterOptions registers go-qrdb's RAG service on the broker's
// gRPC servers (the Unix socket among them). Those servers register before
// the node builds its RAG servicer, so the proxy resolves it per call.
func (s *Server) qrdbRAGRegisterOptions() []qrdbsdk.GRPCRegisterOption {
	return []qrdbsdk.GRPCRegisterOption{qrdbgrpc.WithRegisterRAGService(&qrdbRAGServicerProxy{resolve: s.GetQRDBRAGServicer})}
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
func newQRDBRAGService(emb qrdbrag.EmbedProvider, binding *qrdbservice.RAGBinding) qrdbservice.RAGServicer {
	vec := qrdbservice.NewScopedVectorStoreAdapter(binding)
	store := qrdbservice.NewScopedRAGStore(binding)
	// The lease serializes a document's delete and ingest across every node
	// sharing the tenant's storage; the node lock only spares this node's
	// callers the round trips.
	leases := &qrdbRAGDocLeases{kv: qrdbRAGBindingLeaseKV(binding)}
	return newQRDBRAGServiceOver(emb, vec, store, store, qrdbRAGScopedVectorDeleter{binding: binding}, leases)
}

// newQRDBRAGServiceOver builds go-qrdb's RAG service from its pipeline
// stores; store is the service's document store, kv the pipeline's, and
// vectors removes the pipeline's chunk vectors. The result wraps go-qrdb's
// service with a complete delete, and its ingestor removes the chunks a
// shrinking re-ingest leaves behind.
func newQRDBRAGServiceOver(emb qrdbrag.EmbedProvider, vec qrdbrag.VectorStore, kv qrdbrag.KVStore, store *qrdbservice.ScopedRAGStore, vectors qrdbRAGVectorDeleter, leases *qrdbRAGDocLeases) qrdbservice.RAGServicer {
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

// qrdbRAGChunkKey mirrors go-qrdb's unexported rag.chunkKVKey (and
// service.ragChunkKey): the KV key of chunk i of a document.
func qrdbRAGChunkKey(namespace, docID string, i int) string {
	return "rag:" + namespace + ":" + docID + ":" + strconv.Itoa(i)
}

// qrdbRAGDocMetaKey mirrors go-qrdb's unexported rag.docMetaKVKey (and
// service.ragDocMetaKey): the KV key of a document's metadata.
func qrdbRAGDocMetaKey(namespace, docID string) string {
	return "rag:" + namespace + ":" + docID + ":meta"
}

// qrdbRAGChunkVectorID mirrors go-qrdb's unexported rag.chunkVectorID: the
// vector ID of chunk i of a document, FNV-64a over the namespace, the
// document ID and the ordinal, NUL-separated.
func qrdbRAGChunkVectorID(namespace, docID string, i int) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(docID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(i)))
	return h.Sum64()
}

// qrdbRAGStoredChunkCount reads a document's ChunkCount from its metadata.
// found is false only when the metadata is absent (go-qrdb's KeyNotFoundError
// or an empty value); a read or decode failure is returned as err, so a caller
// never takes an unreadable document for a missing one.
func qrdbRAGStoredChunkCount(ctx context.Context, kv qrdbrag.KVStore, namespace, docID string) (count int, found bool, err error) {
	b, getErr := kv.Get(ctx, qrdbRAGDocMetaKey(namespace, docID))
	var nf *qrdbservice.KeyNotFoundError
	if errors.As(getErr, &nf) || (getErr == nil && len(b) == 0) {
		return 0, false, nil
	}
	if getErr != nil {
		return 0, false, fmt.Errorf("read document metadata: %w", getErr)
	}
	var meta struct {
		ChunkCount int `json:"ChunkCount"`
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return 0, true, err
	}
	return meta.ChunkCount, true, nil
}

// qrdbRAGRemoveChunks removes the vectors, then the chunk KV entries, of a
// document's ordinals in [from, to). The first failure is returned.
func qrdbRAGRemoveChunks(ctx context.Context, kv qrdbrag.KVStore, vectors qrdbRAGVectorDeleter, namespace, docID string, from, to int) error {
	if from >= to {
		return nil
	}
	// The range comes from a stored chunk count, so delete the vectors in
	// bounded batches through one reused slice and stop on cancellation.
	ids := make([]uint64, 0, min(qrdbRAGRemoveBatch, to-from))
	for start := from; start < to; start += qrdbRAGRemoveBatch {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		end := min(start+qrdbRAGRemoveBatch, to)
		ids = ids[:0]
		for i := start; i < end; i++ {
			ids = append(ids, qrdbRAGChunkVectorID(namespace, docID, i))
		}
		if err := vectors.DeleteVectors(ctx, namespace, ids); err != nil {
			return err
		}
	}
	for i := from; i < to; i++ {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if err := kv.Delete(ctx, qrdbRAGChunkKey(namespace, docID, i)); err != nil {
			return fmt.Errorf("delete chunk %d: %w", i, err)
		}
	}
	return nil
}

// qrdbRAGRemoveBatch is the most vector IDs qrdbRAGRemoveChunks deletes in
// one call.
const qrdbRAGRemoveBatch = 1000

// qrdbRAGCleanupKey is the node's own key (not a go-qrdb mirror) recording how
// many ordinals a document may still hold while a re-ingest's stale-chunk
// cleanup is pending. go-qrdb's List keeps only ":meta" keys, so it is never
// listed as a document.
func qrdbRAGCleanupKey(namespace, docID string) string {
	return "rag:" + namespace + ":" + docID + ":cleanup"
}

// qrdbRAGCleanupMarker is the cleanup key's value: ordinals [0, Through) may
// still be stored for the document.
type qrdbRAGCleanupMarker struct {
	Through int `json:"Through"`
}

// qrdbRAGPendingCleanup returns the ordinal bound of a document's pending
// stale-chunk cleanup, or 0 when none is pending. A read or decode failure is
// returned.
func qrdbRAGPendingCleanup(ctx context.Context, kv qrdbrag.KVStore, namespace, docID string) (through int, present bool, err error) {
	b, err := kv.Get(ctx, qrdbRAGCleanupKey(namespace, docID))
	var nf *qrdbservice.KeyNotFoundError
	if errors.As(err, &nf) || (err == nil && len(b) == 0) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read cleanup marker: %w", err)
	}
	var m qrdbRAGCleanupMarker
	if err := json.Unmarshal(b, &m); err != nil {
		return 0, true, fmt.Errorf("decode cleanup marker: %w", err)
	}
	return m.Through, true, nil
}

// qrdbRAGScannedChunkBound returns one past the highest chunk ordinal stored
// for the document, or 0 when it has none. It reads the chunk keys
// themselves, so it bounds ordinals an interrupted ingest wrote before
// go-qrdb published the document's count. Only keys whose remainder after
// "rag:<ns>:<doc>:" is all digits count: the document's ":meta" and
// ":cleanup" keys, and the keys of a document whose ID extends this one
// (doc "doc:5" under doc "doc"), are skipped.
func qrdbRAGScannedChunkBound(ctx context.Context, kv qrdbrag.KVStore, namespace, docID string) (int, error) {
	prefix := "rag:" + namespace + ":" + docID + ":"
	entries, err := kv.Scan(ctx, prefix)
	if err != nil {
		return 0, fmt.Errorf("scan chunk keys: %w", err)
	}
	bound := 0
	for key := range entries {
		rest := strings.TrimPrefix(key, prefix)
		if rest == key || rest == "" || strings.TrimLeft(rest, "0123456789") != "" {
			continue
		}
		i, err := strconv.Atoi(rest)
		if err != nil {
			continue
		}
		bound = max(bound, i+1)
	}
	return bound, nil
}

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

// qrdbRAGFencedKV refuses a KV write once the mutation's lease is lost.
type qrdbRAGFencedKV struct {
	qrdbrag.KVStore
}

func (f qrdbRAGFencedKV) Put(ctx context.Context, key string, value []byte) error {
	if err := qrdbRAGFence(ctx); err != nil {
		return err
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
// lost.
type qrdbRAGFencedVectors struct {
	qrdbrag.VectorStore
}

func (f qrdbRAGFencedVectors) UpsertVector(ctx context.Context, req *qrdbrag.UpsertVecRequest) (*qrdbrag.UpsertVecResponse, error) {
	if err := qrdbRAGFence(ctx); err != nil {
		return nil, err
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

// DeleteDocument removes a document's chunk vectors, then its chunk entries,
// then its cleanup marker, then its metadata. The ordinals removed reach the
// larger of the published count and a pending cleanup marker, which keeps the
// old count of a shrinking re-ingest until its stale ordinals are gone. The
// metadata goes last, so a failure at any step leaves the document listed and
// a retry finishes the delete. Every failure, an unreadable metadata or marker
// included, is returned as a RAGDeleteError.
func (s *qrdbRAGService) DeleteDocument(ctx context.Context, req *qrdbservice.DeleteRAGDocumentRequest) (*qrdbservice.DeleteRAGDocumentResponse, error) {
	if s.closed.Load() {
		return nil, &qrdbservice.RAGServiceClosedError{}
	}
	if req == nil {
		req = &qrdbservice.DeleteRAGDocumentRequest{}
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
	// document out between reading its chunk count and removing them.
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

// deleteDocument removes the document under the lease's context.
func (s *qrdbRAGService) deleteDocument(ctx context.Context, req *qrdbservice.DeleteRAGDocumentRequest) (*qrdbservice.DeleteRAGDocumentResponse, error) {
	count, found, err := qrdbRAGStoredChunkCount(ctx, s.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	// A cleanup marker means an ingest may have written ordinals past the
	// published count, or, for an interrupted first ingest, with no count
	// published at all; they go with the document.
	pending, marked, err := qrdbRAGPendingCleanup(ctx, s.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	if !found && !marked {
		return nil, &qrdbservice.RAGDocumentNotFoundError{ID: req.DocumentID, Namespace: req.Namespace}
	}
	through := max(count, pending)
	if marked {
		scanned, err := qrdbRAGScannedChunkBound(ctx, s.kv, req.Namespace, req.DocumentID)
		if err != nil {
			return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
		}
		// go-qrdb writes chunk i's vector before its chunk key, so an
		// interrupted ingest can leave a vector at the scanned bound with no
		// chunk key: remove one ordinal past the scanned keys.
		through = max(through, scanned+1)
	}
	if err := qrdbRAGRemoveChunks(ctx, s.kv, s.vectors, req.Namespace, req.DocumentID, 0, through); err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	var nf *qrdbservice.KeyNotFoundError
	if err := context.Cause(ctx); err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	if err := s.kv.Delete(ctx, qrdbRAGCleanupKey(req.Namespace, req.DocumentID)); err != nil && !errors.As(err, &nf) {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	if !found {
		// An interrupted ingest never published the count: what it wrote is
		// gone, and there is no metadata to remove.
		return &qrdbservice.DeleteRAGDocumentResponse{DocumentID: req.DocumentID, ChunksRemoved: through}, nil
	}
	if err := context.Cause(ctx); err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	if err := s.kv.Delete(ctx, qrdbRAGDocMetaKey(req.Namespace, req.DocumentID)); err != nil {
		return nil, &qrdbservice.RAGDeleteError{ID: req.DocumentID, Cause: err}
	}
	return &qrdbservice.DeleteRAGDocumentResponse{DocumentID: req.DocumentID, ChunksRemoved: count}, nil
}

// qrdbRAGIngestor adapts go-qrdb's rag.Ingestor to the service layer's
// RAGIngestor. go-qrdb's Ingestor overwrites a document's chunks and count
// but keeps ordinals past the new count; the adapter removes them. A cleanup
// marker written before the ingest keeps the old count until those ordinals
// are gone, so a failed cleanup is finished by the retry or a delete.
type qrdbRAGIngestor struct {
	in      *qrdbrag.Ingestor
	kv      qrdbrag.KVStore
	vectors qrdbRAGVectorDeleter
	locks   *qrdbRAGDocLocks // shared with the wrapper's DeleteDocument
	leases  *qrdbRAGDocLeases
}

var _ qrdbservice.RAGIngestor = (*qrdbRAGIngestor)(nil)

// Ingest maps the service request onto the pipeline's, chunk configuration
// included, and the pipeline's response back. Before the pipeline publishes
// the new count it records the old one in the document's cleanup marker, and
// it removes the marker only once the stale ordinals are gone.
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

// ingest replaces the document under the lease's context.
func (a *qrdbRAGIngestor) ingest(ctx context.Context, req *qrdbservice.IngestDocumentRequest, ragReq *qrdbrag.IngestRequest) (*qrdbservice.RAGIngestResult, error) {
	oldCount, _, metaErr := qrdbRAGStoredChunkCount(ctx, a.kv, req.Namespace, req.DocumentID)
	if metaErr != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, metaErr)
	}
	// A marker an earlier ingest left means it may have stopped after
	// writing ordinals it never published; the marker and the chunk keys
	// themselves bound them.
	pending, marked, err := qrdbRAGPendingCleanup(ctx, a.kv, req.Namespace, req.DocumentID)
	if err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	old := max(oldCount, pending)
	if marked {
		scanned, err := qrdbRAGScannedChunkBound(ctx, a.kv, req.Namespace, req.DocumentID)
		if err != nil {
			return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
		}
		// go-qrdb writes chunk i's vector before its chunk key, so an
		// interrupted ingest can leave a vector at the scanned bound with no
		// chunk key: clean one ordinal past the scanned keys.
		old = max(old, scanned+1)
	}
	// The marker is durable before go-qrdb writes any chunk, a first ingest
	// included, so an ingest that stops before publishing its count leaves a
	// record that the retry or a delete scans for the ordinals it wrote, and
	// one past them for the vector written before its chunk key.
	b, err := json.Marshal(qrdbRAGCleanupMarker{Through: old})
	if err != nil {
		return nil, fmt.Errorf("document %q: encode cleanup marker: %w", req.DocumentID, err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, fmt.Errorf("document %q: write cleanup marker: %w", req.DocumentID, err)
	}
	if err := a.kv.Put(ctx, qrdbRAGCleanupKey(req.Namespace, req.DocumentID), b); err != nil {
		return nil, fmt.Errorf("document %q: write cleanup marker: %w", req.DocumentID, err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, fmt.Errorf("document %q: %w", req.DocumentID, err)
	}
	resp, err := a.in.Ingest(ctx, ragReq)
	if err != nil {
		return nil, err
	}
	// The new chunks and count are written; drop the old ordinals past them.
	// On failure the marker stays, and the retry or a delete finishes it.
	if err := qrdbRAGRemoveChunks(ctx, a.kv, a.vectors, req.Namespace, req.DocumentID, resp.ChunkCount, old); err != nil {
		return nil, fmt.Errorf("document %q re-ingested, but its stale chunks were not removed: %w", req.DocumentID, err)
	}
	if err := context.Cause(ctx); err != nil {
		return nil, fmt.Errorf("document %q ingested and its stale chunks removed, but its cleanup marker was not removed: %w", req.DocumentID, err)
	}
	if err := a.kv.Delete(ctx, qrdbRAGCleanupKey(req.Namespace, req.DocumentID)); err != nil {
		return nil, fmt.Errorf("document %q ingested and its stale chunks removed, but its cleanup marker was not removed: %w", req.DocumentID, err)
	}
	return &qrdbservice.RAGIngestResult{
		DocumentID: resp.DocumentID,
		ChunkCount: resp.ChunkCount,
		Namespace:  resp.Namespace,
	}, nil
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
