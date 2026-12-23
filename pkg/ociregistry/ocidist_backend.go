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
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

// OCIDistBackend exposes the surface the OCI distribution-spec /v2/
// router needs. It is implemented by *Registry but kept as an
// interface in the rest/registry package so that package doesn't
// directly import pkg/registry/Registry — wiring crosses packages via
// the daemon command init code.
//
// The shape is intentionally narrower than the public Registry API:
// the spec speaks in (name, reference, digest) tuples and doesn't
// touch the OCI-image-as-a-whole concepts (Image, Layer) the
// platform-curated API uses.

// PutBlob persists a content-addressable blob and links it to repository
// name, the only repositories it is then visible in being those it was
// pushed (or its manifest was put) to. The digest is supplied by the
// caller and trusted (the /v2/ router does the integrity check before
// invoking this). The content itself is stored once per digest.
func (r *Registry) PutBlob(ctx context.Context, name, digest string, content []byte) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if err := checkRepositoryName(name); err != nil {
		return err
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "PutBlob"}
	}
	return r.storeLinkedBlob(ctx, name, digest, content)
}

// StageUploadPart stores one chunk of the open blob upload uploadID, so
// the upload is not held in memory while it is open.
func (r *Registry) StageUploadPart(ctx context.Context, uploadID string, index int, part []byte) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "StageUploadPart"}
	}
	return r.storage.StoreUploadPart(ctx, uploadID, index, part)
}

// CommitUpload streams the parts staged for uploadID into the blob digest
// names and links it to repository name. The parts stay stored: the
// caller discards them.
func (r *Registry) CommitUpload(ctx context.Context, name, uploadID string, parts int, digest string, size int64) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if err := checkRepositoryName(name); err != nil {
		return err
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "CommitUpload"}
	}
	if err := r.storage.StoreBlobStream(ctx, digest, r.storage.uploadParts(ctx, uploadID, parts), size); err != nil {
		return err
	}
	return r.storage.LinkBlob(ctx, name, digest)
}

// DiscardUpload deletes the parts staged for uploadID.
func (r *Registry) DiscardUpload(ctx context.Context, uploadID string, parts int) error {
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "DiscardUpload"}
	}
	return r.storage.DeleteUploadParts(ctx, uploadID, parts)
}

// ListUploads returns the uploads that have parts staged, by upload ID,
// with the number of parts DiscardUpload needs to delete them.
func (r *Registry) ListUploads(ctx context.Context) (map[string]int, error) {
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "ListUploads"}
	}
	return r.storage.ListUploads(ctx)
}

// GetBlob returns the bytes at the supplied digest in repository name. A
// blob not linked to name is not found there, whatever other repository
// holds it.
func (r *Registry) GetBlob(ctx context.Context, name, digest string) ([]byte, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := checkRepositoryName(name); err != nil {
		return nil, err
	}
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "GetBlob"}
	}
	linked, err := r.storage.BlobLinked(ctx, name, digest)
	if err != nil {
		return nil, err
	}
	if !linked {
		return nil, BlobNotFoundError{Digest: digest}
	}
	return r.storage.GetBlob(ctx, digest)
}

// BlobSize returns the length of the blob at digest in repository name
// without reading its content. A blob not linked to name is not found
// there.
func (r *Registry) BlobSize(ctx context.Context, name, digest string) (int64, error) {
	if err := r.checkState(); err != nil {
		return 0, err
	}
	if err := checkRepositoryName(name); err != nil {
		return 0, err
	}
	if r.storage == nil {
		return 0, StorageNotConfiguredError{Op: "BlobSize"}
	}
	linked, err := r.storage.BlobLinked(ctx, name, digest)
	if err != nil {
		return 0, err
	}
	if !linked {
		return 0, BlobNotFoundError{Digest: digest}
	}
	return r.storage.BlobSize(ctx, digest)
}

// BlobExists reports whether the blob is present in repository name.
func (r *Registry) BlobExists(ctx context.Context, name, digest string) (bool, error) {
	if err := r.checkState(); err != nil {
		return false, err
	}
	if err := checkRepositoryName(name); err != nil {
		return false, err
	}
	if r.storage == nil {
		return false, StorageNotConfiguredError{Op: "BlobExists"}
	}
	linked, err := r.storage.BlobLinked(ctx, name, digest)
	if err != nil || !linked {
		return false, err
	}
	return r.storage.BlobExists(ctx, digest)
}

