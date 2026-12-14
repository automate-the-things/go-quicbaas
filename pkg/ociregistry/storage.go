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

package ociregistry

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// Entity type prefixes for QuicBaaS storage.
	entityTypeBlob     = "registry_blob"
	entityTypeManifest = "registry_manifest"
	entityTypeTag      = "registry_tag"
	// entityTypeBlobRepo links a blob digest to a repository it was
	// pushed (or its manifest was put) to; blob content itself stays
	// deduplicated under entityTypeBlob.
	entityTypeBlobRepo = "registry_blob_repo"
	// entityTypeBlobSize holds a blob's length in decimal, so its size
	// is known without reading its content.
	entityTypeBlobSize = "registry_blob_size"
	// entityTypeBlobSealed is the record, under a blob's digest, by which
	// an earlier registry that encrypted at rest named the envelope it
	// stored instead of the blob. It is read only to refuse such a blob
	// with SealedBlobError, and deleted with the blob.
	entityTypeBlobSealed = "registry_blob_sealed"
	// entityTypeUploadPart holds the chunks of a blob upload that is
	// still open; they are streamed into the blob when it commits.
	entityTypeUploadPart = "registry_upload_part"

	// Default TTL for blobs (0 = no expiration).
	defaultBlobTTL = 0
)

// ImageManifest represents an OCI image manifest.
type ImageManifest struct {
	// SchemaVersion is the image manifest schema version.
	SchemaVersion int `json:"schemaVersion"`

	// MediaType is the manifest media type.
	MediaType string `json:"mediaType"`

	// Config is the image configuration descriptor.
	Config Descriptor `json:"config"`

	// Layers are the layer descriptors.
	Layers []Descriptor `json:"layers"`

	// Annotations are optional annotations.
	Annotations map[string]string `json:"annotations,omitempty"`

	// ArtifactType is the artifact's type when the manifest is an
	// artifact rather than an image (OCI image spec 1.1).
	ArtifactType string `json:"artifactType,omitempty"`

	// Subject is the manifest this one refers to (a signature, an
	// SBOM, an attestation); the referrers API lists manifests by it.
	Subject *Descriptor `json:"subject,omitempty"`

	// ContentSize is the size of the manifest as pushed, recorded so
	// the referrers API can describe the manifest without its bytes.
	ContentSize int64 `json:"contentSize,omitempty"`

	// ContentDigest is the digest of the manifest bytes as pushed through
	// the distribution API; those bytes are stored as a blob under it and
	// served unchanged. It is empty for manifests written by Push.
	ContentDigest string `json:"contentDigest,omitempty"`

	// Manifests are the child descriptors of an image index.
	Manifests []Descriptor `json:"manifests,omitempty"`

	// Reference is the image reference (repository:tag or digest).
	Reference string `json:"reference,omitempty"`

	// CreatedAt is when the manifest was stored.
	CreatedAt time.Time `json:"created_at,omitempty"`

	// UpdatedAt is when the manifest was last updated.
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// Descriptor describes a content-addressable blob.
type Descriptor struct {
	// MediaType is the media type of the referenced content.
	MediaType string `json:"mediaType"`

	// Digest is the content digest.
	Digest string `json:"digest"`

	// Size is the size in bytes.
	Size int64 `json:"size"`

	// Annotations are optional annotations.
	Annotations map[string]string `json:"annotations,omitempty"`

	// ArtifactType is the referenced artifact's type; set on the
	// descriptors the referrers API returns.
	ArtifactType string `json:"artifactType,omitempty"`
}

// ListOptions configures manifest listing behavior.
type ListOptions struct {
	// Repository filters by repository name: only its tag references
	// ("repo:tag") are listed, not its digest references.
	Repository string

	// Prefix filters by tag prefix when Repository is set, and by
	// whole-reference prefix otherwise.
	Prefix string

	// Limit is the maximum number of results to return.
	Limit int

	// Cursor is the pagination cursor from a previous query.
	Cursor string

	// IncludeTags includes tag information in results.
	IncludeTags bool

	// Strict fails the listing when a listed manifest cannot be read or
	// decoded instead of skipping it. Garbage collection needs the
	// complete reference set, so it lists strictly.
	Strict bool
}

// ListResult contains the results of a manifest list operation.
type ListResult struct {
	// Manifests are the matching manifests.
	Manifests []ImageManifest

	// NextCursor is the cursor for the next page of results.
	NextCursor string

	// HasMore indicates if there are more results.
	HasMore bool
}

// QuicBaaSStorage provides QuicBaaS-backed storage for the registry.
type QuicBaaSStorage struct {
	client    QuicBaaSStorageClient
	namespace string
	closed    atomic.Bool
	// blobLocks serialises the streamed writers of one digest.
	blobLocks refLocker
}

// QuicBaaSStorageClient defines the QuicBaaS client interface for storage operations.
type QuicBaaSStorageClient interface {
	// Put stores a key-value pair with optional TTL.
	Put(ctx context.Context, entityType, key string, value []byte, ttl time.Duration) error

	// Get retrieves a value by key.
	Get(ctx context.Context, entityType, key string) ([]byte, bool, error)

	// Delete removes a key.
	Delete(ctx context.Context, entityType, key string) error

	// List lists keys matching a prefix.
	List(ctx context.Context, entityType, prefix string, limit int, cursor string) (keys []string, nextCursor string, hasMore bool, err error)
}

// objectSizer is the optional metadata read of a storage client: the
// stored size of an object, read without its bytes. BlobSize uses it when
// a blob has no valid size record.
type objectSizer interface {
	Size(ctx context.Context, entityType, key string) (size int64, found bool, err error)
}

// errBlobSizeUnavailable reports a blob with no size record on a storage
// client that cannot read object sizes from metadata.
var errBlobSizeUnavailable = errors.New("blob size record missing and the storage client has no size metadata")

// StorageOption is a functional option for configuring QuicBaaSStorage.
type StorageOption func(*QuicBaaSStorage)

// WithNamespace sets the storage namespace.
func WithStorageNamespace(ns string) StorageOption {
	return func(s *QuicBaaSStorage) {
		s.namespace = ns
	}
}

// NewQuicBaaSStorage creates a new QuicBaaSStorage instance.
func NewQuicBaaSStorage(client QuicBaaSStorageClient, opts ...StorageOption) (*QuicBaaSStorage, error) {
	if client == nil {
		return nil, NilClientError{Client: "quicbaas"}
	}

	s := &QuicBaaSStorage{
		client:    client,
		namespace: "registry",
	}

	for _, opt := range opts {
		opt(s)
	}

	return s, nil
}

// StoreBlob stores a blob by its digest.
func (s *QuicBaaSStorage) StoreBlob(ctx context.Context, digest string, content []byte) error {
	if ctx == nil {
		return NilContextError{Operation: "StoreBlob"}
	}
	if err := s.validateDigest(digest); err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}
	// Blobs are content-addressed and shared across repositories: bytes
	// that do not hash to the digest would replace another image's content.
	if actual := contentDigest(digest, content); actual != digest {
		return DigestMismatchError{Expected: digest, Actual: actual}
	}

	key := s.blobKey(digest)
	if err := s.client.Put(ctx, entityTypeBlob, key, content, defaultBlobTTL); err != nil {
		return ErrStorageError{Operation: "store_blob", Key: digest, Cause: err}
	}
	if err := s.putBlobSize(ctx, digest, int64(len(content))); err != nil {
		return err
	}

	return nil
}

