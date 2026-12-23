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
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// fakeStager is a fakeOCIBackend that stages upload chunks itself.
type fakeStager struct {
	*fakeOCIBackend
	mu    sync.Mutex
	parts map[string]map[int][]byte
}

func newFakeStager() *fakeStager {
	return &fakeStager{fakeOCIBackend: newFakeOCIBackend(), parts: make(map[string]map[int][]byte)}
}

func (f *fakeStager) StageUploadPart(_ context.Context, id string, index int, part []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.parts[id] == nil {
		f.parts[id] = make(map[int][]byte)
	}
	f.parts[id][index] = bytes.Clone(part)
	return nil
}

func (f *fakeStager) CommitUpload(ctx context.Context, name, id string, parts int, digest string, _ int64) error {
	f.mu.Lock()
	var content []byte
	for i := 0; i < parts; i++ {
		content = append(content, f.parts[id][i]...)
	}
	f.mu.Unlock()
	return f.PutBlob(ctx, name, digest, content)
}

func (f *fakeStager) DiscardUpload(_ context.Context, id string, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.parts, id)
	return nil
}

func (f *fakeStager) ListUploads(context.Context) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uploads := make(map[string]int, len(f.parts))
	for id, parts := range f.parts {
		for i := range parts {
			uploads[id] = max(uploads[id], i+1)
		}
	}
	return uploads, nil
}

func (f *fakeStager) staged(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.parts[id]) > 0
}

func newStagedHandlers(t *testing.T, limits OCIDistLimits) (*OCIDistHandlers, *fakeStager, *mux.Router) {
	t.Helper()
	stager := newFakeStager()
	h := NewOCIDistHandlers(slog.Default(), stager, limits)
	require.NotNil(t, h.stager)
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())
	return h, stager, root
}

