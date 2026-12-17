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

package distribution

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// OCIDistUploadStager is an optional OCIDistBackend capability. A backend
// that implements it stores the chunks of an open blob upload itself, so
// the handlers hold only the chunk being received in memory:
// MaxInFlightBytes then bounds the bytes being received, not the size of
// the uploads that are open, and a blob larger than it can be pushed.
type OCIDistUploadStager interface {
	// StageUploadPart stores chunk index of upload uploadID.
	StageUploadPart(ctx context.Context, uploadID string, index int, part []byte) error
	// CommitUpload streams the parts of uploadID, in order, into the blob
	// digest names, size bytes long, in repository name.
	CommitUpload(ctx context.Context, name, uploadID string, parts int, digest string, size int64) error
	// DiscardUpload deletes the parts of uploadID.
	DiscardUpload(ctx context.Context, uploadID string, parts int) error
	// ListUploads returns every upload with parts staged, by upload ID,
	// with the parts count DiscardUpload takes. It finds the parts of
	// uploads no open session owns, such as those of a restarted node.
	ListUploads(ctx context.Context) (map[string]int, error)
}

// newSession returns an open upload in repository name. When the backend
// stages chunks, the session hashes the bytes as they arrive under every
// accepted digest algorithm, so the digest the commit claims is checked
// without reading the blob back. The digest is named only by the closing
// PUT, so each chunk is hashed under SHA-256 and SHA-512 alike. Where
// the CPU accelerates SHA-256 and not SHA-512 this costs about three to
// four times one SHA-256 pass per staged byte (on the order of 500 MB/s a
// core; BenchmarkStagedSessionHashing measures it), in exchange for not
// reading the staged parts back from the object store at commit.
func (h *OCIDistHandlers) newSession(name string) *uploadSession {
	sess := &uploadSession{name: name, lastActive: h.now()}
	if h.stager != nil {
		sess.hashes = make(map[string]hash.Hash)
		for _, algorithm := range ociregistry.DigestAlgorithms() {
			if hh, err := ociregistry.NewDigestHash(algorithm); err == nil {
				sess.hashes[algorithm] = hh
			}
		}
	}
	return sess
}

// appendTo adds chunk to the open upload uuid: staged with the backend
// when it stages chunks, buffered otherwise. It returns the upload's
// length.
func (h *OCIDistHandlers) appendTo(ctx context.Context, uuid string, sess *uploadSession, chunk []byte, res *inFlightReservation, rng chunkRange) (int, error) {
	if h.stager == nil {
		return h.appendReserved(uuid, sess, chunk, res, rng)
	}
	n, err := h.appendStaged(ctx, uuid, sess, chunk, rng)
	var mismatch *RangeMismatchError
	var stagedFull *StagedBytesSaturatedError
	if err != nil && !errors.As(err, &mismatch) && !errors.As(err, &stagedFull) {
		// An upload that went over the blob cap, or whose chunk the
		// backend did not store, is over: its parts are discarded.
		h.releaseSession(uuid, sess)
	}
	return n, err
}

// appendStaged stores chunk as the upload's next part and hashes it. The
// part index is counted before the backend is called, so a part the
// backend stored before failing is discarded with the rest.
func (h *OCIDistHandlers) appendStaged(ctx context.Context, uuid string, sess *uploadSession, chunk []byte, rng chunkRange) (int, error) {
	n := int64(len(chunk))
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.released {
		return 0, &UploadUnknownError{}
	}
	if rng.set && (rng.start != sess.size || rng.end-rng.start+1 != n) {
		return 0, &RangeMismatchError{Current: int(sess.size)}
	}
	if sess.size+n > h.limits.MaxBlobBytes {
		return 0, &UploadTooLargeError{Limit: h.limits.MaxBlobBytes}
	}
	if n == 0 {
		sess.lastActive = h.now()
		return int(sess.size), nil
	}
	// The chunk is counted against its namespace before it is staged; a
	// namespace at its cap is refused without ending the upload, which
	// may resume once the namespace's other uploads end.
	if err := h.chargeStaged(sess, n); err != nil {
		return 0, err
	}
	index := sess.parts
	sess.parts++
	if err := h.stager.StageUploadPart(ctx, uuid, index, chunk); err != nil {
		return 0, err
	}
	for _, hh := range sess.hashes {
		hh.Write(chunk)
	}
	sess.size += n
	sess.lastActive = h.now()
	return int(sess.size), nil
}