// objectStreamer is the optional QuicBaaSStorageClient capability that
// stores a value from a reader without holding it in memory. verify is
// called once r is read in full, before the value becomes visible under
// key; an error it returns refuses the value.
type objectStreamer interface {
	PutStream(ctx context.Context, entityType, key string, r io.Reader, size int64, verify func() error) error
}

// StoreBlobStream stores the size bytes read from r as the blob digest
// names. The bytes are hashed as they stream and are made visible under
// the blob's key only once they hash to digest: content that does not is
// refused and never replaces or shadows the stored blob. A blob already
// stored is not rewritten: its digest names the same bytes.
func (s *QuicBaaSStorage) StoreBlobStream(ctx context.Context, digest string, r io.Reader, size int64) error {
	if ctx == nil {
		return NilContextError{Operation: "StoreBlobStream"}
	}
	if err := s.validateDigest(digest); err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}
	streamer, ok := s.client.(objectStreamer)
	if !ok {
		content, err := io.ReadAll(io.LimitReader(r, size+1))
		if err != nil {
			return ErrStorageError{Operation: "store_blob", Key: digest, Cause: err}
		}
		return s.StoreBlob(ctx, digest, content)
	}
	// Only the blob object proves the blob is stored: a size record can
	// outlive it (a DeleteBlob that failed halfway, or an earlier registry
	// that stored the blob encrypted under another digest).
	unlock := s.blobLocks.lock(digest)
	defer unlock()
	if stored, found, err := s.storedBlobSize(ctx, streamer, digest); err != nil {
		return err
	} else if found {
		return s.putBlobSize(ctx, digest, stored)
	}
	algorithm, _, err := ParseDigest(digest)
	if err != nil {
		return err
	}
	h, err := NewDigestHash(algorithm)
	if err != nil {
		return err
	}
	var mismatch *DigestMismatchError
	verify := func() error {
		if actual := algorithm + ":" + hex.EncodeToString(h.Sum(nil)); actual != digest {
			mismatch = &DigestMismatchError{Expected: digest, Actual: actual}
			return *mismatch
		}
		return nil
	}
	if err := streamer.PutStream(ctx, entityTypeBlob, s.blobKey(digest), io.TeeReader(r, h), size, verify); err != nil {
		if mismatch != nil {
			return *mismatch
		}
		return ErrStorageError{Operation: "store_blob", Key: digest, Cause: err}
	}
	return s.putBlobSize(ctx, digest, size)
}


