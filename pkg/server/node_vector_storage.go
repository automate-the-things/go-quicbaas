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

//go:build vector

package server

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	qrdberrors "github.com/jeremyhahn/go-qrdb/pkg/errors"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// nodeVectorStorage implements interfaces.VectorStorage by delegating
// all operations through the qrdb SDK node client's embedded transport.
// When the qrdb node is running in-process every call routes directly
// to the node's PebbleDB-backed vector engine without network round-trips.
// The node owns the underlying storage lifecycle; Close is a no-op here.
type nodeVectorStorage struct {
	client *qrdbsdk.Client
	// vc, when set, is the vector client used instead of client.Vector().
	vc qrdbtransport.VectorClient
	// snapshots lets the offset pages of one listing share one read of the
	// namespace instead of reading it once per page.
	snapshots vectorScanSnapshots
}

// vector returns the vector client every call of the storage goes through.
func (n *nodeVectorStorage) vector() qrdbtransport.VectorClient {
	if n.vc != nil {
		return n.vc
	}
	return n.client.Vector()
}

// newNodeVectorStorage creates a nodeVectorStorage backed by the given
// qrdb SDK client. The caller must ensure the client remains valid for
// the lifetime of the returned storage.
func newNodeVectorStorage(client *qrdbsdk.Client) interfaces.VectorStorage {
	return &nodeVectorStorage{client: client}
}

// CreateNamespace creates a new vector namespace via the node transport.
func (n *nodeVectorStorage) CreateNamespace(ctx context.Context, info *interfaces.VectorNamespaceInfo) error {
	meta := make(map[string]interface{}, len(info.Metadata))
	for k, v := range info.Metadata {
		meta[k] = v
	}
	_, err := n.vector().CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{
		Namespace:      info.Name,
		Dimension:      info.Dimension,
		DistanceMetric: info.DistanceMetric,
		IndexType:      info.IndexType,
		IndexConfig:    info.IndexConfig,
		Metadata:       meta,
	})
	return err
}

// DeleteNamespace removes a namespace and all its vectors via the node transport.
func (n *nodeVectorStorage) DeleteNamespace(ctx context.Context, namespace string) error {
	defer n.snapshots.beginWrite(namespace)()
	_, err := n.vector().DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{
		Namespace: namespace,
	})
	return err
}

// ListNamespaces returns all vector namespaces via the node transport.
func (n *nodeVectorStorage) ListNamespaces(ctx context.Context) ([]interfaces.VectorNamespaceInfo, error) {
	resp, err := n.vector().ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
	if err != nil {
		return nil, err
	}
	result := make([]interfaces.VectorNamespaceInfo, len(resp.Namespaces))
	for i, ns := range resp.Namespaces {
		result[i] = nodeNamespaceInfoToInterface(ns)
	}
	return result, nil
}

// GetNamespaceInfo retrieves metadata about a namespace via the node transport.
func (n *nodeVectorStorage) GetNamespaceInfo(ctx context.Context, namespace string) (*interfaces.VectorNamespaceInfo, error) {
	resp, err := n.vector().GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{
		Namespace: namespace,
	})
	if err != nil {
		return nil, err
	}
	// Convert response metadata map[string]interface{} → map[string]string.
	meta := make(map[string]string, len(resp.Metadata))
	for k, v := range resp.Metadata {
		meta[k] = fmt.Sprintf("%v", v)
	}
	return &interfaces.VectorNamespaceInfo{
		Name:           resp.Namespace,
		Dimension:      resp.Dimension,
		VectorCount:    resp.VectorCount,
		DistanceMetric: resp.DistanceMetric,
		IndexType:      resp.IndexType,
		IndexConfig:    resp.IndexConfig,
		Metadata:       meta,
		CreatedAt:      resp.CreatedAt,
		UpdatedAt:      resp.UpdatedAt,
	}, nil
}

// UpsertVector inserts or updates a single vector via the node transport.
func (n *nodeVectorStorage) UpsertVector(ctx context.Context, namespace string, vec *interfaces.VectorValue) error {
	defer n.snapshots.beginWrite(namespace)()
	meta := make(map[string]interface{}, len(vec.Metadata))
	for k, v := range vec.Metadata {
		meta[k] = v
	}
	_, err := n.vector().UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{
		Namespace: namespace,
		ID:        vec.ID,
		Vector:    vec.Embedding,
		Metadata:  meta,
	})
	return err
}

// GetVector retrieves a vector by namespace and ID via the node transport.
func (n *nodeVectorStorage) GetVector(ctx context.Context, namespace string, id uint64) (*interfaces.VectorValue, error) {
	resp, err := n.vector().GetVector(ctx, &qrdbtransport.GetVectorRequest{
		Namespace:       namespace,
		ID:              id,
		IncludeVector:   true,
		IncludeMetadata: true,
	})
	if err != nil {
		return nil, err
	}
	meta := make(map[string]string, len(resp.Metadata))
	for k, v := range resp.Metadata {
		meta[k] = fmt.Sprintf("%v", v)
	}
	return &interfaces.VectorValue{
		ID:        resp.ID,
		Embedding: resp.Vector,
		Metadata:  meta,
		Version:   resp.Version,
		CreatedAt: resp.CreatedAt,
		UpdatedAt: resp.UpdatedAt,
	}, nil
}

// DeleteVector removes a single vector by namespace and ID via the node transport.
func (n *nodeVectorStorage) DeleteVector(ctx context.Context, namespace string, id uint64) error {
	defer n.snapshots.beginWrite(namespace)()
	_, err := n.vector().DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{
		Namespace: namespace,
		ID:        id,
	})
	return err
}

