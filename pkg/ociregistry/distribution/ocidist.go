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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/mux"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

// OCIDistHandlers implements the OCI Distribution Spec at /v2/. The
// scope is the manifest+blob upload+download surface that lets
// `crane`, `skopeo`, and `oras` push and pull against this registry.
//
// This router only speaks the spec. It does not authenticate anybody:
// every route is mounted behind the read or the write gate the caller
// hands to RegisterOCIDistRoutes, and registration refuses to proceed
// without both (#549). The backend it delegates to does not
// authenticate either — *pkg/registry.Registry's distribution surface
// is storage plus state checks; VerifyClient is the platform-curated
// API's control, not this one's — so the gates are the only control
// in front of push, pull and delete.
//
// Spec reference: https://github.com/opencontainers/distribution-spec
//
// Endpoints implemented:
//
//	GET    /v2/                                       - API version check
//	GET    /v2/_catalog                               - list repositories
//	GET    /v2/{name:.+}/tags/list                    - list tags in a repo
//	HEAD   /v2/{name:.+}/manifests/{reference}        - manifest exists
//	GET    /v2/{name:.+}/manifests/{reference}        - fetch manifest
//	PUT    /v2/{name:.+}/manifests/{reference}        - upload manifest
//	DELETE /v2/{name:.+}/manifests/{reference}        - delete manifest
//	HEAD   /v2/{name:.+}/blobs/{digest}               - blob exists
//	GET    /v2/{name:.+}/blobs/{digest}               - download blob
//	POST   /v2/{name:.+}/blobs/uploads/               - start upload
//	PATCH  /v2/{name:.+}/blobs/uploads/{uuid}         - upload chunk
//	PUT    /v2/{name:.+}/blobs/uploads/{uuid}?digest= - complete upload
//	DELETE /v2/{name:.+}/blobs/uploads/{uuid}         - cancel upload
//
// The handlers delegate manifest+blob persistence to the same
// *registry.Registry that backs the gRPC adapter, via a backend
// interface that exposes the surfaces needed for distribution-spec
// semantics (which don't fit cleanly through the Push/Pull JSON
// envelope used by the platform-curated API).
type OCIDistHandlers struct {
	logger  *slog.Logger
	backend OCIDistBackend
	// stager is backend when it stages upload chunks; nil buffers them.
	stager  OCIDistUploadStager
	limits  OCIDistLimits
	uploads sync.Map // uploadID -> *uploadSession
	// inFlight is the number of upload bytes currently buffered across
	// every open session; the MaxInFlightBytes cap is enforced on it.
	inFlight atomic.Int64
	// sessions is the number of entries in uploads; the MaxSessions cap
	// is enforced on it, so empty sessions cannot grow the table.
	sessions atomic.Int64
	// lastSweep is the UnixNano time of the last idle sweep.
	lastSweep atomic.Int64
	// stagedMu guards staged, the bytes staged across the open uploads
	// of each repository namespace; MaxStagedBytes is enforced on it.
	stagedMu sync.Mutex
	staged   map[string]int64
	// monolithic holds the IDs of the monolithic uploads being staged;
	// they own their parts though they are not in uploads.
	monolithic sync.Map
	// orphanMu guards orphans: the uploads the last orphan sweep found
	// with parts staged and no session, with their parts count and when
	// it was first seen.
	orphanMu sync.Mutex
	orphans  map[string]orphanSighting
	// lastOrphanSweep is the UnixNano time of the last orphan sweep.
	lastOrphanSweep atomic.Int64
	// now is the clock idle eviction reads; tests substitute it.
	now func() time.Time
}

// OCIDistGates are the two authentication chains the distribution
// surface mounts behind: Read wraps every pull-side route (version
// check, catalog, tags, manifest and blob GET/HEAD) and Write wraps every
// push-side route (manifest PUT/DELETE, blob uploads and cancels). They
// are separate so the read policy can widen without widening writes.
// Both are required.
type OCIDistGates struct {
	Read  func(http.Handler) http.Handler
	Write func(http.Handler) http.Handler
}

// OCIDistLimits bounds the memory the upload protocol may pin. Uploads
// are accumulated in memory until the client commits them, so an
// anonymous or hostile client that starts sessions and never commits
// would otherwise grow the heap without bound. A zero field takes the
// default from DefaultOCIDistLimits.
type OCIDistLimits struct {
	// MaxManifestBytes caps a manifest PUT body.
	MaxManifestBytes int64
	// MaxChunkBytes caps one PATCH or PUT body.
	MaxChunkBytes int64
	// MaxBlobBytes caps the bytes one upload session may accumulate, and a
	// monolithic POST body.
	MaxBlobBytes int64
	// MaxInFlightBytes caps the bytes buffered across all open sessions.
	MaxInFlightBytes int64
	// SessionIdle is how long a session may go without a chunk before it
	// is evicted and its bytes released.
	SessionIdle time.Duration
	// MaxSessions caps the number of open upload sessions, including
	// sessions that have buffered no bytes.
	MaxSessions int64
	// MaxStagedBytes caps the bytes staged with the backend across the
	// open uploads of one repository namespace: the first segment of the
	// repository name, which a node scopes to the workload's tenant. One
	// tenant's open uploads thus cannot fill the object store.
	MaxStagedBytes int64
}

const (
	defaultMaxManifestBytes int64 = 4 << 20
	defaultMaxChunkBytes    int64 = 256 << 20
	defaultMaxBlobBytes     int64 = 4 << 30
	defaultMaxInFlightBytes int64 = 8 << 30
	defaultSessionIdle            = 15 * time.Minute
	defaultMaxSessions      int64 = 1024
	defaultMaxStagedBytes   int64 = 16 << 30
)