// storedBlobSize reports whether the blob object at digest is stored, and
// its size, read from the object's metadata when the client can, else from
// its bytes.
func (s *QuicBaaSStorage) storedBlobSize(ctx context.Context, client any, digest string) (int64, bool, error) {
	key := s.blobKey(digest)
	if sizer, ok := client.(objectSizer); ok {
		size, found, err := sizer.Size(ctx, entityTypeBlob, key)
		if err == nil {
			return size, found, nil
		}
		if !errors.Is(err, errBlobSizeUnavailable) {
			return 0, false, ErrStorageError{Operation: "blob_exists", Key: digest, Cause: err}
		}
	}
	content, found, err := s.getObject(ctx, entityTypeBlob, key)
	if err != nil {
		return 0, false, ErrStorageError{Operation: "blob_exists", Key: digest, Cause: err}
	}
	return int64(len(content)), found, nil
}

// StoreUploadPart stores part index of the open upload uploadID.
func (s *QuicBaaSStorage) StoreUploadPart(ctx context.Context, uploadID string, index int, part []byte) error {
	key, err := s.uploadPartKey(uploadID, index)
	if err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}
	if err := s.client.Put(ctx, entityTypeUploadPart, key, part, 0); err != nil {
		return ErrStorageError{Operation: "store_upload_part", Key: key, Cause: err}
	}
	return nil
}

// DeleteUploadParts removes the first parts parts of upload uploadID.
func (s *QuicBaaSStorage) DeleteUploadParts(ctx context.Context, uploadID string, parts int) error {
	var first error
	for i := 0; i < parts; i++ {
		key, err := s.uploadPartKey(uploadID, i)
		if err != nil {
			return err
		}
		if err := s.client.Delete(ctx, entityTypeUploadPart, key); err != nil && first == nil {
			first = ErrStorageError{Operation: "delete_upload_part", Key: key, Cause: err}
		}
	}
	return first
}