// BatchUpsertVectors inserts or updates multiple vectors atomically via the node transport.
func (n *nodeVectorStorage) BatchUpsertVectors(ctx context.Context, namespace string, vecs []*interfaces.VectorValue) error {
	defer n.snapshots.beginWrite(namespace)()
	tvecs := make([]*qrdbtransport.VectorData, len(vecs))
	for i, v := range vecs {
		meta := make(map[string]interface{}, len(v.Metadata))
		for k, mv := range v.Metadata {
			meta[k] = mv
		}
		tvecs[i] = &qrdbtransport.VectorData{
			ID:        v.ID,
			Vector:    v.Embedding,
			Metadata:  meta,
			Version:   v.Version,
			CreatedAt: v.CreatedAt,
			UpdatedAt: v.UpdatedAt,
		}
	}
	_, err := n.vector().BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{
		Namespace: namespace,
		Vectors:   tvecs,
	})
	return err
}

// BatchDeleteVectors deletes multiple vectors by IDs via the node transport.
func (n *nodeVectorStorage) BatchDeleteVectors(ctx context.Context, namespace string, ids []uint64) error {
	defer n.snapshots.beginWrite(namespace)()
	_, err := n.vector().BatchDeleteVectors(ctx, &qrdbtransport.BatchDeleteVectorsRequest{
		Namespace: namespace,
		IDs:       ids,
	})
	return err
}

// ScanNamespace lists vectors in a namespace with optional pagination via the node transport.
func (n *nodeVectorStorage) ScanNamespace(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	req := &qrdbtransport.ListVectorsRequest{
		Namespace:       namespace,
		IncludeVectors:  true,
		IncludeMetadata: true,
	}
	offset, limit := 0, 0
	if opts != nil {
		req.Limit = opts.Limit
		req.Cursor = opts.Cursor
		req.IncludeVectors = opts.IncludeVectors
		req.IncludeMetadata = opts.IncludeMetadata
		offset, limit = opts.Offset, opts.Limit
	}
	if req.Cursor != "" || (offset <= 0 && limit <= 0) {
		resp, err := n.vector().ListVectors(ctx, req)
		if err != nil {
			return nil, err
		}
		return nodeVectorDataToInterface(resp.Vectors), nil
	}

	// qrdb pages by cursor only, and the order of one page is not stable
	// from call to call. Offset paging (#1868) needs a stable order, so
	// read the namespace, keep the lowest IDs the page needs (its window,
	// offset+limit rounded up to whole qrdb pages) ordered by ID, and cut
	// the page from that. Every page, the first included, is served from a
	// stored read while the namespace's count and update time are unchanged
	// and the read covers the page; concurrent callers share one read. The
	// read is shared, so it is sliced here and never written to. A listing
	// reads best effort while writes continue; an index rebuild reads
	// strictly through ScanAllVectors with its write pause (VectorScanOptions.PauseTrackedWrites).
	//
	// The pinned go-qrdb does not move a namespace's update time on vector
	// writes, so a write by another client that keeps the count (a delete
	// and an insert) is not seen by the snapshot checks. The first page of a
	// listing (offset 0) therefore re-reads its own vectors by ID, without
	// payload, at the version and update time they were listed with, and
	// reads the namespace again when one is gone or changed: a listing
	// starts from a read no older than its first page's vectors, at the cost
	// of one point read per vector of that page, not a read of the namespace.
	if offset < 0 {
		offset = 0
	}
	vc := n.vector()
	all, err := n.snapshots.read(ctx, vc, req, offset, limit)
	if err != nil {
		return nil, err
	}
	if offset == 0 {
		// A point-read error (the embedded transport's not-found is not a
		// go-qrdb not-found) sends the page to a fresh read, which reports
		// any real storage or permission error itself.
		ok, err := verifyScannedVectors(ctx, vc, namespace, offsetPage(all, offset, limit))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if err != nil || !ok {
			if err := n.snapshots.forget(ctx, req); err != nil {
				return nil, err
			}
			if all, err = n.snapshots.read(ctx, vc, req, offset, limit); err != nil {
				return nil, err
			}
		}
	}
	return nodeVectorDataToInterface(offsetPage(all, offset, limit)), nil
}

// offsetPage cuts the page at offset with limit (0: no limit) from an
// ID-ordered read; it never modifies all.
func offsetPage(all []*qrdbtransport.VectorData, offset, limit int) []*qrdbtransport.VectorData {
	if offset >= len(all) {
		return []*qrdbtransport.VectorData{}
	}
	all = all[offset:]
	if limit > 0 && limit < len(all) {
		all = all[:limit]
	}
	return all
}

// InvalidateScan records a write of namespace that already ended, for a
// caller that wrote the namespace through another client of the node: the
// namespace's write revision changes and its scan snapshots are dropped.
func (n *nodeVectorStorage) InvalidateScan(namespace string) { n.snapshots.wrote(namespace) }

// BeginVectorWrite records a write of namespace made through another
// client of the node, so a full scan that overlaps it is not accepted.
func (n *nodeVectorStorage) BeginVectorWrite(namespace string) func() {
	return n.snapshots.beginWrite(namespace)
}

// ScanAllVectors returns every vector of a namespace once each, ordered by ID,
// from one listAllVectors read. It includes embeddings and metadata unless
// opts says otherwise; opts' paging fields are ignored.
//
// With opts.PauseTrackedWrites, a scan that has not converged after
// nodeScanPauseAfter passes holds the namespace's writes made through this
// node (see vectorScanSnapshots.pause) while it confirms, for at most
// nodeScanMaxPause, so it completes under sustained writes through the node;
// the caller must cover the writes before and after the pause itself, as an
// index rebuild does with its replay log. Writers that bypass this node are
// not held and can still exhaust the passes (errIncompleteVectorScan).
func (n *nodeVectorStorage) ScanAllVectors(ctx context.Context, namespace string, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, error) {
	req := &qrdbtransport.ListVectorsRequest{
		Namespace:       namespace,
		IncludeVectors:  true,
		IncludeMetadata: true,
	}
	pauseAfter := -1
	if opts != nil {
		req.IncludeVectors = opts.IncludeVectors
		req.IncludeMetadata = opts.IncludeMetadata
		if opts.PauseTrackedWrites {
			pauseAfter = nodeScanPauseAfter
		}
	}
	all, err := listAllVectorsPaused(ctx, n.vector(), req, &n.snapshots, pauseAfter)
	if err != nil {
		return nil, err
	}
	return nodeVectorDataToInterface(all), nil
}

