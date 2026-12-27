// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// fakeOCIBackend is an in-memory OCIDistBackend for handler tests.
// blobRepoKey keys the fake's blobs by repository and digest, as the real
// backend does: a blob is visible only in a repository it was pushed to.
func blobRepoKey(name, digest string) string { return name + "@" + digest }

type fakeOCIBackend struct {
	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string]fakeManifest
	failPut   error
	failGet   error // returned by every blob and manifest lookup
	failList  error
	// onPutBlob, when set, runs at the start of every PutBlob.
	onPutBlob func(digest string, content []byte)
}

type fakeManifest struct {
	mediaType string
	content   []byte
}

func newFakeOCIBackend() *fakeOCIBackend {
	return &fakeOCIBackend{
		blobs:     map[string][]byte{},
		manifests: map[string]fakeManifest{},
	}
}

func (f *fakeOCIBackend) PutBlob(_ context.Context, name, digest string, content []byte) error {
	if f.onPutBlob != nil {
		f.onPutBlob(digest, content)
	}
	if f.failPut != nil {
		return f.failPut
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blobs[blobRepoKey(name, digest)] = append([]byte(nil), content...)
	return nil
}

func (f *fakeOCIBackend) GetBlob(_ context.Context, name, digest string) ([]byte, error) {
	if err := f.failGet; err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.blobs[blobRepoKey(name, digest)]
	if !ok {
		return nil, ociregistry.BlobNotFoundError{Digest: digest}
	}
	return b, nil
}

func (f *fakeOCIBackend) BlobExists(_ context.Context, name, digest string) (bool, error) {
	if err := f.failGet; err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.blobs[blobRepoKey(name, digest)]
	return ok, nil
}

func (f *fakeOCIBackend) BlobSize(_ context.Context, name, digest string) (int64, error) {
	if err := f.failGet; err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.blobs[blobRepoKey(name, digest)]
	if !ok {
		return 0, ociregistry.BlobNotFoundError{Digest: digest}
	}
	return int64(len(b)), nil
}

func (f *fakeOCIBackend) PutManifest(_ context.Context, name, reference, mediaType string, content []byte) (string, error) {
	if f.failPut != nil {
		return "", f.failPut
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manifests[name+":"+reference] = fakeManifest{mediaType: mediaType, content: content}
	return manifestDigest(reference, content), nil
}

func (f *fakeOCIBackend) GetManifest(_ context.Context, name, reference string) (string, []byte, error) {
	if err := f.failGet; err != nil {
		return "", nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.manifests[name+":"+reference]
	if !ok {
		return "", nil, ociregistry.ManifestNotFoundError{Reference: name + ":" + reference}
	}
	return m.mediaType, m.content, nil
}

func (f *fakeOCIBackend) DeleteManifest(_ context.Context, name, reference string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.manifests[name+":"+reference]; !ok {
		return ociregistry.ManifestNotFoundError{Reference: name + ":" + reference}
	}
	delete(f.manifests, name+":"+reference)
	return nil
}

func (f *fakeOCIBackend) ListRepositories(_ context.Context, _ int) ([]string, error) {
	if f.failList != nil {
		return nil, f.failList
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for k := range f.manifests {
		name, _, _ := strings.Cut(k, ":")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, nil
}

func (f *fakeOCIBackend) ListTags(_ context.Context, name string) ([]string, error) {
	if f.failList != nil {
		return nil, f.failList
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.manifests {
		n, tag, _ := strings.Cut(k, ":")
		if n == name {
			out = append(out, tag)
		}
	}
	if len(out) == 0 {
		return nil, ociregistry.ImageNotFoundError{Reference: name}
	}
	return out, nil
}

func (f *fakeOCIBackend) ListReferrers(_ context.Context, name, digest, artifactType string) ([]ociregistry.Descriptor, error) {
	if f.failList != nil {
		return nil, f.failList
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	var out []ociregistry.Descriptor
	for k, m := range f.manifests {
		n, _, _ := strings.Cut(k, ":")
		if n != name {
			continue
		}
		var parsed ociregistry.ImageManifest
		if err := json.Unmarshal(m.content, &parsed); err != nil {
			continue
		}
		if parsed.Subject == nil || parsed.Subject.Digest != digest {
			continue
		}
		at := parsed.ArtifactType
		if at == "" {
			at = parsed.Config.MediaType
		}
		d := manifestDigest("", m.content)
		if seen[d] || (artifactType != "" && at != artifactType) {
			continue
		}
		seen[d] = true
		out = append(out, ociregistry.Descriptor{MediaType: m.mediaType, Digest: d, Size: int64(len(m.content)), ArtifactType: at})
	}
	return out, nil
}

// passGate is the identity gate: it admits everything, so handler tests
// exercise the handlers rather than the gate.
func passGate(next http.Handler) http.Handler { return next }

// denyGate refuses everything with 401, standing in for the operator chain.
func denyGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
}

// recordingGate counts the requests that pass through it so a test can
// prove which gate a route is mounted behind.
type recordingGate struct {
	hits int
}

func (g *recordingGate) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.hits++
		next.ServeHTTP(w, r)
	})
}

func newTestRouter(t *testing.T, backend OCIDistBackend, gates OCIDistGates, limits OCIDistLimits) *mux.Router {
	t.Helper()
	root := mux.NewRouter()
	require.NoError(t, RegisterOCIDistRoutes(root, slog.Default(), backend, gates, limits))
	return root
}

func openGates() OCIDistGates {
	return OCIDistGates{Read: passGate, Write: passGate}
}

func do(router http.Handler, method, target string, body []byte, header map[string]string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// backendSentinel is error text a backend failure carries that must never
// reach a client.
const backendSentinel = "sentinel: /var/lib/registry/objects unreachable"

func TestCatalog_BackendErrorIsNotLeaked(t *testing.T) {
	backend := newFakeOCIBackend()
	backend.failList = errors.New(backendSentinel)
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})

	rec := do(router, http.MethodGet, "/v2/_catalog", nil, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), `"UNKNOWN"`)
	require.NotContains(t, rec.Body.String(), backendSentinel)
}

func TestListTags_BackendErrorIsNotLeaked(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})

	rec := do(router, http.MethodGet, "/v2/apps/missing/tags/list", nil, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "NAME_UNKNOWN")

	backend.failList = errors.New(backendSentinel)
	rec = do(router, http.MethodGet, "/v2/apps/web/tags/list", nil, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), `"UNKNOWN"`)
	require.NotContains(t, rec.Body.String(), backendSentinel)
}

