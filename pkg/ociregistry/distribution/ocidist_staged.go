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
}

// newSession returns an open upload in repository name. When the backend
// stages chunks, the session hashes the bytes as they arrive under every
// accepted digest algorithm, so the digest the commit claims is checked
// without reading the blob back.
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
	if err != nil && !errors.As(err, &mismatch) {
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
	defer h.discardStaged(context.WithoutCancel(ctx), uuid, parts)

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

// discardStaged deletes the parts staged for upload uuid. A failure is
// logged: the upload is over either way.
func (h *OCIDistHandlers) discardStaged(ctx context.Context, uuid string, parts int) {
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
	if err := h.stageBody(ctx, w, r, id, sess); err != nil {
		h.discardStaged(context.WithoutCancel(ctx), id, sess.parts)
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	sess.released = true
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