// nodeScanPageSize is the qrdb page size listAllVectors reads with.
const nodeScanPageSize = 1000

// nodeScanMaxPasses bounds how many whole cursor passes listAllVectors makes
// over a namespace before it gives up on reading every vector.
const nodeScanMaxPasses = 32

// errIncompleteVectorScan reports that listAllVectors could not read every
// vector the namespace holds within nodeScanMaxPasses passes.
var errIncompleteVectorScan = errors.New("vector scan did not return every vector in the namespace")

// nodeScanPauseAfter is the pass at which a scan asked to pause tracked
// writes pauses them, and nodeScanMaxPause the longest a pause holds writes.
const (
	nodeScanPauseAfter = 2
	nodeScanMaxPause   = 10 * time.Second
)

// errScanPauseTimeout reports that a write pause could not wait out the
// writes in flight within its bound.
var errScanPauseTimeout = errors.New("vector scan write pause timed out waiting for writes in flight")

// listAllVectors returns every vector of a namespace once each, ordered by ID.
//
// qrdb reads its cursor as an offset into a slice it rebuilds from a map on
// every call, so the order differs from page to page: one cursor pass over a
// namespace larger than one page can return a vector twice and skip another.
// listAllVectors therefore repeats whole cursor passes, deduplicating by ID,
// until it holds every distinct vector of the namespace.
//
// The namespace count qrdb reports counts every stored version of a vector,
// so it is not the number of distinct IDs and never ends a scan. That number
// comes from the last page of a complete pass instead: qrdb deduplicates the
// namespace by ID on each request and returns no next cursor only for the
// page that reaches its end, so that page's offset plus its length is the
// distinct total. A namespace that fits one page is read in one request.
//
// A scan is accepted only when the namespace's write revision, kept in writes,
// is unchanged and no write of the namespace was in flight from the read of
// the first vector it keeps to its last check; otherwise the vectors read so
// far are discarded, so a result never holds a vector that was deleted since
// nor misses one written meanwhile. When the namespace count, or the distinct
// total of a complete pass, differs from the previous pass's, the vectors are
// discarded too. Neither guard sees a write that bypasses this node, such as
// a direct qrdb client deleting one vector and adding another between two
// pages, so a scan is accepted only after every vector it keeps is re-read
// from storage by ID at the version and update time it was listed with, and the namespace count
// is still the same; a vector gone or changed meanwhile discards the vectors
// and uses up a pass. Such a writer can also swap a vector the re-read has
// already passed, which no point read sees; it moves the namespace's stored
// update time, which every write sets, so a scan whose namespace update time
// changed since its pass began starts over. The re-read costs one point read per vector, with no
// vector or metadata payload. With a nil writes only the count checks and the
// re-read apply. If nodeScanMaxPasses passes still fall short it returns errIncompleteVectorScan
// rather than an incomplete set, so a caller such as an index rebuild never
// reports success over vectors it did not read.
//
// A pass requests at most count/nodeScanPageSize + 2 pages, which reaches the
// last page because the count is at least the distinct total: once the cursor
// passes the end of a namespace that shrank between requests, qrdb restarts
// from the first vector with an ever larger cursor, so the pass would
// otherwise never end. The context is checked before every request.
//
// listAllVectors never pauses writes, so writes through this node that keep
// arriving faster than one pass exhaust its passes. listAllVectorsPaused with
// pauseAfter >= 0 pauses the namespace's tracked writes at that pass (see
// vectorScanSnapshots.pause), discards what it read and confirms the scan
// while no tracked write runs; the pause lasts at most nodeScanMaxPause, and
// a pause that cannot wait out the writes in flight is skipped. Writers that
// bypass this node are never paused and can still exhaust the passes.
func listAllVectors(ctx context.Context, vc qrdbtransport.VectorClient, req *qrdbtransport.ListVectorsRequest, writes *vectorScanSnapshots) ([]*qrdbtransport.VectorData, error) {
	return listAllVectorsPaused(ctx, vc, req, writes, -1)
}