func TestListReferrers_BackendErrorIsNotLeaked(t *testing.T) {
	backend := newFakeOCIBackend()
	backend.failList = errors.New(backendSentinel)
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})

	digest := "sha256:" + strings.Repeat("ab", 32)
	rec := do(router, http.MethodGet, "/v2/apps/web/referrers/"+digest, nil, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), `"UNKNOWN"`)
	require.NotContains(t, rec.Body.String(), backendSentinel)
}

func sha256Of(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestRegisterOCIDistRoutes_RefusesNilBackend(t *testing.T) {
	err := RegisterOCIDistRoutes(mux.NewRouter(), slog.Default(), nil, openGates(), OCIDistLimits{})
	var want *OCIDistBackendRequiredError
	require.True(t, errors.As(err, &want), "got %v", err)
}

func TestRegisterOCIDistRoutes_RefusesMissingGate(t *testing.T) {
	cases := map[string]OCIDistGates{
		"no read gate":  {Write: passGate},
		"no write gate": {Read: passGate},
		"no gates":      {},
	}
	for name, gates := range cases {
		t.Run(name, func(t *testing.T) {
			err := RegisterOCIDistRoutes(mux.NewRouter(), slog.Default(), newFakeOCIBackend(), gates, OCIDistLimits{})
			var want *OCIDistGateRequiredError
			require.True(t, errors.As(err, &want), "got %v", err)
		})
	}
}

// TestRegisterOCIDistRoutes_EveryRouteIsBehindAGate walks the mounted table
// and proves each route answers through the read or the write gate — a
// route reachable through neither is the defect this issue is about.
func TestRegisterOCIDistRoutes_EveryRouteIsBehindAGate(t *testing.T) {
	router := newTestRouter(t, newFakeOCIBackend(), OCIDistGates{Read: denyGate, Write: denyGate}, OCIDistLimits{})

	var routes []string
	err := router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		tmpl, err := route.GetPathTemplate()
		if err != nil {
			return nil
		}
		methods, err := route.GetMethods()
		if err != nil {
			return nil
		}
		for _, m := range methods {
			routes = append(routes, m+" "+tmpl)
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, routes)

	for _, route := range routes {
		method, tmpl, _ := strings.Cut(route, " ")
		target := strings.NewReplacer(
			"{name:.+}", "library/alpine",
			"{reference}", "latest",
			"{uuid}", "0123456789abcdef0123456789abcdef",
			"{digest}", sha256Of([]byte("x")),
		).Replace(tmpl)
		rec := do(router, method, target, []byte("x"), nil)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s reached its handler without passing a gate", route)
	}
}

// TestRegisterOCIDistRoutes_ReadAndWriteAreSplit proves pulls go through the
// read gate and pushes and deletes through the write gate.
func TestRegisterOCIDistRoutes_ReadAndWriteAreSplit(t *testing.T) {
	read := &recordingGate{}
	write := &recordingGate{}
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, OCIDistGates{Read: read.wrap, Write: write.wrap}, OCIDistLimits{})

	manifest := []byte(`{"schemaVersion":2}`)
	rec := do(router, http.MethodPut, "/v2/library/alpine/manifests/latest", manifest,
		map[string]string{"Content-Type": defaultManifestMediaType})
	require.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, 0, read.hits)
	assert.Equal(t, 1, write.hits)

	rec = do(router, http.MethodGet, "/v2/library/alpine/manifests/latest", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, read.hits)
	assert.Equal(t, 1, write.hits)

	rec = do(router, http.MethodDelete, "/v2/library/alpine/manifests/latest", nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, 2, write.hits)

	rec = do(router, http.MethodGet, "/v2/", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = do(router, http.MethodGet, "/v2/_catalog", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 3, read.hits)
}

func TestOCIDist_VersionCheck(t *testing.T) {
	router := newTestRouter(t, newFakeOCIBackend(), openGates(), OCIDistLimits{})
	rec := do(router, http.MethodGet, "/v2/", nil, nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "registry/2.0", rec.Header().Get("Docker-Distribution-API-Version"))
}