// ListUploads returns every upload that has parts staged, by upload ID,
// with the number of parts to discard it: one past its highest part
// index.
func (s *QuicBaaSStorage) ListUploads(ctx context.Context) (map[string]int, error) {
	if s.closed.Load() {
		return nil, RegistryClosedError{}
	}
	prefix := s.namespace + "/uploads/"
	uploads := make(map[string]int)
	cursor := ""
	for {
		keys, next, more, err := s.client.List(ctx, entityTypeUploadPart, prefix, 1000, cursor)
		if err != nil {
			return nil, ErrStorageError{Operation: "list_upload_parts", Key: prefix, Cause: err}
		}
		for _, key := range keys {
			id, index, ok := strings.Cut(strings.TrimPrefix(key, prefix), "/")
			n, err := strconv.Atoi(index)
			if !ok || err != nil || n < 0 || id == "" || !isLowerHex(id) {
				continue
			}
			uploads[id] = max(uploads[id], n+1)
		}
		if !more || next == "" {
			return uploads, nil
		}
		cursor = next
	}
}

// uploadParts reads the parts of upload uploadID in order, holding one
// part in memory at a time.
func (s *QuicBaaSStorage) uploadParts(ctx context.Context, uploadID string, parts int) io.Reader {
	return &uploadPartReader{ctx: ctx, s: s, id: uploadID, parts: parts}
}

func (s *QuicBaaSStorage) uploadPartKey(uploadID string, index int) (string, error) {
	if uploadID == "" || !isLowerHex(uploadID) || index < 0 {
		return "", UploadPartKeyError{UploadID: uploadID, Index: index}
	}
	return s.namespace + "/uploads/" + uploadID + "/" + strconv.Itoa(index), nil
}

// UploadPartKeyError reports an upload ID or part index that names no
// upload part.
type UploadPartKeyError struct {
	UploadID string
	Index    int
}

func (e UploadPartKeyError) Error() string {
	return "ociregistry: invalid upload part " + strconv.Quote(e.UploadID) + "/" + strconv.Itoa(e.Index)
}

// UploadPartMissingError reports an upload part that is not stored.
type UploadPartMissingError struct {
	UploadID string
	Index    int
}

func (e UploadPartMissingError) Error() string {
	return "ociregistry: upload part " + e.UploadID + "/" + strconv.Itoa(e.Index) + " is missing"
}

type uploadPartReader struct {
	ctx   context.Context
	s     *QuicBaaSStorage
	id    string
	parts int
	next  int
	cur   []byte
}

func (r *uploadPartReader) Read(p []byte) (int, error) {
	for len(r.cur) == 0 {
		if r.next >= r.parts {
			return 0, io.EOF
		}
		key, err := r.s.uploadPartKey(r.id, r.next)
		if err != nil {
			return 0, err
		}
		part, found, err := r.s.getObject(r.ctx, entityTypeUploadPart, key)
		if err != nil {
			return 0, ErrStorageError{Operation: "read_upload_part", Key: key, Cause: err}
		}
		if !found {
			return 0, UploadPartMissingError{UploadID: r.id, Index: r.next}
		}
		r.cur = part
		r.next++
	}
	n := copy(p, r.cur)
	r.cur = r.cur[n:]
	return n, nil
}

// putBlobSize writes the size record of the blob at digest.
func (s *QuicBaaSStorage) putBlobSize(ctx context.Context, digest string, size int64) error {
	value := []byte(strconv.FormatInt(size, 10))
	if err := s.client.Put(ctx, entityTypeBlobSize, s.blobKey(digest), value, defaultBlobTTL); err != nil {
		return ErrStorageError{Operation: "store_blob_size", Key: digest, Cause: err}
	}
	return nil
}