// listAllVectorsPaused is listAllVectors that pauses writes's tracked writes
// of the namespace at pass pauseAfter (never when pauseAfter < 0).
func listAllVectorsPaused(ctx context.Context, vc qrdbtransport.VectorClient, req *qrdbtransport.ListVectorsRequest, writes *vectorScanSnapshots, pauseAfter int) ([]*qrdbtransport.VectorData, error) {
	count, distinct := -1, -1
	paused := false
	var nsUpdated int64
	var seen map[uint64]struct{}
	var all []*qrdbtransport.VectorData
	reset := func() {
		seen, all = make(map[uint64]struct{}), nil
	}
	// Keep the namespace's write state for the whole scan, so its revision
	// is not forgotten and re-made between two checks.
	defer writes.watch(req.Namespace)()
	// rev is the write revision the vectors in seen were read under, and
	// clean whether no write was in flight then.
	var rev uint64
	clean := false
	// The write pause, once taken, holds until the scan returns.
	var resumeWrites func()
	defer func() {
		if resumeWrites != nil {
			resumeWrites()
		}
	}()
	for pass := 0; pass < nodeScanMaxPasses; pass++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pauseAfter >= 0 && writes != nil && pass == pauseAfter && !paused {
			resume, err := writes.pause(ctx, req.Namespace)
			switch {
			case err == nil:
				paused = true
				resumeWrites = resume
				// Confirm from scratch while no tracked write runs.
				seen = nil
			case errors.Is(err, errScanPauseTimeout):
				// A write in flight outlasted the bound: carry on unpaused.
			default:
				return nil, err
			}
		}
		if r, quiet := writes.revision(req.Namespace); seen == nil || r != rev || !quiet {
			// A write began or ended since these vectors were read, or one is
			// still running: start over under the current revision.
			reset()
			count, distinct = -1, -1
			rev, clean = r, quiet
		}
		info, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: req.Namespace})
		if err != nil {
			return nil, err
		}
		if c := int(info.VectorCount); c != count || info.UpdatedAt != nsUpdated {
			count, distinct, nsUpdated = c, -1, info.UpdatedAt
			reset()
		}
		page := *req
		page.Limit = nodeScanPageSize
		page.Cursor = ""
		passDistinct := -1
		for pages := count/nodeScanPageSize + 2; pages > 0; pages-- {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			resp, err := vc.ListVectors(ctx, &page)
			if err != nil {
				return nil, err
			}
			for _, v := range resp.Vectors {
				if v == nil {
					continue
				}
				if _, dup := seen[v.ID]; dup {
					continue
				}
				seen[v.ID] = struct{}{}
				all = append(all, v)
			}
			if resp.NextCursor == "" {
				if offset, ok := scanCursorOffset(page.Cursor); ok {
					passDistinct = offset + len(resp.Vectors)
				}
				break
			}
			// A later pass meets pages it has fully seen, so only an empty
			// page (not one with nothing new) ends the pass early.
			if resp.NextCursor == page.Cursor || len(resp.Vectors) == 0 {
				break
			}
			page.Cursor = resp.NextCursor
		}
		if passDistinct >= 0 {
			if distinct >= 0 && passDistinct != distinct {
				reset()
			}
			distinct = passDistinct
		}
		if distinct >= 0 && len(seen) == distinct {
			// The distinct total holds only if the namespace did not change
			// during the pass: a write that began or ended, or a changed
			// count, sends the scan round again.
			info, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: req.Namespace})
			if err != nil {
				return nil, err
			}
			r, quiet := writes.revision(req.Namespace)
			if int(info.VectorCount) == count && info.UpdatedAt == nsUpdated && clean && quiet && r == rev {
				// A writer that bypasses this node moves neither the
				// revision nor, with a count-preserving swap, the count,
				// but it moves the namespace's stored update time, which
				// every write sets: re-read every kept vector at its
				// listed version, then check the count and update time
				// once more. The write revision is read again after the
				// re-reads, so a tracked write that began or ended during
				// them also sends the scan round again.
				ok, err := verifyScannedVectors(ctx, vc, req.Namespace, all)
				if err != nil {
					return nil, err
				}
				if ok {
					info, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: req.Namespace})
					if err != nil {
						return nil, err
					}
					if r2, quiet2 := writes.revision(req.Namespace); int(info.VectorCount) == count && info.UpdatedAt == nsUpdated && quiet2 && r2 == rev {
						sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
						return all, nil
					}
				}
				// Storage changed under the kept set: read it again.
				reset()
			}
		}
	}
	return nil, fmt.Errorf("%w: namespace %q: read %d of %d distinct vectors (namespace count %d)", errIncompleteVectorScan, req.Namespace, len(seen), distinct, count)
}

// verifyScannedVectors re-reads every vector of a finished scan from storage,
// one point read each with no vector or metadata payload. It reports false
// on the first vector that is gone (not found) or no longer has the version
// and update time it was listed with, so the caller scans again. Any other
// read error, such as a storage or permission failure, fails the scan at
// once with that error, as does the end of ctx. The pinned go-qrdb writes every upsert at
// version 1, so the update time is what shows a re-write.
func verifyScannedVectors(ctx context.Context, vc qrdbtransport.VectorClient, ns string, all []*qrdbtransport.VectorData) (bool, error) {
	for _, v := range all {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		resp, err := vc.GetVector(ctx, &qrdbtransport.GetVectorRequest{Namespace: ns, ID: v.ID})
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return false, ctxErr
			}
			if isVectorNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("verify vector %d of namespace %q: %w", v.ID, ns, err)
		}
		if resp == nil || !resp.Found || resp.ID != v.ID || resp.Version != v.Version || resp.UpdatedAt != v.UpdatedAt {
			return false, nil
		}
	}
	return true, nil
}

// isVectorNotFound reports whether a point read failed because the vector is
// gone, as a go-qrdb not-found error or a gRPC NotFound status.
func isVectorNotFound(err error) bool {
	return qrdberrors.IsNotFound(err) || status.Code(err) == codes.NotFound
}

// listVectorsForListing reads the namespace of req for an offset listing and
// returns its window lowest IDs ordered by ID (every vector when window <= 0),
// and whether that is the whole namespace. It makes whole cursor passes, as
// listAllVectors does, and keeps the ID of every vector it has seen across
// them, until one pass's distinct total is known and that many IDs are held;
// only the window lowest of them keep their payload. A listing's read is best
// effort under concurrent writes: it may hold a vector deleted during the read
// or miss one added after its pass. An index rebuild reads through
// ScanAllVectors with its write pause (VectorScanOptions.PauseTrackedWrites) instead.
func listVectorsForListing(ctx context.Context, vc qrdbtransport.VectorClient, req *qrdbtransport.ListVectorsRequest, window int) ([]*qrdbtransport.VectorData, bool, error) {
	seen := make(map[uint64]struct{})
	kept := &vectorIDMaxHeap{}
	count, distinct := -1, -1
	for pass := 0; pass < nodeScanMaxPasses; pass++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		info, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: req.Namespace})
		if err != nil {
			return nil, false, err
		}
		count = int(info.VectorCount)
		page := *req
		page.Limit = nodeScanPageSize
		page.Cursor = ""
		passDistinct := -1
		for pages := count/nodeScanPageSize + 2; pages > 0; pages-- {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			resp, err := vc.ListVectors(ctx, &page)
			if err != nil {
				return nil, false, err
			}
			for _, v := range resp.Vectors {
				if v == nil {
					continue
				}
				if _, dup := seen[v.ID]; dup {
					continue
				}
				seen[v.ID] = struct{}{}
				if window <= 0 || kept.Len() < window {
					heap.Push(kept, v)
				} else if v.ID < (*kept)[0].ID {
					(*kept)[0] = v
					heap.Fix(kept, 0)
				}
			}
			if resp.NextCursor == "" {
				if offset, ok := scanCursorOffset(page.Cursor); ok {
					passDistinct = offset + len(resp.Vectors)
				}
				break
			}
			if resp.NextCursor == page.Cursor || len(resp.Vectors) == 0 {
				break
			}
			page.Cursor = resp.NextCursor
		}
		if passDistinct >= 0 {
			distinct = passDistinct
			if len(seen) >= passDistinct {
				all := []*qrdbtransport.VectorData(*kept)
				sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
				return all, window <= 0 || len(seen) <= window, nil
			}
		}
	}
	return nil, false, fmt.Errorf("%w: namespace %q: read %d of %d distinct vectors (namespace count %d)", errIncompleteVectorScan, req.Namespace, len(seen), distinct, count)
}