func TestOCIDist_ManifestRoundTrip(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	manifest := []byte(`{"schemaVersion":2,"config":{}}`)

	rec := do(router, http.MethodPut, "/v2/apps/web/manifests/v1", manifest, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, manifestDigest("", manifest), rec.Header().Get("Docker-Content-Digest"))
	assert.Equal(t, "/v2/apps/web/manifests/v1", rec.Header().Get("Location"))

	rec = do(router, http.MethodHead, "/v2/apps/web/manifests/v1", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, defaultManifestMediaType, rec.Header().Get("Content-Type"))

	rec = do(router, http.MethodGet, "/v2/apps/web/manifests/v1", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, manifest, rec.Body.Bytes())
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))

	rec = do(router, http.MethodGet, "/v2/apps/web/tags/list", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var tags struct {
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tags))
	assert.Equal(t, "apps/web", tags.Name)
	assert.Equal(t, []string{"v1"}, tags.Tags)

	rec = do(router, http.MethodGet, "/v2/_catalog", nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"apps/web"`)

	rec = do(router, http.MethodDelete, "/v2/apps/web/manifests/v1", nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	rec = do(router, http.MethodGet, "/v2/apps/web/manifests/v1", nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// TestOCIDist_NameInvalid pins that a repository name outside the
// distribution-spec grammar answers 400 NAME_INVALID before the backend
// is reached: "repo:sha256" with a hex tag would alias a digest key.
func TestOCIDist_NameInvalid(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	manifest := []byte(`{"schemaVersion":2,"config":{}}`)

	rec := do(router, http.MethodPut, "/v2/repo:sha256/manifests/"+strings.Repeat("a", 64), manifest, nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"NAME_INVALID"`)
	backend.mu.Lock()
	assert.Empty(t, backend.manifests, "PutManifest must not be called")
	backend.mu.Unlock()

	for _, path := range []string{"/v2/Apps/tags/list", "/v2/a@b/manifests/v1", "/v2/a__b-/blobs/sha256:" + strings.Repeat("a", 64)} {
		rec = do(router, http.MethodGet, path, nil, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, path)
		assert.Contains(t, rec.Body.String(), `"NAME_INVALID"`, path)
	}
}

func TestOCIDist_ManifestErrors(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{MaxManifestBytes: 32})

	t.Run("unknown manifest", func(t *testing.T) {
		rec := do(router, http.MethodHead, "/v2/apps/web/manifests/missing", nil, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		rec = do(router, http.MethodDelete, "/v2/apps/web/manifests/missing", nil, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		rec = do(router, http.MethodGet, "/v2/nothing/tags/list", nil, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
	t.Run("rejected media type", func(t *testing.T) {
		rec := do(router, http.MethodPut, "/v2/apps/web/manifests/v1", []byte("<html>"),
			map[string]string{"Content-Type": "text/html"})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "MANIFEST_INVALID")
	})
	t.Run("oversized manifest is 413", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), 33)
		rec := do(router, http.MethodPut, "/v2/apps/web/manifests/v1", big, nil)
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		assert.Contains(t, rec.Body.String(), "MANIFEST_INVALID")
	})
	t.Run("backend failure is 500", func(t *testing.T) {
		backend.failPut = &MessageError{Msg: "disk full"}
		defer func() { backend.failPut = nil }()
		rec := do(router, http.MethodPut, "/v2/apps/web/manifests/v1", []byte(`{}`), nil)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})
	t.Run("catalog backend failure is 500", func(t *testing.T) {
		backend.failList = &MessageError{Msg: "storage offline"}
		defer func() { backend.failList = nil }()
		rec := do(router, http.MethodGet, "/v2/_catalog", nil, nil)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Contains(t, rec.Body.String(), "UNKNOWN")
		assert.NotContains(t, rec.Body.String(), "storage offline")
	})
}

func TestOCIDist_BlobMonolithicUpload(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	blob := []byte("layer-bytes")
	digest := sha256Of(blob)

	rec := do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digest, blob, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, "/v2/apps/web/blobs/"+digest, rec.Header().Get("Location"))

	rec = do(router, http.MethodHead, "/v2/apps/web/blobs/"+digest, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "11", rec.Header().Get("Content-Length"))

	rec = do(router, http.MethodGet, "/v2/apps/web/blobs/"+digest, nil, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, blob, rec.Body.Bytes())
	assert.Equal(t, "application/octet-stream", rec.Header().Get("Content-Type"))

	rec = do(router, http.MethodGet, "/v2/apps/web/blobs/"+sha256Of([]byte("other")), nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = do(router, http.MethodHead, "/v2/apps/web/blobs/"+sha256Of([]byte("other")), nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// TestOCIDist_BlobRangedGet: a single byte range is answered with 206 and
// Content-Range, so a client can pull a blob larger than one exchange in
// pieces; a range past the end is 416, and anything else reads the whole blob.
func TestOCIDist_BlobRangedGet(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	blob := []byte("0123456789")
	digest := sha256Of(blob)
	rec := do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+digest, blob, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	path := "/v2/apps/web/blobs/" + digest

	for _, tc := range []struct {
		rng, want, contentRange string
	}{
		{"bytes=0-3", "0123", "bytes 0-3/10"},
		{"bytes=4-9", "456789", "bytes 4-9/10"},
		{"bytes=8-20", "89", "bytes 8-9/10"},
		{"bytes=6-", "6789", "bytes 6-9/10"},
	} {
		rec = do(router, http.MethodGet, path, nil, map[string]string{"Range": tc.rng})
		require.Equal(t, http.StatusPartialContent, rec.Code, tc.rng)
		assert.Equal(t, tc.want, rec.Body.String(), tc.rng)
		assert.Equal(t, tc.contentRange, rec.Header().Get("Content-Range"), tc.rng)
		assert.Equal(t, strconv.Itoa(len(tc.want)), rec.Header().Get("Content-Length"), tc.rng)
	}

	rec = do(router, http.MethodGet, path, nil, map[string]string{"Range": "bytes=10-"})
	assert.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code)
	assert.Equal(t, "bytes */10", rec.Header().Get("Content-Range"))

	for _, rng := range []string{"", "bytes=0-1,4-5", "bytes=-3", "bytes=5-2", "items=0-1"} {
		rec = do(router, http.MethodGet, path, nil, map[string]string{"Range": rng})
		require.Equal(t, http.StatusOK, rec.Code, rng)
		assert.Equal(t, blob, rec.Body.Bytes(), rng)
		assert.Equal(t, "bytes", rec.Header().Get("Accept-Ranges"), rng)
	}

	empty := sha256Of(nil)
	rec = do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+empty, nil, nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	rec = do(router, http.MethodGet, "/v2/apps/web/blobs/"+empty, nil, map[string]string{"Range": "bytes=0-8388607"})
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.Bytes())
}