// BlobSize returns the length of the blob at digest from its size
// record, without reading the content. A blob stored before size
// records existed is read once (digest-verified) and its size record
// written, so the next call is cheap. A missing blob is
// BlobNotFoundError.
func (s *QuicBaaSStorage) BlobSize(ctx context.Context, digest string) (int64, error) {
	if ctx == nil {
		return 0, NilContextError{Operation: "BlobSize"}
	}
	if err := s.validateDigest(digest); err != nil {
		return 0, err
	}
	if s.closed.Load() {
		return 0, RegistryClosedError{}
	}

	value, found, err := s.getObject(ctx, entityTypeBlobSize, s.blobKey(digest))
	if err != nil {
		return 0, ErrStorageError{Operation: "blob_size", Key: digest, Cause: err}
	}
	if found {
		size, perr := strconv.ParseInt(string(value), 10, 64)
		if perr == nil && size >= 0 {
			return size, nil
		}
		// A malformed record is rebuilt from the object metadata below.
	}
	// The blob's bytes are never loaded to learn its size: the stored
	// object's metadata carries it.
	sizer, ok := s.client.(objectSizer)
	if !ok {
		return 0, ErrStorageError{Operation: "blob_size", Key: digest, Cause: errBlobSizeUnavailable}
	}
	size, found, err := sizer.Size(ctx, entityTypeBlob, s.blobKey(digest))
	if err != nil {
		return 0, ErrStorageError{Operation: "blob_size", Key: digest, Cause: err}
	}
	if !found || size < 0 {
		return 0, BlobNotFoundError{Digest: digest}
	}
	if err := s.putBlobSize(ctx, digest, size); err != nil {
		return 0, err
	}
	return size, nil
}

// GetBlob retrieves a blob by its digest.
func (s *QuicBaaSStorage) GetBlob(ctx context.Context, digest string) ([]byte, error) {
	if ctx == nil {
		return nil, NilContextError{Operation: "GetBlob"}
	}
	if err := s.validateDigest(digest); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, RegistryClosedError{}
	}

	key := s.blobKey(digest)
	content, found, err := s.getObject(ctx, entityTypeBlob, key)
	if err != nil {
		return nil, ErrStorageError{Operation: "get_blob", Key: digest, Cause: err}
	}
	if !found {
		if _, sealed, err := s.getObject(ctx, entityTypeBlobSealed, key); err != nil {
			return nil, ErrStorageError{Operation: "get_blob", Key: digest, Cause: err}
		} else if sealed {
			return nil, SealedBlobError{Digest: digest}
		}
		return nil, BlobNotFoundError{Digest: digest}
	}
	// The backend is not trusted to return what was stored: a blob is
	// served only when its bytes hash to the digest that names it.
	if got := contentDigest(digest, content); got != digest {
		return nil, DigestMismatchError{Expected: digest, Actual: got}
	}

	return content, nil
}

// LinkBlob records that the blob at digest is visible in repository name.
func (s *QuicBaaSStorage) LinkBlob(ctx context.Context, name, digest string) error {
	if ctx == nil {
		return NilContextError{Operation: "LinkBlob"}
	}
	if err := s.validateDigest(digest); err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}

	key := s.blobRepoKey(name, digest)
	if err := s.client.Put(ctx, entityTypeBlobRepo, key, []byte{1}, defaultBlobTTL); err != nil {
		return ErrStorageError{Operation: "link_blob", Key: digest, Cause: err}
	}
	return nil
}

// BlobLinked reports whether the blob at digest is visible in repository
// name.
func (s *QuicBaaSStorage) BlobLinked(ctx context.Context, name, digest string) (bool, error) {
	if ctx == nil {
		return false, NilContextError{Operation: "BlobLinked"}
	}
	if err := s.validateDigest(digest); err != nil {
		return false, err
	}
	if s.closed.Load() {
		return false, RegistryClosedError{}
	}

	_, found, err := s.getObject(ctx, entityTypeBlobRepo, s.blobRepoKey(name, digest))
	if err != nil {
		return false, ErrStorageError{Operation: "blob_linked", Key: digest, Cause: err}
	}
	return found, nil
}

// DeleteBlob removes a blob by its digest.
func (s *QuicBaaSStorage) DeleteBlob(ctx context.Context, digest string) error {
	if ctx == nil {
		return NilContextError{Operation: "DeleteBlob"}
	}
	if err := s.validateDigest(digest); err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}

	key := s.blobKey(digest)
	if err := s.client.Delete(ctx, entityTypeBlob, key); err != nil {
		return ErrStorageError{Operation: "delete_blob", Key: digest, Cause: err}
	}
	if err := s.client.Delete(ctx, entityTypeBlobSize, key); err != nil {
		return ErrStorageError{Operation: "delete_blob_size", Key: digest, Cause: err}
	}
	if err := s.client.Delete(ctx, entityTypeBlobSealed, key); err != nil {
		return ErrStorageError{Operation: "delete_sealed_blob", Key: digest, Cause: err}
	}

	return nil
}