// vectorIDMaxHeap is a container/heap of vectors with the highest ID on top.
type vectorIDMaxHeap []*qrdbtransport.VectorData

func (h vectorIDMaxHeap) Len() int           { return len(h) }
func (h vectorIDMaxHeap) Less(i, j int) bool { return h[i].ID > h[j].ID }
func (h vectorIDMaxHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *vectorIDMaxHeap) Push(x any) {
	v, ok := x.(*qrdbtransport.VectorData)
	if !ok {
		panic(fmt.Sprintf("vectorIDMaxHeap: unexpected %T", x))
	}
	*h = append(*h, v)
}
func (h *vectorIDMaxHeap) Pop() any {
	old := *h
	v := old[len(old)-1]
	*h = old[:len(old)-1]
	return v
}

// listingWindow is the number of lowest IDs a page at offset with limit
// needs, rounded up to whole qrdb pages; 0 (no limit) means every vector.
func listingWindow(offset, limit int) int {
	if limit <= 0 {
		return 0
	}
	need := offset + limit
	return (need + nodeScanPageSize - 1) / nodeScanPageSize * nodeScanPageSize
}

// nodeScanSnapshotTTL bounds how long the offset pages of one listing reuse
// one read of the namespace, and nodeScanSnapshotMax how many such reads the
// node keeps.
const (
	nodeScanSnapshotTTL = 30 * time.Second
	nodeScanSnapshotMax = 4
)

// vectorSnapshotKey names one snapshot: a namespace read with or without
// embeddings and metadata.
type vectorSnapshotKey struct {
	// tenant is the tenant bound in the reading ctx: go-qrdb scopes each
	// call by it, so one namespace name can hold different tenants' vectors.
	tenant            string
	namespace         string
	vectors, metadata bool
}

// vectorSnapshot is one ID-ordered read of a namespace's lowest IDs, with
// the namespace count and update time read before it and the time it was
// taken. whole says all holds every vector of the namespace.
type vectorSnapshot struct {
	count   uint64
	updated int64
	at      time.Time
	all     []*qrdbtransport.VectorData
	whole   bool
}

// covers reports whether the snapshot holds the window a page needs (see
// listingWindow; 0 needs the whole namespace).
func (e *vectorSnapshot) covers(window int) bool {
	return e.whole || (window > 0 && window <= len(e.all))
}

// vectorSnapshotRead is a listing read in flight; callers that need no more
// than its window of the same namespace state wait for it.
type vectorSnapshotRead struct {
	count   uint64
	updated int64
	window  int
	done    chan struct{}
	snap    *vectorSnapshot
	err     error
}

// vectorScanSnapshots keeps the last few listing reads of namespaces, so the
// offset pages of a listing, and repeated listings, read the namespace once
// instead of once per page. A snapshot holds while it is younger than
// nodeScanSnapshotTTL, the namespace's count and stored update time are
// unchanged (a write by another client moves the update time), and it covers
// the page asked for; every write through the node drops the namespace's
// snapshots. Concurrent callers that miss share one read. Snapshots are read
// best effort for listings; index rebuilds read strictly through
// listAllVectors with its write pause (VectorScanOptions.PauseTrackedWrites). The zero value is ready to use.
type vectorScanSnapshots struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[vectorSnapshotKey]*vectorSnapshot
	// reads are the listing reads in flight, one per key at most.
	reads map[vectorSnapshotKey]*vectorSnapshotRead
	// gen counts drops, so a read that a write overlapped does not store
	// what it read.
	gen uint64
	// writes is the write state of each namespace; an entry lives while a
	// write of it is in flight or a scan watches it. Revisions come from
	// seq, so they never repeat even when an entry is removed and re-made.
	writes map[string]*namespaceWrites
	// seq is the last revision handed out; it only grows.
	seq uint64
	// maxPause bounds how long a pause holds writes; zero means
	// nodeScanMaxPause.
	maxPause time.Duration
}

func (s *vectorScanSnapshots) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// read returns the lowest IDs of the namespace of req that a page at offset
// with limit needs (listingWindow), ordered by ID, or every vector when limit
// is 0. It serves a snapshot that still holds and covers the page, waits for a
// read of the same namespace state already in flight that covers it, and
// otherwise reads through listVectorsForListing and stores the result; a read
// a tracked write overlapped is returned but not stored. The returned slice is
// shared and must not be modified; it may hold more than the window.
func (s *vectorScanSnapshots) read(ctx context.Context, vc qrdbtransport.VectorClient, req *qrdbtransport.ListVectorsRequest, offset, limit int) ([]*qrdbtransport.VectorData, error) {
	tenant, err := tenantctx.FromContext(ctx, "vector scan")
	if err != nil {
		return nil, err
	}
	key := vectorSnapshotKey{tenant: tenant, namespace: req.Namespace, vectors: req.IncludeVectors, metadata: req.IncludeMetadata}
	window := listingWindow(offset, limit)
	for {
		info, err := vc.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{Namespace: req.Namespace})
		if err != nil {
			return nil, err
		}
		all, retry, err := s.load(ctx, vc, req, key, window, info.VectorCount, info.UpdatedAt)
		if !retry {
			return all, err
		}
	}
}