func TestOCIDist_BlobMonolithicDigestMismatch(t *testing.T) {
	router := newTestRouter(t, newFakeOCIBackend(), openGates(), OCIDistLimits{})
	rec := do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+sha256Of([]byte("not-it")), []byte("layer"), nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "DIGEST_INVALID")
}

// A backend failure while storing an uploaded blob is a server error with
// a fixed message on both the monolithic and the chunked path, not a 400
// DIGEST_INVALID carrying the backend's text (Codex round 15 P1).
func TestOCIDist_BlobCommitStorageFailureIs500(t *testing.T) {
	const sentinel = "backend disk full at /var/secret"
	backend := newFakeOCIBackend()
	backend.failPut = &MessageError{Msg: sentinel}
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	blob := []byte("layer")

	rec := do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+sha256Of(blob), blob, nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "DIGEST_INVALID")
	assert.NotContains(t, rec.Body.String(), sentinel)

	id := startUploadFor(t, router, "apps/web")
	rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, blob, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(blob), nil, nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "DIGEST_INVALID")
	assert.NotContains(t, rec.Body.String(), sentinel)

	// A real mismatch on the chunked path is still DIGEST_INVALID.
	backend.failPut = nil
	id = startUploadFor(t, router, "apps/web")
	rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, blob, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of([]byte("other")), nil, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "DIGEST_INVALID")
}

func startUploadFor(t *testing.T, router http.Handler, name string) string {
	t.Helper()
	rec := do(router, http.MethodPost, "/v2/"+name+"/blobs/uploads/", nil, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	id := rec.Header().Get("Docker-Upload-UUID")
	require.NotEmpty(t, id)
	assert.Equal(t, "/v2/"+name+"/blobs/uploads/"+id, rec.Header().Get("Location"))
	return id
}

func TestOCIDist_BlobChunkedUpload(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	id := startUploadFor(t, router, "apps/web")

	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("hello "), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, "0-5", rec.Header().Get("Range"))

	rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("wor"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, "0-8", rec.Header().Get("Range"))

	full := []byte("hello world")
	rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(full), []byte("ld"), nil)
	require.Equal(t, http.StatusCreated, rec.Code)
	assert.Equal(t, sha256Of(full), rec.Header().Get("Docker-Content-Digest"))

	got, err := backend.GetBlob(context.Background(), "apps/web", sha256Of(full))
	require.NoError(t, err)
	assert.Equal(t, full, got)

	// The session is released on commit: a second PUT is unknown.
	rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(full), nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// TestOCIDist_ChunkContentRange checks that a PATCH carrying
// Content-Range must continue the upload: a retried first chunk is 416
// and is not appended twice, in-order ranged chunks complete, and a
// malformed range is 400.
func TestOCIDist_ChunkContentRange(t *testing.T) {
	backend := newFakeOCIBackend()
	h, router := newLimitedHandlers(t, backend, OCIDistLimits{})
	id := startUploadFor(t, router, "apps/web")
	target := "/v2/apps/web/blobs/uploads/" + id
	bufLen := func() int {
		sess, ok := h.lookupUpload("apps/web", id)
		require.True(t, ok)
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return len(sess.buffer)
	}

	rec := do(router, http.MethodPatch, target, []byte("hello "), map[string]string{"Content-Range": "0-5"})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "0-5", rec.Header().Get("Range"))

	// The retried first chunk is refused and the buffer is unchanged.
	rec = do(router, http.MethodPatch, target, []byte("hello "), map[string]string{"Content-Range": "0-5"})
	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code, rec.Body.String())
	assert.Equal(t, "0-5", rec.Header().Get("Range"))
	assert.Equal(t, target, rec.Header().Get("Location"))
	assert.Equal(t, id, rec.Header().Get("Docker-Upload-UUID"))
	assert.Equal(t, 6, bufLen())
	assert.Equal(t, int64(6), h.inFlight.Load(), "a refused chunk must return its reservation")

	// A range whose length disagrees with the body is refused too.
	rec = do(router, http.MethodPatch, target, []byte("wor"), map[string]string{"Content-Range": "6-9"})
	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code, rec.Body.String())
	assert.Equal(t, 6, bufLen())

	for _, bad := range []string{"abc", "5", "6-", "-6", "9-6", "a-b", "-1-3"} {
		rec = do(router, http.MethodPatch, target, []byte("wor"), map[string]string{"Content-Range": bad})
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
		assert.Contains(t, rec.Body.String(), "BLOB_UPLOAD_INVALID", bad)
	}
	assert.Equal(t, 6, bufLen())

	rec = do(router, http.MethodPatch, target, []byte("wor"), map[string]string{"Content-Range": "6-8"})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "0-8", rec.Header().Get("Range"))

	full := []byte("hello world")
	rec = do(router, http.MethodPut, target+"?digest="+sha256Of(full), []byte("ld"), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, sha256Of(full), rec.Header().Get("Docker-Content-Digest"))
	got, err := backend.GetBlob(context.Background(), "apps/web", sha256Of(full))
	require.NoError(t, err)
	assert.Equal(t, full, got)
	assert.Equal(t, int64(0), h.inFlight.Load())
}