// BlobExists checks if a blob exists.
func (s *QuicBaaSStorage) BlobExists(ctx context.Context, digest string) (bool, error) {
	if ctx == nil {
		return false, NilContextError{Operation: "BlobExists"}
	}
	if err := s.validateDigest(digest); err != nil {
		return false, err
	}
	if s.closed.Load() {
		return false, RegistryClosedError{}
	}

	key := s.blobKey(digest)
	_, found, err := s.getObject(ctx, entityTypeBlob, key)
	if err != nil {
		return false, ErrStorageError{Operation: "blob_exists", Key: digest, Cause: err}
	}
	return found, nil
}

// StoreManifest stores an image manifest.
func (s *QuicBaaSStorage) StoreManifest(ctx context.Context, ref string, manifest *ImageManifest) error {
	if ctx == nil {
		return NilContextError{Operation: "StoreManifest"}
	}
	if err := s.validateReference(ref); err != nil {
		return err
	}
	if manifest == nil {
		return InvalidManifestError{Reference: ref, Reason: "manifest is nil"}
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}

	// Set metadata
	now := time.Now().UTC()
	manifest.Reference = ref
	if manifest.CreatedAt.IsZero() {
		manifest.CreatedAt = now
	}
	manifest.UpdatedAt = now

	// Serialize manifest
	data, err := json.Marshal(manifest)
	if err != nil {
		return ErrStorageError{Operation: "marshal_manifest", Cause: err}
	}

	key := s.manifestKey(ref)
	tagged := !isDigestReference(ref)

	// A tag's manifest record is what readers resolve, so remember the
	// record it held before: if the tag mapping cannot be written, the
	// previous record is put back and the tag stays on the old image.
	var previous []byte
	var hadPrevious bool
	if tagged {
		prev, found, err := s.getObject(ctx, entityTypeManifest, key)
		if err != nil {
			return ErrStorageError{Operation: "get_manifest", Key: ref, Cause: err}
		}
		previous, hadPrevious = prev, found
	}

	// Store manifest by reference
	if err := s.client.Put(ctx, entityTypeManifest, key, data, 0); err != nil {
		return ErrStorageError{Operation: "store_manifest", Key: ref, Cause: err}
	}

	// If reference is a tag (not a digest), store tag mapping
	if tagged {
		if err := s.storeTag(ctx, ref, manifest.Config.Digest); err != nil {
			if restoreErr := s.restoreManifestRecord(ctx, key, previous, hadPrevious); restoreErr != nil {
				return errors.Join(err, ErrStorageError{Operation: "restore_manifest", Key: ref, Cause: restoreErr})
			}
			return err
		}
	}

	return nil
}

// restoreManifestRecord puts back the manifest record a failed tag push
// replaced, or removes the new record when the tag had none before.
func (s *QuicBaaSStorage) restoreManifestRecord(ctx context.Context, key string, previous []byte, hadPrevious bool) error {
	if hadPrevious {
		return s.client.Put(ctx, entityTypeManifest, key, previous, 0)
	}
	return s.client.Delete(ctx, entityTypeManifest, key)
}

// GetManifest retrieves an image manifest.
func (s *QuicBaaSStorage) GetManifest(ctx context.Context, ref string) (*ImageManifest, error) {
	if ctx == nil {
		return nil, NilContextError{Operation: "GetManifest"}
	}
	if err := s.validateReference(ref); err != nil {
		return nil, err
	}
	if s.closed.Load() {
		return nil, RegistryClosedError{}
	}

	key := s.manifestKey(ref)
	data, found, err := s.getObject(ctx, entityTypeManifest, key)
	if err != nil {
		return nil, ErrStorageError{Operation: "get_manifest", Key: ref, Cause: err}
	}
	if !found {
		return nil, ManifestNotFoundError{Reference: ref}
	}

	var manifest ImageManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, ErrStorageError{Operation: "unmarshal_manifest", Cause: err}
	}

	return &manifest, nil
}