// load serves key at window for the namespace state (count, updated) read
// just before. retry reports that a shared read ended with its leader's
// context while ctx is still live, so the caller should read again.
func (s *vectorScanSnapshots) load(ctx context.Context, vc qrdbtransport.VectorClient, req *qrdbtransport.ListVectorsRequest, key vectorSnapshotKey, window int, count uint64, updated int64) ([]*qrdbtransport.VectorData, bool, error) {
	s.mu.Lock()
	if e, ok := s.entries[key]; ok && e.count == count && e.updated == updated && e.covers(window) && s.clock().Sub(e.at) < nodeScanSnapshotTTL {
		all := e.all
		s.mu.Unlock()
		return all, false, nil
	}
	if r, ok := s.reads[key]; ok && r.count == count && r.updated == updated && (r.window <= 0 || (window > 0 && window <= r.window)) {
		s.mu.Unlock()
		select {
		case <-r.done:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
		if r.err != nil {
			if ctx.Err() == nil && (errors.Is(r.err, context.Canceled) || errors.Is(r.err, context.DeadlineExceeded)) {
				return nil, true, nil
			}
			return nil, false, r.err
		}
		return r.snap.all, false, nil
	}
	r := &vectorSnapshotRead{count: count, updated: updated, window: window, done: make(chan struct{})}
	if s.reads == nil {
		s.reads = make(map[vectorSnapshotKey]*vectorSnapshotRead)
	}
	s.reads[key] = r
	gen := s.gen
	s.mu.Unlock()

	all, whole, err := listVectorsForListing(ctx, vc, req, window)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reads[key] == r {
		delete(s.reads, key)
	}
	r.err = err
	if err == nil {
		r.snap = &vectorSnapshot{count: count, updated: updated, at: s.clock(), all: all, whole: whole}
	}
	close(r.done)
	if err != nil {
		return nil, false, err
	}
	if s.gen != gen {
		return all, false, nil
	}
	if s.entries == nil {
		s.entries = make(map[vectorSnapshotKey]*vectorSnapshot)
	}
	s.entries[key] = r.snap
	for len(s.entries) > nodeScanSnapshotMax {
		var oldest vectorSnapshotKey
		var oldestAt time.Time
		first := true
		for k, e := range s.entries {
			if first || e.at.Before(oldestAt) {
				oldest, oldestAt, first = k, e.at, false
			}
		}
		delete(s.entries, oldest)
	}
	return all, false, nil
}

// forget drops the snapshot req would be served from in ctx's tenant, and
// keeps a read in flight from storing what it read; later callers do not
// wait for that read.
func (s *vectorScanSnapshots) forget(ctx context.Context, req *qrdbtransport.ListVectorsRequest) error {
	tenant, err := tenantctx.FromContext(ctx, "vector scan")
	if err != nil {
		return err
	}
	key := vectorSnapshotKey{tenant: tenant, namespace: req.Namespace, vectors: req.IncludeVectors, metadata: req.IncludeMetadata}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	delete(s.entries, key)
	delete(s.reads, key)
	return nil
}

// drop forgets every snapshot of namespace, and its reads in flight, which
// still return what they read to their callers but store nothing and are
// not waited for by later callers.
func (s *vectorScanSnapshots) drop(namespace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	for k := range s.entries {
		if k.namespace == namespace {
			delete(s.entries, k)
		}
	}
	for k := range s.reads {
		if k.namespace == namespace {
			delete(s.reads, k)
		}
	}
}

// namespaceWrites is the write state of one namespace that a full scan
// checks: rev changes when a write begins and when it ends, inflight counts
// the writes begun and not yet ended, and scans the scans watching it.
// paused is non-nil while a scan pauses the namespace's writes; it is closed
// when the pause ends.
type namespaceWrites struct {
	rev      uint64
	inflight int
	scans    int
	paused   chan struct{}
}

// beginWrite records that a write of namespace starts, after waiting out a
// pause of the namespace's writes (see pause). The returned func records its
// end and drops the namespace's snapshots; it acts once.
func (s *vectorScanSnapshots) beginWrite(namespace string) func() {
	s.mu.Lock()
	w := s.writesOf(namespace)
	for w.paused != nil {
		ch := w.paused
		s.mu.Unlock()
		<-ch
		s.mu.Lock()
		w = s.writesOf(namespace)
	}
	s.seq++
	w.rev = s.seq
	w.inflight++
	s.gen++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.seq++
			w.rev = s.seq
			w.inflight--
			s.reclaimLocked(namespace, w)
			s.mu.Unlock()
			s.drop(namespace)
		})
	}
}

// watch keeps namespace's write state for a scan until the returned func
// runs, so a write during the scan always moves the revision the scan
// read under. A nil s tracks nothing and returns a no-op func.
// wrote records a write of namespace that has already ended, as beginWrite
// followed by its done func would, but never waits on a pause and leaves the
// writes in flight alone.
func (s *vectorScanSnapshots) wrote(namespace string) {
	s.mu.Lock()
	w := s.writesOf(namespace)
	s.seq++
	w.rev = s.seq
	s.gen++
	s.seq++
	w.rev = s.seq
	s.reclaimLocked(namespace, w)
	s.mu.Unlock()
	s.drop(namespace)
}