// commitStaged checks the claimed digest against the hash of the staged
// bytes, has the backend stream the parts into the blob, and discards the
// parts whatever the outcome. The session must already be taken.
func (h *OCIDistHandlers) commitStaged(ctx context.Context, uuid string, sess *uploadSession, digest string) error {
	sess.mu.Lock()
	parts, size, hashes := sess.parts, sess.size, sess.hashes
	sess.mu.Unlock()
	defer h.discardStaged(context.WithoutCancel(ctx), uuid, sess)

	algorithm, _, err := ociregistry.ParseDigest(digest)
	if err != nil {
		return err
	}
	hh, ok := hashes[algorithm]
	if !ok {
		return ociregistry.InvalidDigestError{Digest: digest, Reason: "unsupported digest algorithm " + algorithm}
	}
	if got := algorithm + ":" + hex.EncodeToString(hh.Sum(nil)); got != digest {
		return &DigestMismatchError{Claimed: digest, Computed: got}
	}
	return h.stager.CommitUpload(ctx, sess.name, uuid, parts, digest, size)
}

// discardStaged deletes the parts staged for upload uuid and returns the
// bytes sess held against its namespace. A failure to delete is logged:
// the upload is over either way, and the orphan sweep finds the parts.
func (h *OCIDistHandlers) discardStaged(ctx context.Context, uuid string, sess *uploadSession) {
	sess.mu.Lock()
	parts, charged := sess.parts, sess.charged
	sess.charged = 0
	sess.mu.Unlock()
	h.unchargeStaged(sess.name, charged)
	if h.stager == nil || parts == 0 {
		return
	}
	if err := h.stager.DiscardUpload(ctx, uuid, parts); err != nil {
		h.logger.Warn("registry upload parts not discarded", "upload", uuid, "parts", parts, "error", err)
	}
}