// DeleteManifest removes an image manifest.
func (s *QuicBaaSStorage) DeleteManifest(ctx context.Context, ref string) error {
	if ctx == nil {
		return NilContextError{Operation: "DeleteManifest"}
	}
	if err := s.validateReference(ref); err != nil {
		return err
	}
	if s.closed.Load() {
		return RegistryClosedError{}
	}

	key := s.manifestKey(ref)
	if err := s.client.Delete(ctx, entityTypeManifest, key); err != nil {
		return ErrStorageError{Operation: "delete_manifest", Key: ref, Cause: err}
	}

	// Remove tag if applicable
	if !isDigestReference(ref) {
		_ = s.deleteTag(ctx, ref)
	}

	return nil
}

// ManifestExists checks if a manifest exists.
func (s *QuicBaaSStorage) ManifestExists(ctx context.Context, ref string) (bool, error) {
	if ctx == nil {
		return false, NilContextError{Operation: "ManifestExists"}
	}
	if err := s.validateReference(ref); err != nil {
		return false, err
	}
	if s.closed.Load() {
		return false, RegistryClosedError{}
	}

	key := s.manifestKey(ref)
	// Read through the client, not getObject: a live record whose bytes
	// are missing exists, and the no-overwrite guard must not take it as
	// absent and replace it.
	_, found, err := s.client.Get(ctx, entityTypeManifest, key)
	if err != nil {
		return false, ErrStorageError{Operation: "manifest_exists", Key: ref, Cause: err}
	}

	return found, nil
}