// pause holds the writes of namespace made through beginWrite: once it
// returns, a beginWrite waits until resume runs, and no write is in flight.
// A pause already set is waited out first. pause waits for the writes in
// flight to end; if ctx ends or the bound (maxPause, else nodeScanMaxPause)
// passes first, it resumes and returns ctx's error or errScanPauseTimeout. A
// pause also resumes on its own once the bound has passed, so a writer never
// waits longer than that. resume acts once.
func (s *vectorScanSnapshots) pause(ctx context.Context, namespace string) (func(), error) {
	bound := s.maxPause
	if bound <= 0 {
		bound = nodeScanMaxPause
	}
	deadline := time.Now().Add(bound)
	s.mu.Lock()
	w := s.writesOf(namespace)
	// Keep w for the whole pause, so a beginWrite finds its channel.
	w.scans++
	for w.paused != nil {
		ch := w.paused
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			s.mu.Lock()
			w.scans--
			s.reclaimLocked(namespace, w)
			s.mu.Unlock()
			return nil, ctx.Err()
		}
		s.mu.Lock()
	}
	ch := make(chan struct{})
	w.paused = ch
	s.mu.Unlock()
	var once sync.Once
	resume := func() {
		once.Do(func() {
			s.mu.Lock()
			if w.paused == ch {
				w.paused = nil
			}
			close(ch)
			w.scans--
			s.reclaimLocked(namespace, w)
			s.mu.Unlock()
		})
	}
	timer := time.AfterFunc(bound, resume)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		idle, held := w.inflight == 0, w.paused == ch
		s.mu.Unlock()
		if !held {
			// The bound passed before the writes in flight ended.
			return nil, errScanPauseTimeout
		}
		if idle {
			return func() {
				timer.Stop()
				resume()
			}, nil
		}
		if !time.Now().Before(deadline) {
			timer.Stop()
			resume()
			return nil, errScanPauseTimeout
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			resume()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func (s *vectorScanSnapshots) watch(namespace string) func() {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	w := s.writes[namespace]
	if w == nil {
		w = s.writesOf(namespace)
		w.rev = s.seq
	}
	w.scans++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			w.scans--
			s.reclaimLocked(namespace, w)
			s.mu.Unlock()
		})
	}
}

// reclaimLocked forgets namespace's write state once no write is in flight
// and no scan watches it. s.mu is held.
func (s *vectorScanSnapshots) reclaimLocked(namespace string, w *namespaceWrites) {
	if w.inflight == 0 && w.scans == 0 && s.writes[namespace] == w {
		delete(s.writes, namespace)
	}
}

// writesOf returns namespace's write state, creating it. s.mu is held.
func (s *vectorScanSnapshots) writesOf(namespace string) *namespaceWrites {
	if s.writes == nil {
		s.writes = make(map[string]*namespaceWrites)
	}
	w := s.writes[namespace]
	if w == nil {
		w = &namespaceWrites{}
		s.writes[namespace] = w
	}
	return w
}