// DefaultOCIDistLimits returns the limits used when a field is left zero:
// 4 MiB manifests, 256 MiB chunks, 4 GiB per blob, 8 GiB in flight, a 15
// minute idle window, 1024 sessions and 16 GiB staged per namespace.
func DefaultOCIDistLimits() OCIDistLimits {
	return OCIDistLimits{
		MaxManifestBytes: defaultMaxManifestBytes,
		MaxChunkBytes:    defaultMaxChunkBytes,
		MaxBlobBytes:     defaultMaxBlobBytes,
		MaxInFlightBytes: defaultMaxInFlightBytes,
		SessionIdle:      defaultSessionIdle,
		MaxSessions:      defaultMaxSessions,
		MaxStagedBytes:   defaultMaxStagedBytes,
	}
}

// withDefaults fills every zero field from DefaultOCIDistLimits.
func (l OCIDistLimits) withDefaults() OCIDistLimits {
	d := DefaultOCIDistLimits()
	if l.MaxManifestBytes <= 0 {
		l.MaxManifestBytes = d.MaxManifestBytes
	}
	if l.MaxChunkBytes <= 0 {
		l.MaxChunkBytes = d.MaxChunkBytes
	}
	if l.MaxBlobBytes <= 0 {
		l.MaxBlobBytes = d.MaxBlobBytes
	}
	if l.MaxInFlightBytes <= 0 {
		l.MaxInFlightBytes = d.MaxInFlightBytes
	}
	if l.SessionIdle <= 0 {
		l.SessionIdle = d.SessionIdle
	}
	if l.MaxSessions <= 0 {
		l.MaxSessions = d.MaxSessions
	}
	if l.MaxStagedBytes <= 0 {
		l.MaxStagedBytes = d.MaxStagedBytes
	}
	return l
}

// OCIDistBackendRequiredError is returned when the distribution surface is
// asked to mount with no backend. A nil backend used to be a silent skip;
// a caller that asks for the surface and does not get it must be told.
type OCIDistBackendRequiredError struct{}

// Error implements the error interface.
func (e *OCIDistBackendRequiredError) Error() string {
	return "registry: the OCI distribution surface requires a backend"
}

// OCIDistGateRequiredError is returned when a read or write gate is missing.
// The surface never mounts ungated.
type OCIDistGateRequiredError struct {
	// Surface names the missing gate: "read" or "write".
	Surface string
}

// Error implements the error interface.
func (e *OCIDistGateRequiredError) Error() string {
	return "registry: the OCI distribution surface requires a " + e.Surface + " gate"
}

// OCIDistBackend is the registry surface the OCI distribution
// handlers need. It is satisfied by *pkg/registry.Registry plus a
// small adapter that exposes the underlying QuicBaaSStorage; we don't
// rely on grpcapi.RegistryService here because the spec's
// blob-then-manifest dance doesn't fit the JSON-envelope contract.
type OCIDistBackend interface {
	// PutBlob persists a content-addressable blob in repository name.
	// The digest must match the SHA-256 of the supplied content. A blob
	// is visible only in a repository it was pushed (or its manifest was
	// put) to.
	PutBlob(ctx context.Context, name, digest string, content []byte) error
	// GetBlob returns the bytes at the supplied digest in repository
	// name. A blob is visible only in a repository it was pushed (or its
	// manifest was put) to; elsewhere it is not found.
	GetBlob(ctx context.Context, name, digest string) ([]byte, error)
	// BlobExists reports whether the blob is present in repository name.
	// A blob is visible only in a repository it was pushed (or its
	// manifest was put) to.
	BlobExists(ctx context.Context, name, digest string) (bool, error)
	// BlobSize returns the blob's length without reading its content.
	// A blob not linked to repository name is not found there.
	BlobSize(ctx context.Context, name, digest string) (int64, error)
	// PutManifest persists a manifest under name:reference.
	PutManifest(ctx context.Context, name, reference string, mediaType string, content []byte) (digest string, err error)
	// GetManifest returns the manifest bytes + media type.
	GetManifest(ctx context.Context, name, reference string) (mediaType string, content []byte, err error)
	// DeleteManifest removes a tag (does not GC blobs).
	DeleteManifest(ctx context.Context, name, reference string) error
	// ListRepositories enumerates known repository names.
	ListRepositories(ctx context.Context, limit int) ([]string, error)
	// ListTags enumerates tags within a repository.
	ListTags(ctx context.Context, name string) ([]string, error)
	// ListReferrers returns the descriptors of the manifests in
	// repository name whose subject is digest, keeping only those of
	// artifactType when it is non-empty. No referrers is an empty
	// list, not an error.
	ListReferrers(ctx context.Context, name, digest, artifactType string) ([]ociregistry.Descriptor, error)
}

// uploadSession tracks a blob upload-in-progress. The spec uses a
// chunked upload protocol: client POSTs to start, PATCHes data, then
// PUTs with the final digest to commit. Bytes accumulate in memory
// under OCIDistLimits; a deployment with very large layers would stream
// to disk, but the bounded in-memory path is fine for the GiB-scale
// layers typical of VM images.
type uploadSession struct {
	mu         sync.Mutex
	name       string
	buffer     []byte
	lastActive time.Time
	// released is set under mu by releaseSession. A handler that looked
	// the session up before a concurrent commit, cancel or eviction
	// released it still holds the pointer; the flag is what stops it
	// appending to an orphan and counting bytes nothing will ever
	// subtract.
	released bool
	// parts, size and hashes describe a staged upload: the number of
	// chunks the backend stores, their total length, and the running
	// hash of their bytes under each accepted digest algorithm.
	parts  int
	size   int64
	hashes map[string]hash.Hash
	// charged is the bytes this upload holds against its namespace's
	// staged total; discardStaged returns them, once.
	charged int64
}

// NewOCIDistHandlers constructs handlers bound to a backend. Zero limit
// fields take DefaultOCIDistLimits.
func NewOCIDistHandlers(logger *slog.Logger, backend OCIDistBackend, limits OCIDistLimits) *OCIDistHandlers {
	stager, _ := backend.(OCIDistUploadStager)
	return &OCIDistHandlers{
		logger:  logger,
		backend: backend,
		stager:  stager,
		limits:  limits.withDefaults(),
		now:     time.Now,
	}
}