// TestOCIDist_StagedBytesAreBoundedPerNamespace checks that the bytes
// staged across one namespace's open uploads are capped at MaxStagedBytes:
// a chunk past the cap is refused with 429 without ending its upload, another
// namespace is not charged, and the bytes of an upload that ends (cancelled,
// committed or monolithic) are returned.
func TestOCIDist_StagedBytesAreBoundedPerNamespace(t *testing.T) {
	h, _, root := newStagedHandlers(t, OCIDistLimits{MaxStagedBytes: 10, SessionIdle: time.Minute})

	first := startUploadFor(t, root, "t1/web")
	rec := do(root, http.MethodPatch, "/v2/t1/web/blobs/uploads/"+first, []byte("12345678"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	second := startUploadFor(t, root, "t1/api")
	rec = do(root, http.MethodPatch, "/v2/t1/api/blobs/uploads/"+second, []byte("abcd"), nil)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	rec = do(root, http.MethodPost, "/v2/t1/api/blobs/uploads/?digest="+sha256Of([]byte("abcd")), []byte("abcd"), nil)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, "a monolithic upload is charged too: %s", rec.Body.String())

	other := startUploadFor(t, root, "t2/web")
	rec = do(root, http.MethodPatch, "/v2/t2/web/blobs/uploads/"+other, []byte("12345678"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code, "another namespace is not charged: %s", rec.Body.String())

	// Cancelling the first upload returns its bytes; the refused upload
	// is still open and resumes.
	rec = do(root, http.MethodDelete, "/v2/t1/web/blobs/uploads/"+first, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = do(root, http.MethodPatch, "/v2/t1/api/blobs/uploads/"+second, []byte("abcd"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())

	// Committing it returns its bytes as well.
	rec = do(root, http.MethodPut, "/v2/t1/api/blobs/uploads/"+second+"?digest="+sha256Of([]byte("abcd")), nil, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = do(root, http.MethodPost, "/v2/t1/api/blobs/uploads/?digest="+sha256Of([]byte("0123456789")), []byte("0123456789"), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	h.stagedMu.Lock()
	defer h.stagedMu.Unlock()
	assert.Equal(t, map[string]int64{"t2": 8}, h.staged)
}

// TestOCIDist_SweepDiscardsOrphanedUploadParts checks that the parts of an
// upload no session owns, as a node that restarted with uploads open
// leaves them, are deleted by the second orphan sweep that finds them
// unchanged, while the parts of an open upload, and of an orphan that
// staged a part between the sweeps, are kept.
func TestOCIDist_SweepDiscardsOrphanedUploadParts(t *testing.T) {
	h, stager, root := newStagedHandlers(t, OCIDistLimits{SessionIdle: time.Minute})
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	ctx := context.Background()
	const abandoned = "0123456789abcdef0123456789abcdef"
	const growing = "fedcba9876543210fedcba9876543210"
	// The upload start runs a sweep of its own, before the orphans exist.
	open := startUploadFor(t, root, "t1/web")
	rec := do(root, http.MethodPatch, "/v2/t1/web/blobs/uploads/"+open, []byte("open upload"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.NoError(t, stager.StageUploadPart(ctx, abandoned, 0, []byte("left behind")))
	require.NoError(t, stager.StageUploadPart(ctx, growing, 0, []byte("still arriving")))

	assert.Equal(t, 0, h.sweepOrphans(ctx), "the first sweep only records the unowned uploads")
	require.True(t, stager.staged(abandoned))

	// One idle window later another node may still hold the session.
	now = now.Add(time.Minute)
	assert.Equal(t, 0, h.sweepOrphans(ctx), "parts unchanged for one idle window were discarded")
	require.True(t, stager.staged(abandoned))

	require.NoError(t, stager.StageUploadPart(ctx, growing, 1, []byte(" more")))
	now = now.Add(time.Minute)
	assert.Equal(t, 1, h.sweepOrphans(ctx))
	assert.False(t, stager.staged(abandoned), "an upload no session owns kept its parts")
	assert.True(t, stager.staged(growing), "an upload that staged a part between sweeps was discarded")
	assert.True(t, stager.staged(open), "an open upload's parts were discarded")
}

// TestOCIDist_OrphanSweepRunsOnUploadStarts checks that upload starts run
// the orphan sweep at most once per SessionIdle, so parts left by a
// restart are gone once the idle window has passed twice.
func TestOCIDist_OrphanSweepRunsOnUploadStarts(t *testing.T) {
	h, stager, root := newStagedHandlers(t, OCIDistLimits{SessionIdle: time.Minute})
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	const abandoned = "0123456789abcdef0123456789abcdef"
	require.NoError(t, stager.StageUploadPart(context.Background(), abandoned, 0, []byte("left behind")))

	startUploadFor(t, root, "t1/web")
	startUploadFor(t, root, "t1/web")
	require.True(t, stager.staged(abandoned), "a sweep inside the idle window discarded parts")

	now = now.Add(time.Minute)
	startUploadFor(t, root, "t1/web")
	require.True(t, stager.staged(abandoned), "parts unchanged for one idle window were discarded")

	now = now.Add(time.Minute)
	startUploadFor(t, root, "t1/web")
	assert.False(t, stager.staged(abandoned), "orphaned parts survived two idle windows")
}

// BenchmarkStagedSessionHashing measures hashing a staged chunk under
// every accepted digest algorithm, as newSession's hashes do, against
// hashing it under SHA-256 alone.
func BenchmarkStagedSessionHashing(b *testing.B) {
	chunk := bytes.Repeat([]byte{0xa5}, 1<<20)
	b.Run("all-algorithms", func(b *testing.B) {
		h := &OCIDistHandlers{stager: newFakeStager(), now: time.Now}
		sess := h.newSession("t1/web")
		b.SetBytes(int64(len(chunk)))
		for i := 0; i < b.N; i++ {
			for _, hh := range sess.hashes {
				hh.Write(chunk)
			}
		}
	})
	b.Run("sha256", func(b *testing.B) {
		hh, err := ociregistry.NewDigestHash("sha256")
		require.NoError(b, err)
		b.SetBytes(int64(len(chunk)))
		for i := 0; i < b.N; i++ {
			hh.Write(chunk)
		}
	})
}