// revision reports namespace's write revision and whether no write of it
// is in flight. A nil s tracks nothing and always reports (0, true).
func (s *vectorScanSnapshots) revision(namespace string) (uint64, bool) {
	if s == nil {
		return 0, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.writes[namespace]
	if w == nil {
		return 0, true
	}
	return w.rev, w.inflight == 0
}

// scanCursorOffset reads a qrdb ListVectors cursor as the offset it encodes;
// the empty cursor is offset 0.
func scanCursorOffset(cursor string) (int, bool) {
	if cursor == "" {
		return 0, true
	}
	offset, err := strconv.Atoi(cursor)
	if err != nil || offset < 0 {
		return 0, false
	}
	return offset, true
}

// metadataPageTries is how often a metadata scan forms a page whose vectors
// change while it reads them.
const metadataPageTries = 3

// errVectorPageChanged reports that the vectors of a metadata scan's page kept
// changing between their listing and the read of their embeddings.
var errVectorPageChanged = errors.New("vectors of the page changed while it was read")

// ScanByMultipleFilters returns one page of the vectors that match every
// filter, ordered by ID, and the number of all that match. It lists the whole
// namespace with metadata and without embeddings, from the snapshot the pages
// of one listing share, so each vector counts once; the count the node keeps
// for a namespace includes every stored version. The node's own metadata
// search is not used: it answers in no fixed order and starts again at the
// first match when the offset passes the end.
//
// The embeddings of a page are read by ID. When one of the vectors is gone or
// no longer matches by then, the namespace is listed again and the page is
// formed again, metadataPageTries times at most, so a page never has a hole.
func (n *nodeVectorStorage) ScanByMultipleFilters(ctx context.Context, namespace string, filters []interfaces.VectorMetadataFilter, opts *interfaces.VectorScanOptions) ([]*interfaces.VectorValue, uint64, error) {
	offset, limit, embeddings := 0, 0, true
	if opts != nil {
		offset, limit, embeddings = max(opts.Offset, 0), opts.Limit, opts.IncludeVectors
	}
	req := &qrdbtransport.ListVectorsRequest{Namespace: namespace, IncludeMetadata: true}
	for try := 1; try <= metadataPageTries; try++ {
		all, err := n.snapshots.read(ctx, n.vector(), req, 0, 0)
		if err != nil {
			var missing *qrdbtransport.NamespaceNotFoundError
			if errors.As(err, &missing) {
				return nil, 0, nil
			}
			return nil, 0, err
		}
		matches := matchingVectors(all, filters)
		page := offsetPage(matches, offset, limit)
		current := true
		switch {
		case embeddings:
			page, current, err = n.readMatches(ctx, namespace, page, filters)
		case offset == 0 && try == 1:
			// As in ScanNamespace: the first page of a listing is checked
			// against the stored vectors, because a write by another client
			// of the node can leave the snapshot in place.
			current, err = n.firstPageCurrent(ctx, namespace, page)
		}
		if err != nil {
			return nil, 0, err
		}
		if current {
			return nodeVectorDataToInterface(page), uint64(len(matches)), nil
		}
		if err := n.snapshots.forget(ctx, req); err != nil {
			return nil, 0, err
		}
	}
	return nil, 0, fmt.Errorf("%w: namespace %q", errVectorPageChanged, namespace)
}

// matchingVectors returns the vectors of all that match every filter, in the
// order of all, which it does not modify.
func matchingVectors(all []*qrdbtransport.VectorData, filters []interfaces.VectorMetadataFilter) []*qrdbtransport.VectorData {
	if len(filters) == 0 {
		return all
	}
	var matches []*qrdbtransport.VectorData
	for _, v := range all {
		if matchesFilters(v.Metadata, filters) {
			matches = append(matches, v)
		}
	}
	return matches
}

// matchesFilters reports whether metadata has the field of every filter with
// an equal value, compared as strings. A missing field does not match.
func matchesFilters(metadata map[string]interface{}, filters []interfaces.VectorMetadataFilter) bool {
	for _, f := range filters {
		value, ok := metadata[f.Field]
		if !ok || fmt.Sprintf("%v", value) != fmt.Sprintf("%v", f.Value) {
			return false
		}
	}
	return true
}

// readMatches reads each vector of page with its embedding, and returns them
// as they are stored now. It reports false when one is gone or no longer
// matches filters. page is shared with the snapshot and is not modified.
func (n *nodeVectorStorage) readMatches(ctx context.Context, namespace string, page []*qrdbtransport.VectorData, filters []interfaces.VectorMetadataFilter) ([]*qrdbtransport.VectorData, bool, error) {
	vectors := make([]*qrdbtransport.VectorData, 0, len(page))
	for _, listed := range page {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		v, err := n.vector().GetVector(ctx, &qrdbtransport.GetVectorRequest{
			Namespace:       namespace,
			ID:              listed.ID,
			IncludeVector:   true,
			IncludeMetadata: true,
		})
		if err != nil {
			if isStoredVectorGone(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if v == nil || !v.Found || v.ID != listed.ID || !matchesFilters(v.Metadata, filters) {
			return nil, false, nil
		}
		vectors = append(vectors, &qrdbtransport.VectorData{
			ID:        v.ID,
			Vector:    v.Vector,
			Metadata:  v.Metadata,
			Version:   v.Version,
			CreatedAt: v.CreatedAt,
			UpdatedAt: v.UpdatedAt,
		})
	}
	return vectors, true, nil
}

// firstPageCurrent reports whether the vectors of page are still stored as
// they were listed. A failed point read counts as a change: the fresh listing
// that follows reports a real storage error itself.
func (n *nodeVectorStorage) firstPageCurrent(ctx context.Context, namespace string, page []*qrdbtransport.VectorData) (bool, error) {
	ok, err := verifyScannedVectors(ctx, n.vector(), namespace, page)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	return err == nil && ok, nil
}

// isStoredVectorGone reports whether a point read failed because the vector,
// or its namespace, no longer exists.
func isStoredVectorGone(err error) bool {
	var vector *qrdbtransport.VectorNotFoundError
	var namespace *qrdbtransport.NamespaceNotFoundError
	return errors.As(err, &vector) || errors.As(err, &namespace) || isVectorNotFound(err)
}

// GetStats returns storage statistics for a namespace via the node transport.
func (n *nodeVectorStorage) GetStats(ctx context.Context, namespace string) (*interfaces.VectorStorageStats, error) {
	resp, err := n.vector().GetIndexStats(ctx, &qrdbtransport.GetIndexStatsRequest{
		Namespace: namespace,
	})
	if err != nil {
		return nil, err
	}
	return &interfaces.VectorStorageStats{
		VectorCount:      resp.VectorCount,
		SizeBytes:        resp.IndexSizeBytes,
		IndexSizeBytes:   resp.IndexSizeBytes,
		MemoryUsageBytes: resp.MemoryUsageBytes,
	}, nil
}

// Compact compacts a namespace via the node transport and returns once storage
// compaction has finished. It asks qrdb for a synchronous compaction: the
// service already runs Compact in its own background job, which marks the job
// completed when Compact returns, so a storage failure must surface here.
func (n *nodeVectorStorage) Compact(ctx context.Context, namespace string) error {
	resp, err := n.vector().CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{
		Namespace: namespace,
		Async:     false,
	})
	if err != nil {
		return err
	}
	if resp == nil {
		return fmt.Errorf("compact namespace %q: no response from storage", namespace)
	}
	if !resp.Success {
		return fmt.Errorf("compact namespace %q: storage reported the compaction did not succeed", namespace)
	}
	return nil
}

// Close is a no-op: the node owns the underlying vector storage lifecycle.
func (n *nodeVectorStorage) Close() error { return nil }

// nodeNamespaceInfoToInterface converts a qrdb transport NamespaceInfo to
// a quicbaas interfaces.VectorNamespaceInfo.
func nodeNamespaceInfoToInterface(ns *qrdbtransport.NamespaceInfo) interfaces.VectorNamespaceInfo {
	if ns == nil {
		return interfaces.VectorNamespaceInfo{}
	}
	return interfaces.VectorNamespaceInfo{
		Name:           ns.Namespace,
		Dimension:      ns.Dimension,
		VectorCount:    ns.VectorCount,
		DistanceMetric: ns.DistanceMetric,
		IndexType:      ns.IndexType,
		IndexConfig:    ns.IndexConfig,
		Metadata:       ns.Metadata,
		CreatedAt:      ns.CreatedAt,
		UpdatedAt:      ns.UpdatedAt,
	}
}

// nodeVectorDataToInterface converts a slice of qrdb transport VectorData
// to quicbaas interfaces.VectorValue slices.
func nodeVectorDataToInterface(vecs []*qrdbtransport.VectorData) []*interfaces.VectorValue {
	result := make([]*interfaces.VectorValue, 0, len(vecs))
	for _, v := range vecs {
		if v == nil {
			continue
		}
		meta := make(map[string]string, len(v.Metadata))
		for k, mv := range v.Metadata {
			meta[k] = fmt.Sprintf("%v", mv)
		}
		result = append(result, &interfaces.VectorValue{
			ID:        v.ID,
			Embedding: v.Vector,
			Metadata:  meta,
			Version:   v.Version,
			CreatedAt: v.CreatedAt,
			UpdatedAt: v.UpdatedAt,
		})
	}
	return result
}