// PutManifest persists a manifest under name:reference. The returned
// digest is the content-address of the manifest bytes themselves
// (sha256 of the raw body) — clients use this as the immutable
// reference for the artifact.
func (r *Registry) PutManifest(ctx context.Context, name, reference, mediaType string, content []byte) (string, error) {
	if err := r.checkState(); err != nil {
		return "", err
	}
	if err := checkRepositoryName(name); err != nil {
		return "", err
	}
	if r.storage == nil {
		return "", StorageNotConfiguredError{Op: "PutManifest"}
	}
	// A digest reference names content: the body must hash to it under
	// the algorithm the reference names, or a client could replace what
	// another reference points at. A tag never carries a colon.
	if digestLike(reference) {
		if _, _, err := ParseDigest(reference); err != nil {
			return "", err
		}
		if digest := digestAs(reference, content); reference != digest {
			return "", DigestMismatchError{Expected: reference, Actual: digest}
		}
	}
	ref := refJoin(name, reference)
	// Parse the manifest so we can store it in the platform's
	// canonical ImageManifest shape. /v2/ clients send the OCI
	// manifest JSON directly; ImageManifest is a superset that
	// matches the OCI structure for SchemaVersion=2.
	manifest, err := decodeOCIManifest(content, mediaType)
	if err != nil {
		return "", err
	}
	// Signature annotations are set by the registry's signer only. A
	// /v2 client could otherwise store a manifest signed with any key
	// it controls. Refuse rather than strip: stripping would change
	// the content digest the client pushed.
	for key := range signatureAnnotations {
		if _, ok := manifest.Annotations[key]; ok {
			return "", InvalidManifestError{Reference: ref, Reason: "signature annotations are set only by the registry"}
		}
	}
	if err := r.checkLayersEncrypted(ref, manifest); err != nil {
		return "", err
	}
	// Every blob a pull of this manifest reads must already be in this
	// repository: a manifest cannot reach another repository's blobs.
	for _, d := range manifestBlobDigests(manifest) {
		linked, err := r.storage.BlobLinked(ctx, name, d)
		if err != nil {
			return "", err
		}
		if !linked {
			return "", InvalidManifestError{Reference: ref, Reason: "blob " + d + " is not in repository " + name}
		}
	}
	manifest.Reference = ref
	return r.publishManifest(ctx, name, reference, manifest, content)
}

// publishManifest stores body as a blob under its digest (the pushed bytes
// are what clients digest and sign, so they are served as-is), links it to
// name, writes the digest record and then, only when reference is a tag,
// the tag record LAST: a failed write never leaves a tag naming content
// whose digest does not resolve. It holds the digest ref's lock, then the
// tag ref's, across the record writes (the lock order DeleteManifest uses).
//
// The digest is taken under the algorithm a digest reference names, or
// the default algorithm for a tag.
func (r *Registry) publishManifest(ctx context.Context, name, reference string, manifest *ImageManifest, body []byte) (string, error) {
	digest := digestAs(reference, body)
	digestRef := refJoin(name, digest)
	unlockDigest := r.refLocks.lock(digestRef)
	defer unlockDigest()
	tagRef := ""
	if !isDigestReference(reference) {
		tagRef = refJoin(name, reference)
		unlockTag := r.refLocks.lock(tagRef)
		defer unlockTag()
	}
	return r.publishManifestLocked(ctx, name, tagRef, digest, manifest, body)
}

// publishManifestLocked is publishManifest for a caller already holding the
// digest ref's lock and, when tagRef is set, the tag ref's. digest is
// body's digest, the key both records resolve to.
func (r *Registry) publishManifestLocked(ctx context.Context, name, tagRef, digest string, manifest *ImageManifest, body []byte) (string, error) {
	if err := r.storeLinkedBlob(ctx, name, digest, body); err != nil {
		return "", err
	}
	manifest.ContentDigest = digest
	manifest.ContentSize = int64(len(body))
	// Each record names itself: the digest record's Reference is the
	// digest reference and the tag record's is the tag, so listings
	// see a tag once and the referrers scan finds the digest record.
	digestRecord := *manifest
	digestRecord.Reference = refJoin(name, digest)
	if err := r.storage.StoreManifest(ctx, digestRecord.Reference, &digestRecord); err != nil {
		return "", err
	}
	if tagRef != "" {
		tagRecord := *manifest
		tagRecord.Reference = tagRef
		if err := r.storage.StoreManifest(ctx, tagRef, &tagRecord); err != nil {
			return "", err
		}
	}
	return digest, nil
}