// startStagedMonolithic stores a blob sent whole in the POST body. The
// body is staged in pieces of at most MaxChunkBytes, each counted in
// flight only while it is received, then committed like a chunked upload.
func (h *OCIDistHandlers) startStagedMonolithic(w http.ResponseWriter, r *http.Request, name, digest string) {
	id, err := newUploadID()
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	sess := h.newSession(name)
	ctx := r.Context()
	h.monolithic.Store(id, struct{}{})
	defer h.monolithic.Delete(id)
	if err := h.stageBody(ctx, w, r, id, sess); err != nil {
		h.discardStaged(context.WithoutCancel(ctx), id, sess)
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	sess.mu.Lock()
	sess.released = true
	sess.mu.Unlock()
	if err := h.commitStaged(ctx, id, sess, digest); err != nil {
		h.writeCommitError(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/%s", name, digest))
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusCreated)
}

// stageBody reads the request body in pieces of at most MaxChunkBytes and
// stages each as the next part of upload id.
func (h *OCIDistHandlers) stageBody(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, sess *uploadSession) error {
	body := http.MaxBytesReader(w, r.Body, h.limits.MaxBlobBytes)
	for {
		n := h.limits.MaxChunkBytes
		if r.ContentLength >= 0 {
			n = min(n, r.ContentLength-sess.size)
		}
		if n <= 0 {
			return nil
		}
		res, err := h.reserveBytes(n)
		if err != nil {
			return err
		}
		piece := make([]byte, n)
		got, rerr := io.ReadFull(body, piece)
		if got > 0 {
			_, err = h.appendStaged(ctx, id, sess, piece[:got], chunkRange{})
		}
		res.release()
		if err != nil {
			return err
		}
		switch {
		case rerr == nil:
		case errors.Is(rerr, io.EOF), errors.Is(rerr, io.ErrUnexpectedEOF):
			return nil
		default:
			var tooLarge *http.MaxBytesError
			if errors.As(rerr, &tooLarge) {
				return &UploadTooLargeError{Limit: h.limits.MaxBlobBytes}
			}
			return rerr
		}
	}
}

// repositoryNamespace is the first segment of repository name: the unit
// staged bytes are counted in. On a node it is the workload's tenant.
func repositoryNamespace(name string) string {
	ns, _, _ := strings.Cut(name, "/")
	return ns
}

// chargeStaged counts n more bytes of sess, whose lock the caller holds,
// against its namespace, or refuses them with a StagedBytesSaturatedError
// when that would pass MaxStagedBytes.
func (h *OCIDistHandlers) chargeStaged(sess *uploadSession, n int64) error {
	ns := repositoryNamespace(sess.name)
	h.stagedMu.Lock()
	defer h.stagedMu.Unlock()
	if h.staged[ns]+n > h.limits.MaxStagedBytes {
		return &StagedBytesSaturatedError{Namespace: ns, Limit: h.limits.MaxStagedBytes}
	}
	if h.staged == nil {
		h.staged = make(map[string]int64)
	}
	h.staged[ns] += n
	sess.charged += n
	return nil
}

// unchargeStaged returns n bytes of an upload in repository name to its
// namespace.
func (h *OCIDistHandlers) unchargeStaged(name string, n int64) {
	if n == 0 {
		return
	}
	ns := repositoryNamespace(name)
	h.stagedMu.Lock()
	defer h.stagedMu.Unlock()
	if h.staged[ns] -= n; h.staged[ns] <= 0 {
		delete(h.staged, ns)
	}
}

// StagedBytesSaturatedError is returned when a chunk would take the bytes
// staged across a namespace's open uploads past MaxStagedBytes.
type StagedBytesSaturatedError struct {
	Namespace string
	Limit     int64
}

// Error implements the error interface.
func (e *StagedBytesSaturatedError) Error() string {
	return fmt.Sprintf("open uploads in %q exceed the %d staged byte limit; retry later", e.Namespace, e.Limit)
}

// sweepOrphansDue runs an orphan sweep when SessionIdle has passed since
// the last; the first upload start of a process runs one at once.
// Concurrent callers run it at most once.
func (h *OCIDistHandlers) sweepOrphansDue(ctx context.Context) {
	if h.stager == nil {
		return
	}
	now := h.now().UnixNano()
	last := h.lastOrphanSweep.Load()
	if last != 0 && now-last < int64(h.limits.SessionIdle) {
		return
	}
	if !h.lastOrphanSweep.CompareAndSwap(last, now) {
		return
	}
	h.sweepOrphans(ctx)
}

// sweepOrphans deletes the staged parts of uploads that no session owns,
// such as those a node held open when it stopped, and reports how many
// uploads it discarded. Parts are deleted only when sweeps find their
// upload without a session here and with the same parts count for at
// least orphanMargin idle windows: a live upload, on this node or on
// another sharing the object store, stages a part within one window, and
// one more covers a session the other node has not yet evicted.
func (h *OCIDistHandlers) sweepOrphans(ctx context.Context) int {
	if h.stager == nil {
		return 0
	}
	h.orphanMu.Lock()
	defer h.orphanMu.Unlock()
	uploads, err := h.stager.ListUploads(ctx)
	if err != nil {
		h.logger.Warn("registry upload parts not swept", "error", err)
		return 0
	}
	now := h.now()
	unowned := make(map[string]orphanSighting, len(uploads))
	discarded := 0
	for id, parts := range uploads {
		if h.ownsUpload(id) {
			continue
		}
		seen, ok := h.orphans[id]
		if !ok || seen.parts != parts {
			unowned[id] = orphanSighting{parts: parts, since: now}
			continue
		}
		if now.Sub(seen.since) < orphanMargin*h.limits.SessionIdle {
			unowned[id] = seen
			continue
		}
		if err := h.stager.DiscardUpload(ctx, id, parts); err != nil {
			h.logger.Warn("orphaned registry upload parts not discarded", "upload", id, "parts", parts, "error", err)
			unowned[id] = seen
			continue
		}
		discarded++
	}
	h.orphans = unowned
	return discarded
}

// orphanMargin is how many idle windows an unowned upload's parts must stay
// unchanged before a sweep discards them. Another node evicts its idle
// sessions only when an upload starts there, so a session can outlive one
// window there; the second window is the margin for it.
const orphanMargin = 2

// orphanSighting is an unowned upload an orphan sweep found: its parts
// count, and when a sweep first saw it with that count.
type orphanSighting struct {
	parts int
	since time.Time
}

// ownsUpload reports whether upload id is open on this handler, chunked
// or monolithic.
func (h *OCIDistHandlers) ownsUpload(id string) bool {
	if _, ok := h.uploads.Load(id); ok {
		return true
	}
	_, ok := h.monolithic.Load(id)
	return ok
}