// RegisterOCIDistRoutes attaches the /v2/ surface to the supplied parent
// router (the ROOT router, not the /api/v1 subrouter — the spec mandates
// /v2/ at the host root), every route behind its read or write gate. It
// refuses a nil backend and a missing gate with a typed error rather
// than mounting less than it was asked for.
func RegisterOCIDistRoutes(parent *mux.Router, logger *slog.Logger, backend OCIDistBackend, gates OCIDistGates, limits OCIDistLimits) error {
	if backend == nil {
		return &OCIDistBackendRequiredError{}
	}
	if gates.Read == nil {
		return &OCIDistGateRequiredError{Surface: "read"}
	}
	if gates.Write == nil {
		return &OCIDistGateRequiredError{Surface: "write"}
	}
	NewOCIDistHandlers(logger, backend, limits).registerRoutes(parent, gates)
	return nil
}

// registerRoutes mounts the table. Reads go through gates.Read and writes
// through gates.Write; nothing is mounted bare.
func (h *OCIDistHandlers) registerRoutes(parent *mux.Router, gates OCIDistGates) {
	read := func(fn http.HandlerFunc) http.Handler { return gates.Read(fn) }
	write := func(fn http.HandlerFunc) http.Handler { return gates.Write(fn) }
	// named refuses a repository name outside the distribution-spec
	// grammar before the handler runs: such a name could otherwise alias
	// another repository's reference keys (a name ending ":sha256" joined
	// with a hex tag spells a digest reference).
	named := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !ociregistry.ValidRepositoryName(mux.Vars(r)["name"]) {
				writeOCIError(w, http.StatusBadRequest, "NAME_INVALID", "invalid repository name")
				return
			}
			fn(w, r)
		}
	}
	v2 := parent.PathPrefix("/v2").Subrouter()
	v2.Handle("", read(h.versionCheck)).Methods("GET")
	v2.Handle("/", read(h.versionCheck)).Methods("GET")
	v2.Handle("/_catalog", read(h.catalog)).Methods("GET")
	v2.Handle("/{name:.+}/tags/list", read(named(h.listTags))).Methods("GET")
	v2.Handle("/{name:.+}/referrers/{digest}", read(named(h.listReferrers))).Methods("GET")
	v2.Handle("/{name:.+}/manifests/{reference}", read(named(h.headManifest))).Methods("HEAD")
	v2.Handle("/{name:.+}/manifests/{reference}", read(named(h.getManifest))).Methods("GET")
	v2.Handle("/{name:.+}/manifests/{reference}", write(named(h.putManifest))).Methods("PUT")
	v2.Handle("/{name:.+}/manifests/{reference}", write(named(h.deleteManifest))).Methods("DELETE")
	v2.Handle("/{name:.+}/blobs/uploads/", write(named(h.startUpload))).Methods("POST")
	v2.Handle("/{name:.+}/blobs/uploads/{uuid}", write(named(h.patchUpload))).Methods("PATCH")
	v2.Handle("/{name:.+}/blobs/uploads/{uuid}", write(named(h.putUpload))).Methods("PUT")
	v2.Handle("/{name:.+}/blobs/uploads/{uuid}", write(named(h.deleteUpload))).Methods("DELETE")
	v2.Handle("/{name:.+}/blobs/{digest}", read(named(h.headBlob))).Methods("HEAD")
	v2.Handle("/{name:.+}/blobs/{digest}", read(named(h.getBlob))).Methods("GET")
}

func (h *OCIDistHandlers) versionCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
	w.WriteHeader(http.StatusOK)
}