// GetManifest returns the manifest bytes + media type for name:reference.
func (r *Registry) GetManifest(ctx context.Context, name, reference string) (string, []byte, error) {
	if err := r.checkState(); err != nil {
		return "", nil, err
	}
	if err := checkRepositoryName(name); err != nil {
		return "", nil, err
	}
	if r.storage == nil {
		return "", nil, StorageNotConfiguredError{Op: "GetManifest"}
	}
	ref := refJoin(name, reference)
	manifest, err := r.storage.GetManifest(ctx, ref)
	if err != nil {
		return "", nil, err
	}
	body, err := r.manifestBody(ctx, manifest)
	if err != nil {
		return "", nil, err
	}
	// Only a manifest media type is ever served as Content-Type: a
	// manifest stored through another path keeps its bytes, not a type a
	// browser would render.
	mediaType := manifest.MediaType
	if !isManifestMediaType(mediaType) {
		mediaType = defaultManifestMediaType
	}
	return mediaType, body, nil
}

// DeleteManifest removes a tag mapping. Blob GC happens via the
// platform-curated Delete; OCI clients expect this endpoint to be
// fast and not cascade.
func (r *Registry) DeleteManifest(ctx context.Context, name, reference string) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if err := checkRepositoryName(name); err != nil {
		return err
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "DeleteManifest"}
	}
	if !digestLike(reference) {
		return r.storage.DeleteManifest(ctx, refJoin(name, reference))
	}
	if _, _, err := ParseDigest(reference); err != nil {
		return err
	}
	// Deleting by digest deletes the content, so every tag that names it
	// goes too. The whole repository is listed before anything is deleted:
	// a listing that fails leaves every record in place. The digest ref's
	// lock is held throughout (then each tag ref's, the order
	// publishManifest uses), so no tag for this digest is published
	// between the listing and the final delete.
	unlock := r.refLocks.lock(refJoin(name, reference))
	defer unlock()
	var tags []string
	cursor := ""
	for {
		res, err := r.storage.ListManifests(ctx, ListOptions{Repository: name, Limit: 500, Cursor: cursor, Strict: true})
		if err != nil {
			return err
		}
		for i := range res.Manifests {
			m := &res.Manifests[i]
			tag := strings.TrimPrefix(m.Reference, name+":")
			if tag == m.Reference || isDigestReference(tag) || m.ContentDigest != reference {
				continue
			}
			tags = append(tags, m.Reference)
		}
		if !res.HasMore || res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	for _, ref := range tags {
		if err := r.deleteTagIfDigest(ctx, ref, reference); err != nil {
			return err
		}
	}
	return r.storage.DeleteManifest(ctx, refJoin(name, reference))
}

// deleteTagIfDigest deletes the tag ref only while it still names
// digest. It holds ref's lock across the re-read and the delete, so a
// push or PUT that moved the tag to other content since the listing
// keeps it.
func (r *Registry) deleteTagIfDigest(ctx context.Context, ref, digest string) error {
	unlock := r.refLocks.lock(ref)
	defer unlock()
	m, err := r.storage.GetManifest(ctx, ref)
	if err != nil {
		var notFound ManifestNotFoundError
		if errors.As(err, &notFound) {
			return nil
		}
		return err
	}
	if m.ContentDigest != digest {
		return nil
	}
	return r.storage.DeleteManifest(ctx, ref)
}