// doChunked sends a request as net/http presents a Transfer-Encoding:
// chunked one: the length is unknown, so ContentLength is -1.
func doChunked(router http.Handler, method, target string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestOCIDist_BlobCommitChunkedTail(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	id := startUploadFor(t, router, "apps/web")

	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("hello "), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)

	full := []byte("hello world")
	rec = doChunked(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(full), []byte("world"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	got, err := backend.GetBlob(context.Background(), "apps/web", sha256Of(full))
	require.NoError(t, err)
	assert.Equal(t, full, got)
}

func TestOCIDist_BlobCommitChunkedEmptyBody(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	id := startUploadFor(t, router, "apps/web")

	full := []byte("hello world")
	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, full, nil)
	require.Equal(t, http.StatusAccepted, rec.Code)

	rec = doChunked(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(full), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	got, err := backend.GetBlob(context.Background(), "apps/web", sha256Of(full))
	require.NoError(t, err)
	assert.Equal(t, full, got)
}

// TestOCIDist_BlobInOtherRepoIs404 checks that a blob pushed to one
// repository is not readable through another by its digest.
func TestOCIDist_BlobInOtherRepoIs404(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})

	blob := []byte("private layer")
	d := sha256Of(blob)
	rec := do(router, http.MethodPost, "/v2/private/app/blobs/uploads/?digest="+d, blob, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	for _, method := range []string{http.MethodHead, http.MethodGet} {
		rec = do(router, method, "/v2/public/app/blobs/"+d, nil, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, method)
		if method == http.MethodGet {
			assert.Contains(t, rec.Body.String(), "BLOB_UNKNOWN")
		}
		rec = do(router, method, "/v2/private/app/blobs/"+d, nil, nil)
		assert.Equal(t, http.StatusOK, rec.Code, method)
	}
}

// TestOCIDist_UploadOtherRepoIs404 checks that an upload started in one
// repository cannot be appended to, committed or cancelled through
// another repository's path.
func TestOCIDist_UploadOtherRepoIs404(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	id := startUploadFor(t, router, "a/x")

	full := []byte("hello world")
	d := sha256Of(full)
	for _, req := range []struct {
		method, target string
		body           []byte
	}{
		{http.MethodPatch, "/v2/b/y/blobs/uploads/" + id, []byte("intruder")},
		{http.MethodPut, "/v2/b/y/blobs/uploads/" + id + "?digest=" + d, full},
		{http.MethodDelete, "/v2/b/y/blobs/uploads/" + id, nil},
	} {
		rec := do(router, req.method, req.target, req.body, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, req.method)
		assert.Contains(t, rec.Body.String(), "BLOB_UPLOAD_UNKNOWN", req.method)
	}

	rec := do(router, http.MethodPatch, "/v2/a/x/blobs/uploads/"+id, []byte("hello "), nil)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "0-5", rec.Header().Get("Range"))
	rec = do(router, http.MethodPut, "/v2/a/x/blobs/uploads/"+id+"?digest="+d, []byte("world"), nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	got, err := backend.GetBlob(context.Background(), "a/x", d)
	require.NoError(t, err)
	assert.Equal(t, full, got)
	_, err = backend.GetBlob(context.Background(), "b/y", d)
	assert.Error(t, err)
}

func TestOCIDist_BlobCommitChunkedTailTooLarge(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{MaxChunkBytes: 4})
	id := startUploadFor(t, router, "apps/web")

	full := []byte("hello world")
	rec := doChunked(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(full), full)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())

	_, err := backend.GetBlob(context.Background(), "apps/web", sha256Of(full))
	assert.Error(t, err)
}