// ListManifests lists manifests matching the given options.
func (s *QuicBaaSStorage) ListManifests(ctx context.Context, opts ListOptions) (*ListResult, error) {
	if ctx == nil {
		return nil, NilContextError{Operation: "ListManifests"}
	}
	if s.closed.Load() {
		return nil, RegistryClosedError{}
	}

	// Manifests live under manifestKey(ref), ref being "repo:tag" or
	// "repo@digest". A repository filter selects that repository's tags;
	// Prefix then narrows the tag, or the whole ref with no repository.
	prefix := s.manifestKey("")
	if opts.Repository != "" {
		prefix += opts.Repository + ":"
	}
	prefix += opts.Prefix

	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}

	// List manifest keys
	keys, nextCursor, hasMore, err := s.client.List(ctx, entityTypeManifest, prefix, limit, opts.Cursor)
	if err != nil {
		return nil, ErrStorageError{Operation: "list_manifests", Cause: err}
	}

	// Fetch manifests
	manifests := make([]ImageManifest, 0, len(keys))
	for _, key := range keys {
		data, found, err := s.client.Get(ctx, entityTypeManifest, key)
		if err != nil {
			if opts.Strict {
				return nil, ErrStorageError{Operation: "list_manifests", Key: key, Cause: err}
			}
			continue
		}
		if !found {
			// A catalog miss: the manifest was deleted since it was
			// listed, so it references nothing. Bytes missing behind a
			// live catalog entry are an error, handled above.
			continue
		}

		var manifest ImageManifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			if opts.Strict {
				return nil, ErrStorageError{Operation: "unmarshal_manifest", Key: key, Cause: err}
			}
			continue
		}
		manifests = append(manifests, manifest)
	}

	return &ListResult{
		Manifests:  manifests,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// Close closes the storage.
func (s *QuicBaaSStorage) Close() error {
	s.closed.Store(true)
	return nil
}

// Helper methods

// blobKey generates the storage key for a blob.
// getObject reads one object for a single-object lookup, where a
// catalog entry whose bytes are missing from the backend reads as not
// found, as a deleted object does. Listings call s.client.Get directly,
// so a Strict listing fails on missing bytes instead of omitting them.
func (s *QuicBaaSStorage) getObject(ctx context.Context, entityType, key string) ([]byte, bool, error) {
	data, found, err := s.client.Get(ctx, entityType, key)
	if errors.As(err, &ObjectBytesMissingError{}) {
		return nil, false, nil
	}
	return data, found, err
}

func (s *QuicBaaSStorage) blobKey(digest string) string {
	return s.namespace + "/blobs/" + normalizeDigest(digest)
}

// blobRepoKey is the key of the link that makes the blob at digest
// visible in repository name. The separator is "/_blobs/" rather than
// "@" because object-store catalog paths admit only letters, digits,
// '-', '_', '.' and '/'; an OCI repository path component cannot start
// with '_', so the key stays unambiguous.
func (s *QuicBaaSStorage) blobRepoKey(name, digest string) string {
	return s.namespace + "/repos/" + name + "/_blobs/" + normalizeDigest(digest)
}

// manifestKey generates the storage key for a manifest.
func (s *QuicBaaSStorage) manifestKey(ref string) string {
	return s.namespace + "/manifests/" + ref
}

// tagKey generates the storage key for a tag.
func (s *QuicBaaSStorage) tagKey(ref string) string {
	return s.namespace + "/tags/" + ref
}

// storeTag stores a tag-to-digest mapping.
func (s *QuicBaaSStorage) storeTag(ctx context.Context, ref, digest string) error {
	key := s.tagKey(ref)
	return s.client.Put(ctx, entityTypeTag, key, []byte(digest), 0)
}

// deleteTag removes a tag mapping.
func (s *QuicBaaSStorage) deleteTag(ctx context.Context, ref string) error {
	key := s.tagKey(ref)
	return s.client.Delete(ctx, entityTypeTag, key)
}

// validateDigest validates a content digest.
func (s *QuicBaaSStorage) validateDigest(digest string) error {
	if digest == "" {
		return InvalidDigestError{Reason: "digest is empty"}
	}
	// Basic validation: should be algorithm:hash format
	if !strings.Contains(digest, ":") {
		return InvalidDigestError{Digest: digest, Reason: "missing algorithm prefix"}
	}
	parts := strings.SplitN(digest, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return InvalidDigestError{Digest: digest, Reason: "invalid format"}
	}
	// Validate algorithm
	switch parts[0] {
	case "sha256", "sha512", "sha384":
		// Valid algorithms
	default:
		return InvalidDigestError{Digest: digest, Reason: "unsupported algorithm: " + parts[0]}
	}
	return nil
}

// contentDigest hashes content with the algorithm named by digest (already
// checked by validateDigest) and returns the result in the same
// "algorithm:hex" form.
func contentDigest(digest string, content []byte) string {
	algorithm, _, _ := strings.Cut(digest, ":")
	var h hash.Hash
	switch algorithm {
	case "sha512":
		h = sha512.New()
	case "sha384":
		h = sha512.New384()
	default:
		h = sha256.New()
	}
	h.Write(content)
	return algorithm + ":" + hex.EncodeToString(h.Sum(nil))
}

// validateReference validates an image reference.
func (s *QuicBaaSStorage) validateReference(ref string) error {
	if ref == "" {
		return InvalidImageRefError{Reason: "reference is empty"}
	}
	// References can be:
	// - repository:tag (e.g., "nginx:latest")
	// - repository@digest (e.g., "nginx@sha256:...")
	// - Just a digest (e.g., "sha256:...")
	return nil
}

// normalizeDigest normalizes a digest for storage key use.
func normalizeDigest(digest string) string {
	// Replace colon with slash for key compatibility
	return strings.ReplaceAll(digest, ":", "/")
}

// isDigestReference checks if a reference is a digest (not a tag).
func isDigestReference(ref string) bool {
	return strings.Contains(ref, "@sha256:") ||
		strings.Contains(ref, "@sha384:") ||
		strings.Contains(ref, "@sha512:") ||
		strings.HasPrefix(ref, "sha256:") ||
		strings.HasPrefix(ref, "sha384:") ||
		strings.HasPrefix(ref, "sha512:")
}