// ListRepositories enumerates known repositories. We walk all
// manifests and project to the unique set of "name" prefixes.
func (r *Registry) ListRepositories(ctx context.Context, limit int) ([]string, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "ListRepositories"}
	}
	seen := map[string]struct{}{}
	cursor := ""
	for {
		res, err := r.storage.ListManifests(ctx, ListOptions{
			Limit:  500,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		for _, m := range res.Manifests {
			name, _ := splitOCIRef(m.Reference)
			if name == "" {
				continue
			}
			// The PutManifest path stores each manifest under
			// name:<algorithm>:<hex>, and a tagged push also under
			// name:tag. A digest-keyed record splits as
			// ("name:<algorithm>", "<hex>"), so it is mapped back to name
			// rather than skipped: a repository pushed only by digest,
			// or whose last tag was deleted, is still listed, and
			// `alpine:sha256` never shows up as a phantom repo.
			if repo, _, ok := splitDigestKey(m.Reference); ok {
				name = repo
			}
			seen[name] = struct{}{}
			if limit > 0 && len(seen) >= limit {
				break
			}
		}
		if !res.HasMore || res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// ListTags enumerates the tags within a repository. It walks every
// storage page by following the ListManifests cursor, so a repository
// whose manifests sort beyond the first page is still listed in full.
func (r *Registry) ListTags(ctx context.Context, name string) ([]string, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := checkRepositoryName(name); err != nil {
		return nil, err
	}
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "ListTags"}
	}
	tags := []string{}
	cursor := ""
	for {
		res, err := r.storage.ListManifests(ctx, ListOptions{
			Limit:  500,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		for _, m := range res.Manifests {
			repo, tag := splitOCIRef(m.Reference)
			if repo == name && tag != "" && !digestLike(tag) {
				tags = append(tags, tag)
			}
		}
		if !res.HasMore || res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	sort.Strings(tags)
	return tags, nil
}

// ListReferrers returns a descriptor for each manifest in repository
// name whose subject is digest (OCI distribution spec 1.1, referrers
// API). A non-empty artifactType keeps only the referrers of that
// type. Each manifest is stored once under its digest, so only those
// digest-keyed copies are considered and no referrer is listed twice.
// A subject with no referrers yields an empty list, not an error. The
// repository's digest-keyed manifests are listed strictly: a referrer
// manifest that cannot be read or decoded fails the listing, so a 200
// never hides an existing artifact.
func (r *Registry) ListReferrers(ctx context.Context, name, digest, artifactType string) ([]Descriptor, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := checkRepositoryName(name); err != nil {
		return nil, err
	}
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "ListReferrers"}
	}
	out := []Descriptor{}
	// A referrer is stored under the digest of whichever algorithm it was
	// pushed by, so the digest records of every accepted algorithm are
	// scanned.
	for _, algorithm := range DigestAlgorithms() {
		cursor := ""
		for {
			res, err := r.storage.ListManifests(ctx, ListOptions{
				Repository: name,
				Prefix:     algorithm + ":",
				Limit:      500,
				Cursor:     cursor,
				Strict:     true,
			})
			if err != nil {
				return nil, err
			}
			for i := range res.Manifests {
				m := &res.Manifests[i]
				if m.Subject == nil || m.Subject.Digest != digest {
					continue
				}
				repo, referrer, ok := splitDigestKey(m.Reference)
				if !ok || repo != name || !strings.HasPrefix(referrer, algorithm+":") {
					continue
				}
				desc := Descriptor{
					MediaType:    m.MediaType,
					Digest:       referrer,
					Size:         m.ContentSize,
					Annotations:  m.Annotations,
					ArtifactType: referrerArtifactType(m),
				}
				if artifactType != "" && desc.ArtifactType != artifactType {
					continue
				}
				out = append(out, desc)
			}
			if !res.HasMore || res.NextCursor == "" || res.NextCursor == cursor {
				break
			}
			cursor = res.NextCursor
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Digest < out[j].Digest })
	return out, nil
}

// referrerArtifactType is the artifact type the referrers API reports
// for m: its artifactType, or else its config's media type, as the
// OCI distribution spec 1.1 directs.
func referrerArtifactType(m *ImageManifest) string {
	if m.ArtifactType != "" {
		return m.ArtifactType
	}
	return m.Config.MediaType
}

// checkRepositoryName refuses a repository name outside the OCI
// distribution-spec grammar before any storage reference is built from
// it: a name such as "repo:sha256" would otherwise join with a tag into
// the storage key of a digest reference and bypass its digest check.
func checkRepositoryName(name string) error {
	if !ValidRepositoryName(name) {
		return InvalidRepositoryNameError{Name: name}
	}
	return nil
}

// refJoin joins (name, tag) into the colon-delimited form used by
// the storage layer. If reference already encodes a digest (begins
// with sha256:) it is preserved as-is.
func refJoin(name, reference string) string {
	if reference == "" {
		return name
	}
	return name + ":" + reference
}

// splitOCIRef inverts refJoin. It uses the LAST colon as separator
// since references may contain port numbers (e.g.
// registry.example:5000/foo). The sha256: digest is treated as a
// regular tag here for storage purposes.
func splitOCIRef(ref string) (string, string) {
	for i := len(ref) - 1; i >= 0; i-- {
		if ref[i] == ':' {
			repo := ref[:i]
			tag := ref[i+1:]
			if strings.Contains(tag, "/") {
				return ref, ""
			}
			return repo, tag
		}
	}
	return ref, ""
}

// decodeOCIManifest parses the spec's OCI image manifest JSON into
// the platform's ImageManifest shape. Schema differences are minimal
// since ImageManifest mirrors the OCI structure.
func decodeOCIManifest(body []byte, mediaType string) (*ImageManifest, error) {
	if len(body) == 0 {
		return nil, InvalidManifestError{Reason: "empty manifest body"}
	}
	// A manifest is a JSON object: null, arrays and scalars decode into a
	// zero ImageManifest without error and are refused here.
	if trimmed := bytes.TrimLeft(body, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, InvalidManifestError{Reason: "manifest is not a JSON object"}
	}
	var m ImageManifest
	if err := jsonUnmarshal(body, &m); err != nil {
		return nil, InvalidManifestError{Reason: "decode manifest: " + err.Error()}
	}
	// The body's mediaType is what GetManifest serves as Content-Type, so
	// it must be a manifest type and agree with the push's header: a
	// body declaring text/html would otherwise be served as HTML.
	if m.MediaType != "" {
		if !isManifestMediaType(m.MediaType) {
			return nil, InvalidManifestError{Reason: "unsupported manifest mediaType: " + m.MediaType}
		}
		if mediaType != "" && manifestBaseType(m.MediaType) != manifestBaseType(mediaType) {
			return nil, InvalidManifestError{Reason: "manifest mediaType " + m.MediaType + " does not match Content-Type " + mediaType}
		}
	} else {
		m.MediaType = mediaType
	}
	if m.MediaType == "" {
		m.MediaType = defaultManifestMediaType
	}
	if !isManifestMediaType(m.MediaType) {
		return nil, InvalidManifestError{Reason: "unsupported manifest mediaType: " + m.MediaType}
	}
	if err := checkManifestShape(body, m.MediaType); err != nil {
		return nil, err
	}
	return &m, nil
}

// ociShapeDescriptor is a descriptor as the body carries it; Size is a
// pointer so a missing size is told apart from zero.
type ociShapeDescriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      *int64 `json:"size"`
}

// ociShape holds the fields checkManifestShape needs; pointers tell a
// missing key from an empty value.
type ociShape struct {
	SchemaVersion *int                  `json:"schemaVersion"`
	Config        *ociShapeDescriptor   `json:"config"`
	Layers        *[]ociShapeDescriptor `json:"layers"`
	Manifests     *[]ociShapeDescriptor `json:"manifests"`
}

// checkManifestShape refuses a body that is not an OCI (or Docker v2)
// image manifest or index: schemaVersion 2, and for a manifest a config
// descriptor and valid layer descriptors, for an index a manifests list
// of valid descriptors.
func checkManifestShape(body []byte, mediaType string) error {
	var s ociShape
	if err := jsonUnmarshal(body, &s); err != nil {
		return InvalidManifestError{Reason: "decode manifest: " + err.Error()}
	}
	if s.SchemaVersion == nil || *s.SchemaVersion != 2 {
		return InvalidManifestError{Reason: "schemaVersion must be 2"}
	}
	if isIndexMediaType(mediaType) {
		if s.Manifests == nil {
			return InvalidManifestError{Reason: "index has no manifests"}
		}
		for i := range *s.Manifests {
			if err := checkShapeDescriptor("manifests", &(*s.Manifests)[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if s.Config == nil {
		return InvalidManifestError{Reason: "manifest has no config descriptor"}
	}
	if err := checkShapeDescriptor("config", s.Config); err != nil {
		return err
	}
	// An absent or null layers key decodes to nil; an image manifest must
	// carry a layers array (an empty one is valid).
	if s.Layers == nil {
		return InvalidManifestError{Reason: "manifest has no layers array"}
	}
	for i := range *s.Layers {
		if err := checkShapeDescriptor("layers", &(*s.Layers)[i]); err != nil {
			return err
		}
	}
	return nil
}

func checkShapeDescriptor(field string, d *ociShapeDescriptor) error {
	if d.MediaType == "" {
		return InvalidManifestError{Reason: field + " descriptor has no mediaType"}
	}
	if !validDescriptorDigest(d.Digest) {
		return InvalidManifestError{Reason: field + " descriptor has an invalid digest: " + d.Digest}
	}
	if d.Size == nil || *d.Size < 0 {
		return InvalidManifestError{Reason: field + " descriptor has no valid size"}
	}
	return nil
}

// validDescriptorDigest accepts a digest of any accepted algorithm.
func validDescriptorDigest(digest string) bool {
	return IsDigest(digest)
}

// isIndexMediaType reports whether a manifest media type is an image
// index (OCI) or manifest list (Docker).
func isIndexMediaType(mediaType string) bool {
	base := manifestBaseType(mediaType)
	return strings.HasSuffix(base, ".index.v1+json") || strings.HasSuffix(base, ".manifest.list.v2+json")
}

// defaultManifestMediaType is served for a manifest that names no type.
const defaultManifestMediaType = "application/vnd.oci.image.manifest.v1+json"

// manifestMediaTypes are the media types a manifest is stored and served
// under; anything else is refused on push and never used as Content-Type.
var manifestMediaTypes = map[string]bool{
	"application/vnd.oci.image.manifest.v1+json":                true,
	"application/vnd.oci.image.index.v1+json":                   true,
	"application/vnd.docker.distribution.manifest.v2+json":      true,
	"application/vnd.docker.distribution.manifest.list.v2+json": true,
}

// manifestBaseType is mediaType without parameters, lower-cased.
func manifestBaseType(mediaType string) string {
	base, _, _ := strings.Cut(mediaType, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

// isManifestMediaType reports whether mediaType is a manifest media type.
func isManifestMediaType(mediaType string) bool {
	return manifestMediaTypes[manifestBaseType(mediaType)]
}

// encodeOCIManifest emits the manifest in the spec's wire shape. We
// don't round-trip the original bytes because the platform mutates
// the manifest on store (CreatedAt/UpdatedAt timestamps). For
// digest-stable distribution-spec behavior we'd need to keep the
// raw push body alongside the parsed form — a follow-up if a
// content-addressed client tries to verify the manifest digest.
func encodeOCIManifest(m *ImageManifest) ([]byte, error) {
	if m == nil {
		return nil, &MessageError{Msg: "registry: nil manifest"}
	}
	// The body is the manifest's content only: the reference it is
	// published under, the record's timestamps and the body's own digest
	// and size stay in the record, so a digest-pinned push can name its
	// body and the same image encodes to the same digest.
	content := *m
	content.Reference = ""
	content.ContentDigest = ""
	content.ContentSize = 0
	content.CreatedAt = time.Time{}
	content.UpdatedAt = time.Time{}
	return jsonMarshalIndent(&content)
}

// manifestBody returns the bytes to serve for m: the pushed bytes when
// the distribution API stored them, checked against their digest, else
// m encoded (a manifest written by Push).
func (r *Registry) manifestBody(ctx context.Context, m *ImageManifest) ([]byte, error) {
	if m.ContentDigest == "" {
		return encodeOCIManifest(m)
	}
	body, err := r.storage.GetBlob(ctx, m.ContentDigest)
	if err != nil {
		return nil, err
	}
	if got := digestAs(m.ContentDigest, body); got != m.ContentDigest {
		return nil, DigestMismatchError{Expected: m.ContentDigest, Actual: got}
	}
	return body, nil
}

// jsonUnmarshal + jsonMarshalIndent are wrappers that keep the
// stdlib imports out of this file's surface so future swaps to a
// faster encoder are a single-file change.
func jsonUnmarshal(data []byte, v interface{}) error {
	return jsonDecoder()(data, v)
}

func jsonMarshalIndent(v interface{}) ([]byte, error) {
	return jsonEncoder()(v)
}

// sha256Digest returns the canonical OCI digest string for the
// supplied bytes.
func sha256Digest(content []byte) string {
	return "sha256:" + hexSha256(content)
}