func TestOCIDist_BlobChunkedUploadErrors(t *testing.T) {
	router := newTestRouter(t, newFakeOCIBackend(), openGates(), OCIDistLimits{})

	t.Run("unknown session", func(t *testing.T) {
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/nope", []byte("x"), nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/nope?digest=sha256:00", []byte("x"), nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
	t.Run("put without digest", func(t *testing.T) {
		id := startUploadFor(t, router, "apps/web")
		rec := do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id, nil, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
	t.Run("digest mismatch releases the session", func(t *testing.T) {
		id := startUploadFor(t, router, "apps/web")
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abc"), nil)
		require.Equal(t, http.StatusAccepted, rec.Code)
		rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of([]byte("zzz")), nil, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abc"), nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

func TestOCIDist_UploadCancel(t *testing.T) {
	router := newTestRouter(t, newFakeOCIBackend(), openGates(), OCIDistLimits{})
	id := startUploadFor(t, router, "apps/web")
	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abc"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)

	rec = do(router, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+id, nil, nil)
	assert.Equal(t, http.StatusNoContent, rec.Code)

	rec = do(router, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+id, nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abc"), nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestOCIDist_UploadLimits(t *testing.T) {
	limits := OCIDistLimits{
		MaxChunkBytes:    8,
		MaxBlobBytes:     12,
		MaxInFlightBytes: 20,
	}

	t.Run("chunk over the limit is 413", func(t *testing.T) {
		router := newTestRouter(t, newFakeOCIBackend(), openGates(), limits)
		id := startUploadFor(t, router, "apps/web")
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, bytes.Repeat([]byte("a"), 9), nil)
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		assert.Contains(t, rec.Body.String(), "BLOB_UPLOAD_INVALID")
	})
	t.Run("blob over the per-session limit is 413 and the session is released", func(t *testing.T) {
		router := newTestRouter(t, newFakeOCIBackend(), openGates(), limits)
		id := startUploadFor(t, router, "apps/web")
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, bytes.Repeat([]byte("a"), 8), nil)
		require.Equal(t, http.StatusAccepted, rec.Code)
		rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, bytes.Repeat([]byte("a"), 5), nil)
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("a"), nil)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
	t.Run("monolithic body over the blob limit is 413", func(t *testing.T) {
		router := newTestRouter(t, newFakeOCIBackend(), openGates(), limits)
		blob := bytes.Repeat([]byte("a"), 13)
		rec := do(router, http.MethodPost, "/v2/apps/web/blobs/uploads/?digest="+sha256Of(blob), blob, nil)
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	})
	t.Run("in-flight total over the limit is 429", func(t *testing.T) {
		router := newTestRouter(t, newFakeOCIBackend(), openGates(), limits)
		first := startUploadFor(t, router, "apps/web")
		second := startUploadFor(t, router, "apps/web")
		third := startUploadFor(t, router, "apps/web")
		for _, id := range []string{first, second} {
			rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, bytes.Repeat([]byte("a"), 8), nil)
			require.Equal(t, http.StatusAccepted, rec.Code)
		}
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+third, bytes.Repeat([]byte("a"), 8), nil)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code)
		assert.Contains(t, rec.Body.String(), "TOOMANYREQUESTS")

		// Cancelling one session frees its bytes for the next.
		rec = do(router, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+first, nil, nil)
		require.Equal(t, http.StatusNoContent, rec.Code)
		rec = do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+third, bytes.Repeat([]byte("a"), 8), nil)
		assert.Equal(t, http.StatusAccepted, rec.Code)
	})
}

// newLimitedHandlers is a router over handlers the test can inspect.
func newLimitedHandlers(t *testing.T, backend *fakeOCIBackend, limits OCIDistLimits) (*OCIDistHandlers, *mux.Router) {
	t.Helper()
	h := NewOCIDistHandlers(slog.Default(), backend, limits)
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())
	return h, root
}

func TestOCIDist_MonolithicUploadReservesInFlight(t *testing.T) {
	h, router := newLimitedHandlers(t, newFakeOCIBackend(), OCIDistLimits{
		MaxChunkBytes:    8,
		MaxBlobBytes:     12,
		MaxInFlightBytes: 20,
	})
	held := startUploadFor(t, router, "apps/web")
	for i := 0; i < 2; i++ {
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+held, bytes.Repeat([]byte("a"), 6), nil)
		require.Equal(t, http.StatusAccepted, rec.Code)
	}
	require.Equal(t, int64(12), h.inFlight.Load())

	blob := bytes.Repeat([]byte("b"), 10)
	target := "/v2/apps/web/blobs/uploads/?digest=" + sha256Of(blob)
	rec := do(router, http.MethodPost, target, blob, nil)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Equal(t, int64(12), h.inFlight.Load())

	rec = do(router, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+held, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = do(router, http.MethodPost, target, blob, nil)
	assert.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, int64(0), h.inFlight.Load())
}

func TestOCIDist_ChunkReadReservesInFlight(t *testing.T) {
	h, router := newLimitedHandlers(t, newFakeOCIBackend(), OCIDistLimits{
		MaxChunkBytes:    8,
		MaxBlobBytes:     16,
		MaxInFlightBytes: 20,
	})
	a := startUploadFor(t, router, "apps/web")
	b := startUploadFor(t, router, "apps/web")
	for i := 0; i < 2; i++ {
		rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+a, bytes.Repeat([]byte("a"), 8), nil)
		require.Equal(t, http.StatusAccepted, rec.Code)
	}
	require.Equal(t, int64(16), h.inFlight.Load())

	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+b, bytes.Repeat([]byte("b"), 5), nil)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	sessB, ok := h.lookupUpload("apps/web", b)
	require.True(t, ok)
	sessB.mu.Lock()
	assert.Empty(t, sessB.buffer)
	sessB.mu.Unlock()
	assert.Equal(t, int64(16), h.inFlight.Load())

	// A chunked PATCH reserves MaxChunkBytes, which does not fit either.
	rec = doChunked(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+b, []byte("b"))
	assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Equal(t, int64(16), h.inFlight.Load())
}