func (h *OCIDistHandlers) catalog(w http.ResponseWriter, r *http.Request) {
	repos, err := h.backend.ListRepositories(r.Context(), 0)
	if err != nil {
		h.logger.Error("oci: list repositories", "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"repositories": repos})
}

func (h *OCIDistHandlers) listTags(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	tags, err := h.backend.ListTags(r.Context(), name)
	if err != nil {
		var badName ociregistry.InvalidRepositoryNameError
		switch {
		case ociregistry.IsNotFound(err):
			writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
			return
		case errors.As(err, &badName):
			writeOCIError(w, http.StatusBadRequest, "NAME_INVALID", "invalid repository name")
			return
		}
		h.logger.Error("oci: list tags", "name", name, "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"name": name,
		"tags": tags,
	})
}

// imageIndexMediaType is the media type of the referrers response.
const imageIndexMediaType = "application/vnd.oci.image.index.v1+json"

// referrersIndex is the image index the referrers API answers with.
type referrersIndex struct {
	SchemaVersion int                      `json:"schemaVersion"`
	MediaType     string                   `json:"mediaType"`
	Manifests     []ociregistry.Descriptor `json:"manifests"`
}

// listReferrers serves GET /v2/<name>/referrers/<digest> (OCI
// distribution spec 1.1): an image index of the manifests whose
// subject is digest. The artifactType query parameter filters the
// list, and the OCI-Filters-Applied header says the filter was
// applied. A subject with no referrers is a 200 with an empty index.
func (h *OCIDistHandlers) listReferrers(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	digest := vars["digest"]
	if !validDigest(digest) {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "referrers: invalid digest "+digest)
		return
	}
	artifactType := r.URL.Query().Get("artifactType")
	refs, err := h.backend.ListReferrers(r.Context(), vars["name"], digest, artifactType)
	if err != nil {
		h.logger.Error("oci: list referrers", "name", vars["name"], "digest", digest, "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
		return
	}
	if refs == nil {
		refs = []ociregistry.Descriptor{}
	}
	if artifactType != "" {
		w.Header().Set("OCI-Filters-Applied", "artifactType")
	}
	body, err := json.Marshal(referrersIndex{
		SchemaVersion: 2,
		MediaType:     imageIndexMediaType,
		Manifests:     refs,
	})
	if err != nil {
		h.logger.Error("oci: encode referrers", "name", vars["name"], "digest", digest, "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
		return
	}
	w.Header().Set("Content-Type", imageIndexMediaType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// validDigest reports whether d is a digest of an algorithm the registry
// accepts: the identifier it carries, then that algorithm's lowercase hex.
func validDigest(d string) bool {
	return ociregistry.IsDigest(d)
}

func (h *OCIDistHandlers) headManifest(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	mediaType, body, err := h.backend.GetManifest(r.Context(), vars["name"], vars["reference"])
	if err != nil {
		h.writeLookupError(w, r, err, "MANIFEST_UNKNOWN")
		return
	}
	w.Header().Set("Content-Type", manifestContentType(mediaType))
	w.Header().Set("Docker-Content-Digest", manifestDigest(vars["reference"], body))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
	w.WriteHeader(http.StatusOK)
}

func (h *OCIDistHandlers) getManifest(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	mediaType, body, err := h.backend.GetManifest(r.Context(), vars["name"], vars["reference"])
	if err != nil {
		h.writeLookupError(w, r, err, "MANIFEST_UNKNOWN")
		return
	}
	w.Header().Set("Content-Type", manifestContentType(mediaType))
	w.Header().Set("Docker-Content-Digest", manifestDigest(vars["reference"], body))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", opaqueContentCSP)
	w.WriteHeader(http.StatusOK)
	writeOpaque(w, body)
}

// defaultManifestMediaType is assumed when a push omits Content-Type, as the
// distribution spec permits.
const defaultManifestMediaType = "application/vnd.oci.image.manifest.v1+json"

// manifestMediaTypes is the set of Content-Type values a manifest push may
// declare: the OCI image manifest and index, plus the Docker v2 schema
// manifest and manifest list that registries are still expected to accept.
// Anything else is rejected — the value is stored and replayed as the
// Content-Type of the corresponding pull, so it must never be able to name a
// type a browser will parse as markup.
var manifestMediaTypes = map[string]bool{
	"application/vnd.oci.image.manifest.v1+json":                true,
	"application/vnd.oci.image.index.v1+json":                   true,
	"application/vnd.docker.distribution.manifest.v2+json":      true,
	"application/vnd.docker.distribution.manifest.list.v2+json": true,
}

// isManifestMediaType reports whether mediaType is an accepted manifest
// media type. Parameters (charset, and so on) are ignored, and the type is
// matched case-insensitively, per RFC 9110.
func isManifestMediaType(mediaType string) bool {
	base, _, _ := strings.Cut(mediaType, ";")
	return manifestMediaTypes[strings.ToLower(strings.TrimSpace(base))]
}

// manifestContentType returns the Content-Type a manifest response carries.
// It is always one of the server's own constants: the accepted manifest
// media type that mediaType names (parameters dropped, matched
// case-insensitively, as isManifestMediaType matches), or
// defaultManifestMediaType for anything else. The stored media type is
// never echoed as given, so no stored value can make a browser render a
// manifest as markup.
func manifestContentType(mediaType string) string {
	base, _, _ := strings.Cut(mediaType, ";")
	switch strings.ToLower(strings.TrimSpace(base)) {
	case imageIndexMediaType:
		return imageIndexMediaType
	case "application/vnd.docker.distribution.manifest.v2+json":
		return "application/vnd.docker.distribution.manifest.v2+json"
	case "application/vnd.docker.distribution.manifest.list.v2+json":
		return "application/vnd.docker.distribution.manifest.list.v2+json"
	default:
		return defaultManifestMediaType
	}
}

// opaqueContentCSP is the Content-Security-Policy that manifest and blob
// responses carry: a browser that renders one anyway runs no script and
// loads nothing.
const opaqueContentCSP = "default-src 'none'; sandbox"

// writeOpaque sends b, a stored manifest or blob, as the response body
// byte for byte. The client checks those bytes against their digest, so
// they are copied, never re-encoded. Callers have already set a
// server-chosen, non-HTML Content-Type, nosniff and opaqueContentCSP.
func writeOpaque(w http.ResponseWriter, b []byte) {
	_, _ = io.Copy(w, bytes.NewReader(b))
}

func (h *OCIDistHandlers) putManifest(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	body, err := readBounded(w, r, h.limits.MaxManifestBytes)
	if err != nil {
		writeBodyError(w, err, "MANIFEST_INVALID")
		return
	}
	mediaType := r.Header.Get("Content-Type")
	if mediaType == "" {
		mediaType = defaultManifestMediaType
	}
	// The stored media type is echoed verbatim as the Content-Type of the
	// GET that fetches this manifest back. Accepting the client's header
	// unchecked therefore let a push of `Content-Type: text/html` with a
	// markup body turn a later pull into stored XSS against anything that
	// renders registry responses in a browser. Constrain it to the manifest
	// media types the distribution spec defines.
	if !isManifestMediaType(mediaType) {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID",
			"unsupported manifest media type: "+mediaType)
		return
	}
	digest, err := h.backend.PutManifest(r.Context(), vars["name"], vars["reference"], mediaType, body)
	if err != nil {
		h.writePutManifestError(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/v2/%s/manifests/%s", vars["name"], vars["reference"]))
	w.Header().Set("Docker-Content-Digest", digest)
	// OCI 1.1: a registry serving the referrers API echoes the accepted
	// subject, so clients do not fall back to the referrers tag schema.
	if subject := manifestSubject(body); subject != "" {
		w.Header().Set("OCI-Subject", subject)
	}
	w.WriteHeader(http.StatusCreated)
}

// manifestSubject returns the subject digest of a manifest body, or ""
// when it has none or the body does not name a valid digest.
func manifestSubject(body []byte) string {
	var m struct {
		Subject *struct {
			Digest string `json:"digest"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(body, &m); err != nil || m.Subject == nil || !validDigest(m.Subject.Digest) {
		return ""
	}
	return m.Subject.Digest
}

func (h *OCIDistHandlers) deleteManifest(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	if err := h.backend.DeleteManifest(r.Context(), vars["name"], vars["reference"]); err != nil {
		h.writeLookupError(w, r, err, "MANIFEST_UNKNOWN")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *OCIDistHandlers) headBlob(w http.ResponseWriter, r *http.Request) {
	name, digest := mux.Vars(r)["name"], mux.Vars(r)["digest"]
	// The size record answers HEAD without reading the blob's content.
	size, err := h.backend.BlobSize(r.Context(), name, digest)
	if err != nil {
		h.writeLookupError(w, r, err, "BLOB_UNKNOWN")
		return
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", size))
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusOK)
}

func (h *OCIDistHandlers) getBlob(w http.ResponseWriter, r *http.Request) {
	name, digest := mux.Vars(r)["name"], mux.Vars(r)["digest"]
	// The whole blob is held in memory while it is served, so its size
	// is reserved against the in-flight byte cap uploads share: many
	// concurrent reads of a large blob are refused (429), not buffered.
	size, err := h.backend.BlobSize(r.Context(), name, digest)
	if err != nil {
		h.writeLookupError(w, r, err, "BLOB_UNKNOWN")
		return
	}
	release, err := h.reserve(size)
	if err != nil {
		writeBodyError(w, err, "BLOB_UNKNOWN")
		return
	}
	defer release()
	data, err := h.backend.GetBlob(r.Context(), name, digest)
	if err != nil {
		h.writeLookupError(w, r, err, "BLOB_UNKNOWN")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", opaqueContentCSP)
	w.Header().Set("Accept-Ranges", "bytes")
	// A single byte range (RFC 9110 § 14) serves that slice with 206, so a
	// client bounded per request (the SDK's exchange) can read a large
	// blob in parts. A Range this handler does not parse, or any Range on an
	// empty blob, is ignored and the whole blob is served.
	if start, end, ok := parseByteRange(r.Header.Get("Range")); ok && len(data) > 0 {
		total := int64(len(data))
		if start >= total {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
			writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, "BLOB_UNKNOWN", "requested range not satisfiable")
			return
		}
		if end < 0 || end >= total {
			end = total - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", end-start+1))
		w.WriteHeader(http.StatusPartialContent)
		writeOpaque(w, data[start:end+1])
		return
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	writeOpaque(w, data)
}

func (h *OCIDistHandlers) startUpload(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	h.sweepIdle()
	h.sweepOrphansDue(r.Context())

	// Spec § monolithic upload: clients may send the entire blob in
	// the POST body along with ?digest= to commit immediately. It never
	// touches the session table, so it is bounded by the blob cap alone.
	if digest := r.URL.Query().Get("digest"); digest != "" {
		if r.ContentLength > h.limits.MaxBlobBytes {
			writeBodyError(w, &UploadTooLargeError{Limit: h.limits.MaxBlobBytes}, "BLOB_UPLOAD_INVALID")
			return
		}
		if h.stager != nil {
			h.startStagedMonolithic(w, r, name, digest)
			return
		}
		// The body is counted against the in-flight cap from before it is
		// read until the backend has stored it.
		limit := readLimit(r, h.limits.MaxBlobBytes)
		release, err := h.reserve(limit)
		if err != nil {
			writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
			return
		}
		defer release()
		body, err := readBounded(w, r, limit)
		if err != nil {
			writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
			return
		}
		if err := h.commitBlob(r.Context(), name, digest, body); err != nil {
			h.writeCommitError(w, r, err)
			return
		}
		w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/%s", name, digest))
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)
		return
	}

	id, err := newUploadID()
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if err := h.reserveSession(); err != nil {
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	h.uploads.Store(id, h.newSession(name))

	w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", name, id))
	w.Header().Set("Range", "0-0")
	w.Header().Set("Docker-Upload-UUID", id)
	w.WriteHeader(http.StatusAccepted)
}

func (h *OCIDistHandlers) patchUpload(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	sess, ok := h.lookupUpload(vars["name"], vars["uuid"])
	if !ok {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "no such upload")
		return
	}
	rng, err := parseContentRange(r.Header.Get("Content-Range"))
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", err.Error())
		return
	}
	res, err := h.reserveChunk(r)
	if err != nil {
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	defer res.release()
	body, err := readBounded(w, r, res.size)
	if err != nil {
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	bufferedLen, err := h.appendTo(r.Context(), vars["uuid"], sess, body, res, rng)
	var mismatch *RangeMismatchError
	if errors.As(err, &mismatch) {
		w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", sess.name, vars["uuid"]))
		w.Header().Set("Range", fmt.Sprintf("0-%d", mismatch.Current-1))
		w.Header().Set("Docker-Upload-UUID", vars["uuid"])
		writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, "BLOB_UPLOAD_INVALID", err.Error())
		return
	}
	if err != nil {
		writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%s", sess.name, vars["uuid"]))
	w.Header().Set("Range", fmt.Sprintf("0-%d", bufferedLen-1))
	w.Header().Set("Docker-Upload-UUID", vars["uuid"])
	w.WriteHeader(http.StatusAccepted)
}

func (h *OCIDistHandlers) putUpload(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	sess, ok := h.lookupUpload(vars["name"], vars["uuid"])
	if !ok {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "no such upload")
		return
	}
	digest := r.URL.Query().Get("digest")
	if digest == "" {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "digest query param required on PUT")
		return
	}
	// A final body chunk may accompany the PUT (clients that batched
	// the tail into the commit call). ContentLength is -1 on a chunked
	// request, so the body is read unless it is known to be empty, and
	// appended only when it carried bytes.
	if r.ContentLength != 0 {
		res, err := h.reserveChunk(r)
		if err != nil {
			writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
			return
		}
		tail, err := readBounded(w, r, res.size)
		if err != nil {
			res.release()
			writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
			return
		}
		if len(tail) > 0 {
			if _, err := h.appendTo(r.Context(), vars["uuid"], sess, tail, res, chunkRange{}); err != nil {
				res.release()
				writeBodyError(w, err, "BLOB_UPLOAD_INVALID")
				return
			}
		}
		res.release()
	}
	// The commit consumes the session either way: the buffer moves out
	// (no second copy of a multi-GiB layer), and a client whose digest did
	// not match starts over rather than keeping a rejected buffer pinned.
	// The buffer's bytes stay counted in flight until the backend returns.
	buf, ok := h.takeSession(vars["uuid"], sess)
	if !ok {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "no such upload")
		return
	}
	var err error
	if h.stager != nil {
		err = h.commitStaged(r.Context(), vars["uuid"], sess, digest)
	} else {
		err = h.commitBlob(r.Context(), sess.name, digest, buf)
		h.inFlight.Add(-int64(len(buf)))
	}
	if err != nil {
		h.writeCommitError(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/%s", sess.name, digest))
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusCreated)
}

// commitBlob verifies the supplied content matches the digest before
// handing it to the backend. This is the spec's integrity check —
// callers attest by digest; we MUST refuse to write content whose
// hash doesn't match.
func (h *OCIDistHandlers) commitBlob(ctx context.Context, name, digest string, content []byte) error {
	// The content is hashed under the algorithm the claimed digest names;
	// an identifier the registry does not accept is refused.
	algorithm, _, err := ociregistry.ParseDigest(digest)
	if err != nil {
		return err
	}
	got, err := ociregistry.ComputeDigest(algorithm, content)
	if err != nil {
		return err
	}
	if got != digest {
		return &DigestMismatchError{Claimed: digest, Computed: got}
	}
	return h.backend.PutBlob(ctx, name, digest, content)
}

// DigestMismatchError reports uploaded content whose digest differs from
// the digest the client claimed.
type DigestMismatchError struct {
	Claimed  string
	Computed string
}

func (e *DigestMismatchError) Error() string {
	return fmt.Sprintf("digest mismatch: claimed %s, computed %s", e.Claimed, e.Computed)
}

// writeCommitError answers a failed blob commit: a digest mismatch or a
// malformed digest is 400 DIGEST_INVALID, and anything else is a server
// error whose backend detail is logged, not sent.
func (h *OCIDistHandlers) writeCommitError(w http.ResponseWriter, r *http.Request, err error) {
	var mismatch *DigestMismatchError
	var badDigest ociregistry.InvalidDigestError
	switch {
	case errors.As(err, &mismatch):
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", mismatch.Error())
	case errors.As(err, &badDigest):
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid digest")
	default:
		h.logger.Error("registry blob commit failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
	}
}

// deleteUpload cancels an in-progress upload (spec § cancelling an
// upload), releasing its bytes.
func (h *OCIDistHandlers) deleteUpload(w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	sess, ok := h.lookupUpload(vars["name"], vars["uuid"])
	if !ok {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "no such upload")
		return
	}
	h.releaseSession(vars["uuid"], sess)
	w.WriteHeader(http.StatusNoContent)
}

// lookupUpload returns the in-progress upload bound to uuid in
// repository name, or ok=false if none exists or it was started in
// another repository.
func (h *OCIDistHandlers) lookupUpload(name, uuid string) (*uploadSession, bool) {
	v, ok := h.uploads.Load(uuid)
	if !ok {
		return nil, false
	}
	sess, ok := v.(*uploadSession)
	if !ok || sess.name != name {
		// An upload is reachable only through the repository it was
		// started in: the gates authorized the request for name.
		return nil, false
	}
	return sess, true
}

// appendChunk adds chunk to the session under the per-blob and in-flight
// caps and returns the buffered length. A session released between the
// caller's lookup and this call (a concurrent commit, cancel or eviction)
// is refused as unknown, so no byte is ever counted against an orphan. A chunk that would push the
// session past MaxBlobBytes releases the session — the client cannot
// finish it, so holding its bytes only serves an attacker. A chunk that
// would push the whole table past MaxInFlightBytes is refused without
// touching the session, so the client may retry once room frees.
func (h *OCIDistHandlers) appendChunk(uuid string, sess *uploadSession, chunk []byte) (int, error) {
	res, err := h.reserveBytes(int64(len(chunk)))
	if err != nil {
		return 0, err
	}
	defer res.release()
	return h.appendReserved(uuid, sess, chunk, res, chunkRange{})
}

// appendReserved is appendChunk for a chunk whose bytes res already
// counts in flight: len(chunk) of the reservation moves to the session
// and the caller releases the rest.
func (h *OCIDistHandlers) appendReserved(uuid string, sess *uploadSession, chunk []byte, res *inFlightReservation, rng chunkRange) (int, error) {
	n := int64(len(chunk))
	sess.mu.Lock()
	if sess.released {
		sess.mu.Unlock()
		return 0, &UploadUnknownError{}
	}
	// A chunk sent with Content-Range must start where the buffer ends
	// and carry exactly the bytes its range names: a retried chunk is
	// refused rather than appended twice.
	if rng.set && (rng.start != int64(len(sess.buffer)) || rng.end-rng.start+1 != n) {
		current := len(sess.buffer)
		sess.mu.Unlock()
		return 0, &RangeMismatchError{Current: current}
	}
	if int64(len(sess.buffer))+n > h.limits.MaxBlobBytes {
		sess.mu.Unlock()
		h.releaseSession(uuid, sess)
		return 0, &UploadTooLargeError{Limit: h.limits.MaxBlobBytes}
	}
	if !res.keep(n) {
		sess.mu.Unlock()
		return 0, &UploadsSaturatedError{Limit: h.limits.MaxInFlightBytes}
	}
	sess.buffer = append(sess.buffer, chunk...)
	sess.lastActive = h.now()
	buffered := len(sess.buffer)
	sess.mu.Unlock()
	return buffered, nil
}

// chunkRange is a PATCH's Content-Range: the inclusive byte offsets of
// the chunk in the blob. A zero chunkRange (set false) is a PATCH
// without the header, which appends wherever the buffer ends.
type chunkRange struct {
	set        bool
	start, end int64
}

// parseContentRange parses a chunked upload's Content-Range, "START-END"
// in decimal with START <= END. An absent header is a zero chunkRange.
func parseContentRange(v string) (chunkRange, error) {
	if v == "" {
		return chunkRange{}, nil
	}
	startS, endS, ok := strings.Cut(strings.TrimSpace(v), "-")
	if !ok {
		return chunkRange{}, &MessageError{Msg: "malformed Content-Range " + strconv.Quote(v)}
	}
	start, err1 := strconv.ParseInt(startS, 10, 64)
	end, err2 := strconv.ParseInt(endS, 10, 64)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return chunkRange{}, &MessageError{Msg: "malformed Content-Range " + strconv.Quote(v)}
	}
	return chunkRange{set: true, start: start, end: end}, nil
}

// parseByteRange parses a GET's Range header when it names one byte range,
// "bytes=START-END" or "bytes=START-" (END is then -1). Any other value
// (absent, a suffix range, several ranges, malformed) reports false and the
// whole blob is served.
func parseByteRange(v string) (start, end int64, ok bool) {
	spec, found := strings.CutPrefix(strings.TrimSpace(v), "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	first, last, found := strings.Cut(spec, "-")
	if !found || first == "" {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if last == "" {
		return start, -1, true
	}
	end, err = strconv.ParseInt(last, 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	return start, end, true
}

// releaseSession removes the session from the table, returns its buffer
// to the caller and releases the bytes it held from the in-flight total.
// It is idempotent: a session released twice contributes nothing twice.
func (h *OCIDistHandlers) releaseSession(uuid string, sess *uploadSession) []byte {
	buf, ok := h.takeSession(uuid, sess)
	if !ok {
		return nil
	}
	h.inFlight.Add(-int64(len(buf)))
	h.discardStaged(context.Background(), uuid, sess)
	return buf
}

// takeSession removes the session from the table and returns its buffer
// without releasing the bytes it holds; the caller subtracts them once
// it is done with the buffer. ok is false when the session was already
// released.
func (h *OCIDistHandlers) takeSession(uuid string, sess *uploadSession) ([]byte, bool) {
	return h.takeSessionIf(uuid, sess, nil)
}

// takeSessionIf is takeSession that releases the session only when cond,
// evaluated under sess.mu, holds (a nil cond always holds). Deciding and
// marking the session released under one lock is what keeps an append from
// landing between the decision and the release: an append either completes
// first (and cond sees its effect) or finds the session released. The
// released flag, set under the lock, is the single gate, so a session is
// counted out exactly once whichever path releases it.
func (h *OCIDistHandlers) takeSessionIf(uuid string, sess *uploadSession, cond func(*uploadSession) bool) ([]byte, bool) {
	sess.mu.Lock()
	if sess.released || (cond != nil && !cond(sess)) {
		sess.mu.Unlock()
		return nil, false
	}
	sess.released = true
	buf := sess.buffer
	sess.buffer = nil
	sess.mu.Unlock()
	h.uploads.CompareAndDelete(uuid, sess)
	h.sessions.Add(-1)
	return buf, true
}

// inFlightReservation is a count of bytes held against MaxInFlightBytes.
type inFlightReservation struct {
	h *OCIDistHandlers
	// size is the number of bytes reserved.
	size int64
	left atomic.Int64
}

// keep moves n bytes of the reservation to the caller, who must release
// them itself. It reports false when fewer than n bytes are left.
func (r *inFlightReservation) keep(n int64) bool {
	for {
		left := r.left.Load()
		if n > left {
			return false
		}
		if r.left.CompareAndSwap(left, left-n) {
			return true
		}
	}
}

// release returns the bytes still held. It is safe to call more than once.
func (r *inFlightReservation) release() {
	if n := r.left.Swap(0); n > 0 {
		r.h.inFlight.Add(-n)
	}
}

// reserve adds n bytes to the in-flight total, or returns an
// UploadsSaturatedError, leaving the total unchanged, when that would
// exceed MaxInFlightBytes. release returns the bytes, once.
func (h *OCIDistHandlers) reserve(n int64) (release func(), err error) {
	res, err := h.reserveBytes(n)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(res.release) }, nil
}

func (h *OCIDistHandlers) reserveBytes(n int64) (*inFlightReservation, error) {
	if h.inFlight.Add(n) > h.limits.MaxInFlightBytes {
		h.inFlight.Add(-n)
		return nil, &UploadsSaturatedError{Limit: h.limits.MaxInFlightBytes}
	}
	res := &inFlightReservation{h: h, size: n}
	res.left.Store(n)
	return res, nil
}

// reserveChunk reserves the bytes a PATCH or PUT body may carry: its
// Content-Length when known, else MaxChunkBytes. A declared length over
// MaxChunkBytes is refused before anything is read.
func (h *OCIDistHandlers) reserveChunk(r *http.Request) (*inFlightReservation, error) {
	if r.ContentLength > h.limits.MaxChunkBytes {
		return nil, &UploadTooLargeError{Limit: h.limits.MaxChunkBytes}
	}
	return h.reserveBytes(readLimit(r, h.limits.MaxChunkBytes))
}

// readLimit is the request's Content-Length when known, else max.
func readLimit(r *http.Request, max int64) int64 {
	if r.ContentLength >= 0 {
		return r.ContentLength
	}
	return max
}

// evictIdle releases every session that has seen no chunk within
// SessionIdle and reports how many it removed. It runs on each upload
// start so a table that only ever receives abandoned sessions still
// shrinks, and the in-flight cap bounds the heap between sweeps.
func (h *OCIDistHandlers) evictIdle() int {
	cutoff := h.now().Add(-h.limits.SessionIdle)
	evicted := 0
	h.uploads.Range(func(key, value any) bool {
		sess, ok := value.(*uploadSession)
		if !ok {
			return true
		}
		id, ok := key.(string)
		if !ok {
			return true
		}
		buf, ok := h.takeSessionIf(id, sess, func(s *uploadSession) bool {
			return s.lastActive.Before(cutoff)
		})
		if ok {
			h.inFlight.Add(-int64(len(buf)))
			h.discardStaged(context.Background(), id, sess)
			evicted++
		}
		return true
	})
	return evicted
}

// sweepInterval is the least time between two idle sweeps started by
// upload starts, so a busy table is not scanned on every POST.
func (h *OCIDistHandlers) sweepInterval() time.Duration {
	if d := h.limits.SessionIdle / 4; d > 0 {
		return d
	}
	return time.Second
}

// sweepIdle runs evictIdle when sweepInterval has passed since the last
// sweep; concurrent callers run it at most once.
func (h *OCIDistHandlers) sweepIdle() {
	now := h.now().UnixNano()
	last := h.lastSweep.Load()
	if now-last < int64(h.sweepInterval()) {
		return
	}
	if !h.lastSweep.CompareAndSwap(last, now) {
		return
	}
	h.evictIdle()
}

// reserveSession counts one new session against MaxSessions. At the cap
// it sweeps idle sessions once and retries; still full, it refuses, so
// sessions that never send a byte cannot grow the table without bound.
// takeSession releases the count on every removal.
func (h *OCIDistHandlers) reserveSession() error {
	for attempt := 0; ; attempt++ {
		if h.sessions.Add(1) <= h.limits.MaxSessions {
			return nil
		}
		h.sessions.Add(-1)
		if attempt > 0 || h.evictIdle() == 0 {
			return &UploadSessionsSaturatedError{Limit: h.limits.MaxSessions}
		}
	}
}

// UploadTooLargeError is returned when a body or a session exceeds its cap.
type UploadTooLargeError struct {
	Limit int64
}

// Error implements the error interface.
func (e *UploadTooLargeError) Error() string {
	return fmt.Sprintf("upload exceeds the %d byte limit", e.Limit)
}

// UploadUnknownError is returned when a chunk arrives for a session that was
// released between lookup and append.
type UploadUnknownError struct{}

// Error implements the error interface.
func (e *UploadUnknownError) Error() string {
	return "no such upload"
}

// UploadsSaturatedError is returned when the in-flight total is at its cap.
type UploadsSaturatedError struct {
	Limit int64
}

// Error implements the error interface.
func (e *UploadsSaturatedError) Error() string {
	return fmt.Sprintf("uploads in flight exceed the %d byte limit; retry later", e.Limit)
}

// UploadSessionsSaturatedError is returned when the open session count is
// at MaxSessions.
type UploadSessionsSaturatedError struct {
	Limit int64
}

// Error implements the error interface.
func (e *UploadSessionsSaturatedError) Error() string {
	return fmt.Sprintf("open upload sessions exceed the limit of %d; retry later", e.Limit)
}

// readBounded reads at most limit bytes of the request body, reporting
// an UploadTooLargeError when the body is longer.
func readBounded(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &UploadTooLargeError{Limit: limit}
		}
		return nil, err
	}
	return body, nil
}

// writeBodyError maps a body-read or buffering failure to the spec's
// error envelope: 404 for a released session, 413 for a cap, 429 for
// saturation, 400 otherwise.
func writeBodyError(w http.ResponseWriter, err error, code string) {
	var tooLarge *UploadTooLargeError
	var saturated *UploadsSaturatedError
	var sessionsFull *UploadSessionsSaturatedError
	var stagedFull *StagedBytesSaturatedError
	var unknown *UploadUnknownError
	switch {
	case errors.As(err, &unknown):
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", err.Error())
	case errors.As(err, &tooLarge):
		writeOCIError(w, http.StatusRequestEntityTooLarge, code, err.Error())
	case errors.As(err, &saturated), errors.As(err, &sessionsFull), errors.As(err, &stagedFull):
		writeOCIError(w, http.StatusTooManyRequests, "TOOMANYREQUESTS", err.Error())
	default:
		writeOCIError(w, http.StatusBadRequest, code, err.Error())
	}
}

func newUploadID() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// manifestDigest is the Docker-Content-Digest of a manifest served under
// reference: its digest under the algorithm a digest reference names, or
// under the default algorithm for a tag.
func manifestDigest(reference string, body []byte) string {
	algorithm := ociregistry.DefaultDigestAlgorithm
	if a, _, err := ociregistry.ParseDigest(reference); err == nil {
		algorithm = a
	}
	digest, err := ociregistry.ComputeDigest(algorithm, body)
	if err != nil {
		return ""
	}
	return digest
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeOCIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]interface{}{
		"errors": []map[string]interface{}{{
			"code":    code,
			"message": message,
		}},
	})
}

// writeLookupError answers a failed lookup: a miss is 404 with code, a
// malformed digest is 400 DIGEST_INVALID, and anything else is a server
// error whose backend detail is logged, not sent.
func (h *OCIDistHandlers) writeLookupError(w http.ResponseWriter, r *http.Request, err error, code string) {
	var badDigest ociregistry.InvalidDigestError
	switch {
	case ociregistry.IsNotFound(err):
		writeOCIError(w, http.StatusNotFound, code, err.Error())
	case errors.As(err, &badDigest):
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", err.Error())
	default:
		h.logger.Error("registry lookup failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
	}
}

// writePutManifestError answers a refused manifest PUT: a body that is not
// a valid manifest, or whose digest does not match, is 400
// MANIFEST_INVALID; anything else is a server error whose detail is
// logged, not sent.
func (h *OCIDistHandlers) writePutManifestError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid ociregistry.InvalidManifestError
	var mismatch ociregistry.DigestMismatchError
	var badDigest ociregistry.InvalidDigestError
	if errors.As(err, &invalid) || errors.As(err, &mismatch) || errors.As(err, &badDigest) {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", err.Error())
		return
	}
	h.logger.Error("registry manifest put failed", "path", r.URL.Path, "error", err)
	writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
}