func TestOCIDist_CommitHoldsInFlightUntilStored(t *testing.T) {
	backend := newFakeOCIBackend()
	h, router := newLimitedHandlers(t, backend, OCIDistLimits{})
	var seen atomic.Int64
	seen.Store(-1)
	backend.onPutBlob = func(string, []byte) { seen.Store(h.inFlight.Load()) }

	content := []byte("hello world")
	id := startUploadFor(t, router, "apps/web")
	rec := do(router, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, content[:6], nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	rec = do(router, http.MethodPut, "/v2/apps/web/blobs/uploads/"+id+"?digest="+sha256Of(content), content[6:], nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	assert.GreaterOrEqual(t, seen.Load(), int64(len(content)))
	assert.Equal(t, int64(0), h.inFlight.Load())
}

func TestOCIDist_IdleSessionsAreEvicted(t *testing.T) {
	h := NewOCIDistHandlers(slog.Default(), newFakeOCIBackend(), OCIDistLimits{SessionIdle: time.Minute})
	base := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	now := base
	h.now = func() time.Time { return now }
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())

	id := startUploadFor(t, root, "apps/web")
	rec := do(root, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abcd"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.Equal(t, int64(4), h.inFlight.Load())

	// Activity inside the idle window keeps the session.
	now = base.Add(30 * time.Second)
	assert.Equal(t, 0, h.evictIdle())
	rec = do(root, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("e"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)

	// Past the window, the next upload start sweeps it and releases its bytes.
	now = now.Add(2 * time.Minute)
	other := startUploadFor(t, root, "apps/web")
	assert.NotEqual(t, id, other)
	rec = do(root, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("f"), nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, int64(0), h.inFlight.Load())
}

// TestOCIDist_EmptySessionsAreBounded opens upload sessions that never
// send a byte until MaxSessions is reached: the next POST is refused with
// 429 and the table does not grow; every way a session leaves the table
// (DELETE, commit, idle eviction) frees a slot again.
func TestOCIDist_EmptySessionsAreBounded(t *testing.T) {
	h := NewOCIDistHandlers(slog.Default(), newFakeOCIBackend(), OCIDistLimits{SessionIdle: time.Minute, MaxSessions: 3})
	base := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	now := base
	h.now = func() time.Time { return now }
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())

	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		ids = append(ids, startUploadFor(t, root, "apps/web"))
	}
	assert.Equal(t, int64(3), h.sessions.Load())
	assert.Equal(t, int64(0), h.inFlight.Load())

	for i := 0; i < 5; i++ {
		rec := do(root, http.MethodPost, "/v2/apps/web/blobs/uploads/", nil, nil)
		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	}
	count := 0
	h.uploads.Range(func(_, _ any) bool { count++; return true })
	assert.Equal(t, 3, count)
	assert.Equal(t, int64(3), h.sessions.Load())

	// DELETE frees a slot.
	rec := do(root, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+ids[0], nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, int64(2), h.sessions.Load())
	next := startUploadFor(t, root, "apps/web")

	// Committing a session frees a slot.
	blob := []byte("abcd")
	rec = do(root, http.MethodPut, "/v2/apps/web/blobs/uploads/"+next+"?digest="+sha256Of(blob), blob, nil)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, int64(2), h.sessions.Load())
	startUploadFor(t, root, "apps/web")

	// At the cap, a POST past the idle window evicts the idle sessions
	// and is admitted.
	rec = do(root, http.MethodPost, "/v2/apps/web/blobs/uploads/", nil, nil)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	now = now.Add(2 * time.Minute)
	startUploadFor(t, root, "apps/web")
	assert.Equal(t, int64(1), h.sessions.Load())
}

// TestOCIDist_SweepIsRateLimited checks upload starts inside the sweep
// interval do not rescan the session table.
func TestOCIDist_SweepIsRateLimited(t *testing.T) {
	h := NewOCIDistHandlers(slog.Default(), newFakeOCIBackend(), OCIDistLimits{SessionIdle: time.Minute})
	base := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	now := base
	h.now = func() time.Time { return now }
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())

	startUploadFor(t, root, "apps/web")
	assert.Equal(t, base.UnixNano(), h.lastSweep.Load())
	now = base.Add(5 * time.Second)
	startUploadFor(t, root, "apps/web")
	assert.Equal(t, base.UnixNano(), h.lastSweep.Load(), "swept again inside the interval")
	now = base.Add(h.sweepInterval())
	startUploadFor(t, root, "apps/web")
	assert.Equal(t, now.UnixNano(), h.lastSweep.Load())
}

func TestOCIDistLimits_Defaults(t *testing.T) {
	got := OCIDistLimits{}.withDefaults()
	assert.Equal(t, DefaultOCIDistLimits(), got)
	assert.Positive(t, got.MaxManifestBytes)
	assert.Positive(t, got.MaxChunkBytes)
	assert.Positive(t, got.MaxBlobBytes)
	assert.Positive(t, got.MaxInFlightBytes)
	assert.Positive(t, got.SessionIdle)

	custom := OCIDistLimits{MaxChunkBytes: 1}.withDefaults()
	assert.Equal(t, int64(1), custom.MaxChunkBytes)
	assert.Equal(t, DefaultOCIDistLimits().MaxBlobBytes, custom.MaxBlobBytes)
}

func TestOCIDistErrors_Messages(t *testing.T) {
	assert.Contains(t, (&OCIDistBackendRequiredError{}).Error(), "backend")
	assert.Contains(t, (&OCIDistGateRequiredError{Surface: "write"}).Error(), "write")
	assert.Contains(t, (&UploadUnknownError{}).Error(), "upload")
}

// TestOCIDist_AppendAfterReleaseIsRefused pins the interleaving the review
// caught: a PATCH that looked its session up before a concurrent PUT,
// cancel or eviction released it must not append to the orphan, and must
// not count bytes nothing will ever subtract.
func TestOCIDist_AppendAfterReleaseIsRefused(t *testing.T) {
	h := NewOCIDistHandlers(slog.Default(), newFakeOCIBackend(), OCIDistLimits{})
	root := mux.NewRouter()
	h.registerRoutes(root, openGates())

	id := startUploadFor(t, root, "apps/web")
	rec := do(root, http.MethodPatch, "/v2/apps/web/blobs/uploads/"+id, []byte("abcd"), nil)
	require.Equal(t, http.StatusAccepted, rec.Code)
	require.Equal(t, int64(4), h.inFlight.Load())

	// The PATCH handler's lookup happened here...
	sess, ok := h.lookupUpload("apps/web", id)
	require.True(t, ok)

	// ...and the concurrent cancel released the session before its append.
	rec = do(root, http.MethodDelete, "/v2/apps/web/blobs/uploads/"+id, nil, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, int64(0), h.inFlight.Load())

	_, err := h.appendChunk(id, sess, []byte("efgh"))
	var unknown *UploadUnknownError
	require.True(t, errors.As(err, &unknown), "got %v", err)
	assert.Equal(t, int64(0), h.inFlight.Load(), "an orphaned session must not count bytes")
	assert.Nil(t, sess.buffer)

	rec = httptest.NewRecorder()
	writeBodyError(rec, err, "BLOB_UPLOAD_INVALID")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "BLOB_UPLOAD_UNKNOWN")
}

// TestOCIDist_EvictionNeverDropsAnAcknowledgedChunk races idle eviction
// against a chunk append on a session that is idle when both start. The
// clock is fixed, so an append that lands first makes the session active
// (lastActive is now, not before the cutoff) and eviction must keep it;
// an eviction that lands first must make the append fail. An append that
// succeeds on a session eviction then releases is a 202 for a lost chunk.
func TestOCIDist_EvictionNeverDropsAnAcknowledgedChunk(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for i := 0; i < 3000; i++ {
		h := NewOCIDistHandlers(slog.Default(), newFakeOCIBackend(), OCIDistLimits{SessionIdle: time.Minute})
		h.now = func() time.Time { return now }
		id := fmt.Sprintf("upload-%d", i)
		sess := &uploadSession{name: "apps/web", lastActive: now.Add(-2 * time.Minute)}
		h.sessions.Add(1)
		h.uploads.Store(id, sess)

		var (
			wg      sync.WaitGroup
			start   = make(chan struct{})
			evicted int
			appErr  error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			evicted = h.evictIdle()
		}()
		go func() {
			defer wg.Done()
			<-start
			_, appErr = h.appendChunk(id, sess, []byte("abcd"))
		}()
		close(start)
		wg.Wait()

		if appErr == nil {
			require.Equal(t, 0, evicted, "round %d: an acknowledged chunk's session was evicted", i)
			_, still := h.uploads.Load(id)
			require.True(t, still, "round %d: an acknowledged chunk's session left the table", i)
			require.Equal(t, []byte("abcd"), sess.buffer, "round %d", i)
			require.Equal(t, int64(4), h.inFlight.Load(), "round %d", i)
		} else {
			var unknown *UploadUnknownError
			require.True(t, errors.As(appErr, &unknown), "round %d: got %v", i, appErr)
			require.Equal(t, 1, evicted, "round %d", i)
			require.Equal(t, int64(0), h.inFlight.Load(), "round %d", i)
		}
	}
}

// A storage outage is a server error, not a missing blob or manifest, and
// its detail stays out of the response; a miss is still 404.
func TestOCIDist_LookupErrorsAreNotMisses(t *testing.T) {
	backend := newFakeOCIBackend()
	router := newTestRouter(t, backend, openGates(), OCIDistLimits{})
	digest := sha256Of([]byte("absent"))

	require.Equal(t, http.StatusNotFound, do(router, http.MethodHead, "/v2/repo/blobs/"+digest, nil, nil).Code)
	require.Equal(t, http.StatusNotFound, do(router, http.MethodGet, "/v2/repo/blobs/"+digest, nil, nil).Code)
	require.Equal(t, http.StatusNotFound, do(router, http.MethodGet, "/v2/repo/manifests/latest", nil, nil).Code)

	backend.failGet = errors.New("backend disk on fire")
	for _, target := range []struct{ method, path string }{
		{http.MethodHead, "/v2/repo/blobs/" + digest},
		{http.MethodGet, "/v2/repo/blobs/" + digest},
		{http.MethodGet, "/v2/repo/manifests/latest"},
		{http.MethodHead, "/v2/repo/manifests/latest"},
	} {
		rec := do(router, target.method, target.path, nil, nil)
		require.Equal(t, http.StatusInternalServerError, rec.Code, "%s %s", target.method, target.path)
		require.NotContains(t, rec.Body.String(), "disk on fire")
	}
}
