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
	"encoding/base64"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TrustedRegistry is a container registry requiring host attestation.
// It provides TPM-based attestation verification, encrypted image storage,
// and policy-based access control via QuicBaaS integration.
type TrustedRegistry interface {
	// Push stores a container image in the registry.
	// If attestation is required, the client must be verified first.
	Push(ctx context.Context, ref string, image *Image, opts PushOptions) error

	// Pull retrieves a container image from the registry.
	// If the image is encrypted, it will be decrypted transparently.
	Pull(ctx context.Context, ref string, opts PullOptions) (*Image, error)

	// Delete removes a container image from the registry.
	Delete(ctx context.Context, ref string) error

	// List returns image manifests matching the given options.
	List(ctx context.Context, opts RegistryListOptions) ([]*ImageManifest, error)

	// VerifyClient verifies a client's attestation evidence.
	// Returns nil if the client is authorized to access the registry.
	VerifyClient(ctx context.Context, attestation *AttestationEvidence) error

	// Close releases all resources held by the registry.
	Close() error
}

// PushOptions configures image push behavior.
type PushOptions struct {
	// Encrypt indicates whether to encrypt the image
	Encrypt bool

	// KeyID is the encryption key ID (required if Encrypt is true)
	KeyID string

	// AllowOverwrite allows overwriting an existing image
	AllowOverwrite bool

	// SignImage indicates whether to sign the image
	SignImage bool

	// SigningKeyID is the key ID for image signing
	SigningKeyID string

	// Annotations are metadata to add to the manifest
	Annotations map[string]string

	// Timeout overrides the default operation timeout
	Timeout time.Duration
}

// PullOptions configures image pull behavior.
type PullOptions struct {
	// DecryptIfEncrypted will attempt to decrypt encrypted images
	DecryptIfEncrypted bool

	// VerifySignature will verify the image signature if signed
	VerifySignature bool

	// SigningKeyID is the key the image must be signed with when
	// VerifySignature is set; empty means the registry's default
	// signing key. The key the manifest names for itself is never
	// trusted on its own.
	SigningKeyID string

	// Platform specifies the target platform (e.g., "linux/amd64")
	Platform string

	// Timeout overrides the default operation timeout
	Timeout time.Duration
}

// RegistryListOptions configures image listing behavior for TrustedRegistry.
// This is separate from storage.ListOptions to allow for registry-specific options.
type RegistryListOptions struct {
	// Repository filters by repository name
	Repository string

	// TagPrefix filters tags by prefix
	TagPrefix string

	// Limit limits the number of results
	Limit int

	// Offset is the starting offset for pagination
	Offset int

	// IncludeEncrypted includes encrypted images
	IncludeEncrypted bool

	// SortBy specifies the sort field
	SortBy string

	// SortDesc reverses the sort order
	SortDesc bool
}

// PlatformInfo contains platform identification.
type PlatformInfo struct {
	// Manufacturer is the platform manufacturer
	Manufacturer string

	// Model is the platform model
	Model string

	// Version is the firmware version
	Version string

	// Serial is the platform serial number
	Serial string
}

// RegistrySessionView is a simplified view of RegistrySession for external use.
// This is used by Registry.GetSession to avoid exposing the full session details.
type RegistrySessionView struct {
	// ClientID identifies the client
	ClientID string

	// AIK is the client's Attestation Identity Key fingerprint
	AIK string

	// PCRs are the verified PCR values
	PCRs map[int][]byte

	// ValidUntil is when the session expires
	ValidUntil time.Time

	// Permissions are the granted permissions
	Permissions []string
}

// Registry implements TrustedRegistry with QuicBaaS storage.
// refLocker serialises the writers of one manifest reference, so a
// no-overwrite push's existence check and its store are one step against
// every other push or distribution PUT of the same reference.
type refLocker struct {
	mu    sync.Mutex
	locks map[string]*refLock
	// waiting counts callers blocked on a held reference; tests read it.
	waiting atomic.Int64
}

type refLock struct {
	mu   sync.Mutex
	refs int
}

// lock takes the lock for ref and returns its release.
func (l *refLocker) lock(ref string) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[string]*refLock)
	}
	rl := l.locks[ref]
	if rl == nil {
		rl = &refLock{}
		l.locks[ref] = rl
	}
	rl.refs++
	l.mu.Unlock()

	if !rl.mu.TryLock() {
		l.waiting.Add(1)
		rl.mu.Lock()
		l.waiting.Add(-1)
	}
	return func() {
		rl.mu.Unlock()
		l.mu.Lock()
		rl.refs--
		if rl.refs == 0 {
			delete(l.locks, ref)
		}
		l.mu.Unlock()
	}
}

type Registry struct {
	config RegistryConfig
	logger *slog.Logger

	// storage is the backing blob+manifest store. It is set via the
	// WithStorage option at construction time; without it the
	// Registry remains in an "unconfigured" state where Push/Pull/
	// List return StorageNotConfiguredError rather than silently
	// no-oping (the pre-Phase-5 behavior).
	storage *QuicBaaSStorage

	// encryptor handles per-layer encryption when Push(opts.Encrypt) or
	// EncryptByDefault asks for it. Set via WithEncryptor, or built from
	// WithKMS; nil refuses every encrypting push.
	encryptor *ImageEncryptor

	// kms is the KMS NewRegistry builds the encryptor from when WithEncryptor
	// is not given (WithKMS); its keys live under config.Encryption.KeyNamespace.
	kms KMSClient

	// signer signs the manifest when Push(opts.SignImage) is requested.
	// Set via WithSigner; nil disables signing (Push with SignImage=true
	// is then refused).
	signer SigningKMSClient

	// verifier checks manifest signatures when Pull(opts.VerifySignature)
	// is requested. Set via WithVerifier; nil refuses verified pulls.
	verifier ManifestVerifier

	// attestor verifies client TPM quotes in VerifyClient. Set via
	// WithAttestor; nil refuses every client when attestation is required.
	attestor Attestor

	// challenges holds the attestation nonces IssueChallenge has handed
	// out and VerifyClient has not yet consumed.
	challenges challengeStore

	// initialized tracks whether the registry is ready
	initialized atomic.Bool

	// closed tracks whether the registry has been closed
	closed atomic.Bool

	// sessions stores authenticated client sessions (clientID -> *RegistrySessionView)
	sessions sync.Map

	// pullSemaphore limits concurrent pulls
	pullSemaphore chan struct{}

	// pushSemaphore limits concurrent pushes
	pushSemaphore chan struct{}

	// refLocks serialises the writers of each manifest reference.
	refLocks refLocker

	// now is time.Now in production; tests replace it to advance time (#284)
	now func() time.Time
}

// RegistryOption is a functional option for constructing a Registry.
type RegistryOption func(*Registry)

// WithStorage installs the QuicBaaSStorage backend the Registry uses
// for blob + manifest + tag persistence. Required for Push/Pull/List/
// Delete to function. The Registry takes ownership of the storage
// (Close on the registry closes the storage).
func WithStorage(s *QuicBaaSStorage) RegistryOption {
	return func(r *Registry) {
		r.storage = s
	}
}

// WithEncryptor installs an ImageEncryptor so the Registry can fulfill
// Push(opts.Encrypt=true). When unset, encrypted pushes return
// EncryptionNotConfiguredError. The encryptor's underlying KMSClient is
// usually NewSDKKMSClient over the SDK's KMS and crypto clients, so the
// per-layer DEKs are wrapped by a platform KMS key.
func WithEncryptor(e *ImageEncryptor) RegistryOption {
	return func(r *Registry) {
		r.encryptor = e
	}
}

// WithKMS gives the Registry the platform KMS its image keys live in
// (usually NewSDKKMSClient). Unless WithEncryptor is also given, NewRegistry
// builds the encryptor from it under config.Encryption.KeyNamespace, and an
// encrypting Push obtains its key there, creating it only when the KMS
// reports it missing. A registry with neither refuses every encrypting push.
func WithKMS(kms KMSClient) RegistryOption {
	return func(r *Registry) {
		r.kms = kms
	}
}

// WithSigner wires the KMS that signs manifests (SDKSigner in the daemon:
// the key a push names is the SDK KMS key of that ID). Without one, a push
// that asks for signing is refused with SigningNotConfiguredError.
func WithSigner(s SigningKMSClient) RegistryOption {
	return func(r *Registry) {
		r.signer = s
	}
}

// WithAttestor sets the TPM quote verifier VerifyClient uses when
// attestation is required.
func WithAttestor(a Attestor) RegistryOption {
	return func(r *Registry) {
		r.attestor = a
	}
}

// ManifestVerifier checks a manifest signature over a SHA-256 digest.
type ManifestVerifier interface {
	Verify(ctx context.Context, keyID, algorithm string, digest, signature []byte) error
}

// WithVerifier sets the manifest signature verifier Pull uses when
// PullOptions.VerifySignature is set.
func WithVerifier(v ManifestVerifier) RegistryOption {
	return func(r *Registry) {
		r.verifier = v
	}
}

// NewRegistry creates a new TrustedRegistry with the given configuration.
func NewRegistry(config RegistryConfig, logger *slog.Logger, opts ...RegistryOption) (*Registry, error) {
	if logger == nil {
		logger = slog.Default()
	}

	if err := config.Validate(); err != nil {
		return nil, err
	}

	r := &Registry{
		config:        config,
		logger:        logger.With("component", "registry"),
		pullSemaphore: make(chan struct{}, config.MaxConcurrentPulls),
		pushSemaphore: make(chan struct{}, config.MaxConcurrentPushes),
		now:           time.Now,
	}
	for _, opt := range opts {
		opt(r)
	}
	if r.encryptor == nil && r.kms != nil {
		enc, err := NewImageEncryptor(r.kms, WithKeyNamespace(config.Encryption.KeyNamespace))
		if err != nil {
			return nil, err
		}
		r.encryptor = enc
	}
	if config.Encryption.EncryptByDefault && r.encryptor == nil {
		// Fail closed: every Push is refused, never stored in plaintext.
		r.logger.Warn("encryption by default is on and no KMS is configured: every push is refused")
	}

	r.initialized.Store(true)

	r.logger.Info("trusted registry initialized",
		"listen_addr", config.ListenAddr,
		"attestation_required", config.Attestation.RequireAttestation,
		"storage_addr", config.Storage.Addr,
		"storage_namespace", config.Storage.Namespace,
		"encryption_enabled", config.Encryption.EncryptByDefault,
		"encryption_configured", r.encryptor != nil,
		"storage_configured", r.storage != nil,
	)

	return r, nil
}

// Push stores a container image in the registry. Layers are persisted
// blob-by-blob keyed by digest, the manifest is persisted at the
// supplied reference, and a tag entry is written so List() can find
// the image by ref.
//
// Every layer digest, and the config digest when a config is given,
// must be the sha256 of the pushed bytes, and the manifest's layer
// descriptors must name the pushed layers in order. The image is
// encrypted when opts.Encrypt or the EncryptByDefault setting asks for
// it; without an encryptor that push is refused, never stored in plain.
func (r *Registry) Push(ctx context.Context, ref string, image *Image, opts PushOptions) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateImageRef(ref); err != nil {
		return err
	}
	if image == nil {
		return InvalidManifestError{Reference: ref, Reason: "image cannot be nil"}
	}
	if image.Manifest == nil {
		return InvalidManifestError{Reference: ref, Reason: "manifest cannot be nil"}
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "Push"}
	}
	encrypt := opts.Encrypt || r.config.Encryption.EncryptByDefault
	if encrypt && r.encryptor == nil {
		return EncryptionNotConfiguredError{Reference: ref}
	}
	if opts.SignImage && r.signer == nil {
		return SigningNotConfiguredError{Reference: ref}
	}
	// An image without layers has no content to serve; refuse it here so
	// every transport that pushes through the registry inherits the check.
	if len(image.Layers) == 0 {
		return ImageEmptyError{}
	}
	if err := validateImageDigests(ref, image); err != nil {
		return err
	}
	// Only the registry's signer sets the signature annotations.
	image.Manifest.Annotations = withoutSignatureAnnotations(image.Manifest.Annotations)

	select {
	case r.pushSemaphore <- struct{}{}:
		defer func() { <-r.pushSemaphore }()
	case <-ctx.Done():
		return ctx.Err()
	}
	// Close may have run while this push waited for a slot.
	if err := r.checkState(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	r.logger.Debug("pushing image",
		"ref", ref,
		"overwrite", opts.AllowOverwrite,
		"layers", len(image.Layers),
	)

	// Refuse an existing reference before encrypting or signing; the check
	// is repeated under the reference locks before anything is published.
	if !opts.AllowOverwrite {
		exists, err := r.storage.ManifestExists(ctx, pinnedStorageRef(ref))
		if err != nil {
			return err
		}
		if exists {
			return ImageAlreadyExistsError{Reference: ref}
		}
	}

	// Encrypted push: route each layer through the encryptor before
	// persisting. Each envelope is stored under its own digest (see
	// below); the manifest carries an "encrypted=true" annotation
	// plus the wrapped DEK + nonce so Pull can reverse the operation.
	var encLayers []EncryptedLayer
	var envelopes [][]byte
	if encrypt {
		keyID := opts.KeyID
		if keyID == "" {
			keyID = "registry-default"
		}
		encImage, err := r.encryptor.EncryptImage(ctx, image, keyID)
		if err != nil {
			return err
		}
		encLayers = encImage.EncryptedLayers
		if len(encLayers) != len(image.Layers) {
			return InvalidManifestError{Reference: ref, Reason: "encryptor returned a different number of layers"}
		}
		if image.Manifest.Annotations == nil {
			image.Manifest.Annotations = make(map[string]string)
		}
		image.Manifest.Annotations[ManifestAnnotationEncrypted] = "true"
		image.Manifest.Annotations[ManifestAnnotationKeyID] = encImage.KeyID

		// Each envelope is stored under its own digest, never the
		// plaintext layer digest: another image may hold the same layer
		// in the clear or under another key. The layer descriptor
		// records where its envelope lives, and the signature covers it.
		envelopes = make([][]byte, len(encLayers))
		for i := range encLayers {
			env, err := encodeEncryptedLayer(&encLayers[i])
			if err != nil {
				return err
			}
			envelopes[i] = env
			d := &image.Manifest.Layers[i]
			if d.Annotations == nil {
				d.Annotations = make(map[string]string)
			}
			d.Annotations[LayerAnnotationEncryptedBlob] = sha256Digest(env)
		}
	}

	// Sign after the encryption annotations are set, so the signature
	// covers them, and before anything is stored.
	if opts.SignImage {
		if err := r.signManifest(ctx, ref, image.Manifest, opts.SigningKeyID); err != nil {
			return err
		}
	}

	for i := range image.Layers {
		if image.Layers[i].Digest == "" {
			return InvalidManifestError{Reference: ref, Reason: "layer with empty digest"}
		}
	}

	now := r.now().UTC()
	if image.Manifest.CreatedAt.IsZero() {
		image.Manifest.CreatedAt = now
	}
	image.Manifest.UpdatedAt = now
	image.Manifest.Reference = ref

	// Encode the manifest now: its digest names the record the
	// distribution API serves, and the digest lock is taken before the
	// reference lock, the same order PutManifest and DeleteManifest use.
	body, err := encodeOCIManifest(image.Manifest)
	if err != nil {
		return err
	}
	name, tagRef := splitPushRef(ref)
	// A digest-pinned reference names its manifest: refuse a body that
	// hashes to anything else before any lock, blob or record write.
	if want := pushRefDigest(ref); want != "" {
		if got := sha256Digest(body); got != want {
			return DigestMismatchError{Expected: want, Actual: got}
		}
	}
	unlockDigest := r.refLocks.lock(refJoin(name, sha256Digest(body)))
	defer unlockDigest()
	if tagRef != "" {
		// Hold the reference from the existence check to the manifest
		// store, so two pushes (or a push and a distribution PUT) of the
		// same absent reference cannot both pass the check.
		unlockTag := r.refLocks.lock(tagRef)
		defer unlockTag()
		if !opts.AllowOverwrite {
			exists, err := r.storage.ManifestExists(ctx, tagRef)
			if err != nil {
				return err
			}
			if exists {
				return ImageAlreadyExistsError{Reference: ref}
			}
		}
	}

	for i := range image.Layers {
		digest, blob := image.Layers[i].Digest, image.Layers[i].Content
		if encrypt {
			// The envelope is also the layer's sealed copy, so the
			// distribution API serves the layer under its plaintext
			// digest without the plaintext being stored.
			if err := r.storage.StoreSealedBlob(ctx, digest, int64(len(blob)), envelopes[i]); err != nil {
				return err
			}
			if err := r.storage.LinkBlob(ctx, name, digest); err != nil {
				return err
			}
			digest = image.Manifest.Layers[i].Annotations[LayerAnnotationEncryptedBlob]
			blob = envelopes[i]
		}
		if err := r.storeLinkedBlob(ctx, name, digest, blob); err != nil {
			return err
		}
	}

	// Persist the config blob if present so it survives independent of
	// the manifest. The manifest references it by digest.
	if len(image.Config) > 0 && image.Manifest.Config.Digest != "" {
		if err := r.storeBlobAtRest(ctx, name, image.Manifest.Config.Digest, image.Config); err != nil {
			return err
		}
	}

	// Publish the digest record and then the reference, so the
	// distribution API serves the pushed image by tag and by digest.
	_, err = r.publishManifestLocked(ctx, name, tagRef, image.Manifest, body)
	return err
}

// storeLinkedBlob stores a blob and links it to the repository, so the
// distribution API serves it under that repository.
func (r *Registry) storeLinkedBlob(ctx context.Context, name, digest string, blob []byte) error {
	if err := r.storage.StoreBlob(ctx, digest, blob); err != nil {
		return err
	}
	return r.storage.LinkBlob(ctx, name, digest)
}

// linkedBlob reads the blob at digest only when it is linked to
// repository name; a blob held only by another repository is not found.
func (r *Registry) linkedBlob(ctx context.Context, name, digest string) ([]byte, error) {
	linked, err := r.storage.BlobLinked(ctx, name, digest)
	if err != nil {
		return nil, err
	}
	if !linked {
		return nil, BlobNotFoundError{Digest: digest}
	}
	return r.readBlob(ctx, digest)
}

// defaultAtRestKeyID is the key a registry that encrypts at rest seals
// distribution blobs and manifests under, the key an encrypting Push
// uses when the caller names none.
const defaultAtRestKeyID = "registry-default"

// storeBlobAtRest stores a blob and links it to the repository. While
// EncryptByDefault is on the blob is stored only encrypted (an envelope
// under its own digest and a sealed record under digest); a registry
// without a KMS then refuses and stores nothing.
func (r *Registry) storeBlobAtRest(ctx context.Context, name, digest string, content []byte) error {
	if !r.config.Encryption.EncryptByDefault {
		return r.storeLinkedBlob(ctx, name, digest, content)
	}
	if r.encryptor == nil {
		return EncryptionNotConfiguredError{Reference: refJoin(name, digest)}
	}
	if err := r.storage.validateDigest(digest); err != nil {
		return err
	}
	if actual := contentDigest(digest, content); actual != digest {
		return DigestMismatchError{Expected: digest, Actual: actual}
	}
	enc, err := r.encryptor.EncryptImage(ctx, &Image{Layers: []Layer{{
		Digest:  digest,
		Size:    int64(len(content)),
		Content: content,
	}}}, defaultAtRestKeyID)
	if err != nil {
		return err
	}
	if len(enc.EncryptedLayers) != 1 {
		return EncryptionFailedError{LayerID: digest}
	}
	env, err := encodeEncryptedLayer(&enc.EncryptedLayers[0])
	if err != nil {
		return err
	}
	if err := r.storage.StoreSealedBlob(ctx, digest, int64(len(content)), env); err != nil {
		return err
	}
	return r.storage.LinkBlob(ctx, name, digest)
}

// readBlob returns the plaintext of the blob at digest: the stored bytes,
// or for a blob encrypted at rest its decrypted envelope, which must hash
// to digest.
func (r *Registry) readBlob(ctx context.Context, digest string) ([]byte, error) {
	envDigest, sealed, err := r.storage.SealedBlob(ctx, digest)
	if err != nil {
		return nil, err
	}
	if !sealed {
		return r.storage.GetBlob(ctx, digest)
	}
	if r.encryptor == nil {
		return nil, EncryptionNotConfiguredError{Reference: digest}
	}
	data, err := r.storage.GetBlob(ctx, envDigest)
	if err != nil {
		return nil, err
	}
	encLayer, err := decodeEncryptedLayer(data)
	if err != nil {
		return nil, err
	}
	if encLayer.Digest != digest {
		return nil, DigestMismatchError{Expected: digest, Actual: encLayer.Digest}
	}
	layer, err := r.encryptor.decryptLayer(ctx, encLayer)
	if err != nil {
		return nil, err
	}
	if got := sha256Digest(layer.Content); got != digest {
		return nil, DigestMismatchError{Expected: digest, Actual: got}
	}
	return layer.Content, nil
}

// manifestBlobDigests lists the blobs a pull of m reads: its config and,
// for each layer, the layer blob or, in an encrypted manifest, the
// envelope its descriptor names.
func manifestBlobDigests(m *ImageManifest) []string {
	var out []string
	if m.Config.Digest != "" {
		out = append(out, m.Config.Digest)
	}
	encrypted := m.Annotations[ManifestAnnotationEncrypted] == "true"
	for _, d := range m.Layers {
		if env := d.Annotations[LayerAnnotationEncryptedBlob]; encrypted && env != "" {
			out = append(out, env)
			continue
		}
		out = append(out, d.Digest)
	}
	return out
}

// splitPushRef splits a Push reference into its repository name and the
// tag reference to publish, which is empty for a reference pinned by digest.
func splitPushRef(ref string) (name, tagRef string) {
	if i := strings.Index(ref, "@"); i >= 0 {
		return ref[:i], ""
	}
	if isDigestReference(ref) {
		return ref, ""
	}
	if i := strings.Index(ref, ":sha256:"); i >= 0 {
		return ref[:i], ""
	}
	name, _ = splitOCIRef(ref)
	return name, ref
}

// pushRefDigest returns the digest a push reference pins
// (name@sha256:<hex> or name:sha256:<hex>), or "" for a tag reference.
func pushRefDigest(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		return ref[i+1:]
	}
	if i := strings.Index(ref, ":sha256:"); i >= 0 {
		return ref[i+1:]
	}
	return ""
}

// pinnedStorageRef maps name@sha256:<hex> to the digest record's key,
// name:sha256:<hex>; any other reference is returned unchanged.
func pinnedStorageRef(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		return refJoin(ref[:i], ref[i+1:])
	}
	return ref
}

// signManifest signs m's signing payload for ref with keyID (the default
// signing key when empty) and records the signature as annotations.
func (r *Registry) signManifest(ctx context.Context, ref string, m *ImageManifest, keyID string) error {
	if keyID == "" {
		keyID = defaultSigningKeyID
	}
	payload, err := manifestSigningPayload(ref, m)
	if err != nil {
		return ManifestSigningFailedError{KeyID: keyID, Err: err}
	}
	digest := sha256.Sum256(payload)
	sig, algorithm, err := r.signer.Sign(ctx, keyID, digest[:])
	if err != nil {
		return ManifestSigningFailedError{KeyID: keyID, Err: err}
	}
	if m.Annotations == nil {
		m.Annotations = make(map[string]string, len(signatureAnnotations))
	}
	m.Annotations[ManifestAnnotationSigned] = "true"
	m.Annotations[ManifestAnnotationSigningKeyID] = keyID
	m.Annotations[ManifestAnnotationSignatureAlgorithm] = algorithm
	m.Annotations[ManifestAnnotationSignature] = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// verifyManifest checks the signature signManifest put on m, over the
// same payload, with the configured verifier. Any failure, including a
// missing verifier or an unsigned manifest, is a
// SignatureVerificationFailedError.
func (r *Registry) verifyManifest(ctx context.Context, ref string, m *ImageManifest, wantKeyID string) error {
	if r.verifier == nil {
		return SignatureVerificationFailedError{Reason: "no signature verifier configured"}
	}
	if m.Annotations[ManifestAnnotationSigned] != "true" || m.Annotations[ManifestAnnotationSignature] == "" {
		return SignatureVerificationFailedError{Reason: "manifest is not signed"}
	}
	if wantKeyID == "" {
		wantKeyID = defaultSigningKeyID
	}
	// The manifest names its own signing key; only the caller's
	// expected key is trusted, so a manifest signed with any other key
	// the verifier knows is refused.
	if m.Annotations[ManifestAnnotationSigningKeyID] != wantKeyID {
		return SignatureVerificationFailedError{Reason: "manifest is not signed with the expected key"}
	}
	sig, err := base64.StdEncoding.DecodeString(m.Annotations[ManifestAnnotationSignature])
	if err != nil {
		return SignatureVerificationFailedError{Reason: "signature is not valid base64", Cause: err}
	}
	payload, err := manifestSigningPayload(ref, m)
	if err != nil {
		return SignatureVerificationFailedError{Reason: "cannot build the signing payload", Cause: err}
	}
	digest := sha256.Sum256(payload)
	algorithm := m.Annotations[ManifestAnnotationSignatureAlgorithm]
	if err := r.verifier.Verify(ctx, wantKeyID, algorithm, digest[:], sig); err != nil {
		return SignatureVerificationFailedError{Reason: "signature does not verify", Cause: err}
	}
	return nil
}

// Annotation keys recorded on encrypted manifests. Kept namespaced so
// they round-trip through generic OCI tooling without collision.
const (
	// ManifestAnnotationEncrypted is "true" on a manifest whose layers
	// were encrypted on push.
	ManifestAnnotationEncrypted = "org.letstrust.registry.encrypted"
	// ManifestAnnotationKeyID names the key the layers were encrypted with.
	ManifestAnnotationKeyID = "org.letstrust.registry.key-id"
	// LayerAnnotationEncryptedBlob, on a layer descriptor of an encrypted
	// manifest, is the digest the layer's envelope is stored under.
	LayerAnnotationEncryptedBlob = "org.letstrust.registry.encrypted-blob"

	// ManifestAnnotationSigned is "true" on a manifest the registry signed
	// on push.
	ManifestAnnotationSigned = "org.letstrust.registry.signed"
	// ManifestAnnotationSigningKeyID names the key the manifest was signed
	// with.
	ManifestAnnotationSigningKeyID = "org.letstrust.registry.signing-key-id"
	// ManifestAnnotationSignatureAlgorithm names the signature algorithm.
	ManifestAnnotationSignatureAlgorithm = "org.letstrust.registry.signature-algorithm"
	// ManifestAnnotationSignature is the base64 (standard encoding)
	// signature over the manifest's signing payload.
	ManifestAnnotationSignature = "org.letstrust.registry.signature"
)

// signatureAnnotations are the annotations only the registry's signer may
// set: Push strips them from every incoming manifest, so a caller cannot
// present an unsigned image as signed.
var signatureAnnotations = map[string]struct{}{
	ManifestAnnotationSigned:             {},
	ManifestAnnotationSigningKeyID:       {},
	ManifestAnnotationSignatureAlgorithm: {},
	ManifestAnnotationSignature:          {},
}

// Pull retrieves a container image from the registry. The manifest is
// looked up at the supplied reference, then each layer is fetched
// blob-by-blob using the digest recorded in the manifest. The
// returned Image always references the on-disk content directly —
// no decryption is performed today; encrypted images surface
// EncryptionNotConfiguredError.
func (r *Registry) Pull(ctx context.Context, ref string, opts PullOptions) (*Image, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateImageRef(ref); err != nil {
		return nil, err
	}
	// A digest-pinned name@sha256:<hex> is stored as name:sha256:<hex>.
	ref = pinnedStorageRef(ref)
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "Pull"}
	}

	select {
	case r.pullSemaphore <- struct{}{}:
		defer func() { <-r.pullSemaphore }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Close may have run while this pull waited for a slot.
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	r.logger.Debug("pulling image", "ref", ref, "platform", opts.Platform)

	manifest, err := r.storage.GetManifest(ctx, ref)
	if err != nil {
		// Surface the public ImageNotFoundError at the registry boundary
		// so callers don't need to know about the storage-layer
		// ManifestNotFoundError, which is an internal type. Other
		// storage errors (transport, validation) pass through.
		var notFound ManifestNotFoundError
		if errors.As(err, &notFound) {
			return nil, ImageNotFoundError{Reference: ref}
		}
		return nil, err
	}
	if manifest == nil {
		return nil, ImageNotFoundError{Reference: ref}
	}
	if opts.VerifySignature {
		if err := r.verifyManifest(ctx, ref, manifest, opts.SigningKeyID); err != nil {
			return nil, err
		}
	}

	img := &Image{Manifest: manifest}
	// Every blob is read through the repository the reference names: a
	// manifest naming a blob only another repository holds does not
	// return that repository's content.
	name, _ := splitPushRef(ref)

	if manifest.Config.Digest != "" {
		data, err := r.linkedBlob(ctx, name, manifest.Config.Digest)
		if err != nil {
			return nil, err
		}
		img.Config = data
	}

	encrypted := manifest.Annotations != nil &&
		manifest.Annotations[ManifestAnnotationEncrypted] == "true"
	if encrypted && r.encryptor == nil {
		return nil, EncryptionNotConfiguredError{Reference: ref}
	}

	img.Layers = make([]Layer, 0, len(manifest.Layers))
	for _, d := range manifest.Layers {
		blobDigest := d.Digest
		if encrypted {
			// The envelope lives under its own digest; the plaintext
			// digest slot may hold another image's copy of the layer.
			blobDigest = d.Annotations[LayerAnnotationEncryptedBlob]
			if blobDigest == "" {
				return nil, InvalidManifestError{Reference: ref, Reason: "encrypted layer " + d.Digest + " names no envelope blob"}
			}
		}
		data, err := r.linkedBlob(ctx, name, blobDigest)
		if err != nil {
			return nil, err
		}
		if !encrypted {
			img.Layers = append(img.Layers, Layer{
				Digest:    d.Digest,
				MediaType: d.MediaType,
				Size:      d.Size,
				Content:   data,
			})
			continue
		}
		encLayer, err := decodeEncryptedLayer(data)
		if err != nil {
			return nil, err
		}
		if encLayer.Digest != d.Digest {
			return nil, DigestMismatchError{Expected: d.Digest, Actual: encLayer.Digest}
		}
		layer, err := r.encryptor.decryptLayer(ctx, encLayer)
		if err != nil {
			return nil, err
		}
		// The envelope's digest is metadata the envelope carries; only a
		// hash of the plaintext proves the layer is the one the manifest
		// names.
		if got := sha256Digest(layer.Content); got != d.Digest {
			return nil, DigestMismatchError{Expected: d.Digest, Actual: got}
		}
		img.Layers = append(img.Layers, *layer)
	}
	return img, nil
}

// Delete removes a container image's manifest from the registry. Its
// layer and config blobs are left in place: a push running alongside the
// delete may be storing the same blobs, and a manifest listing cannot
// prove a blob is unreferenced, so deleting them here could lose data.
func (r *Registry) Delete(ctx context.Context, ref string) error {
	if err := r.checkState(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateImageRef(ref); err != nil {
		return err
	}
	if r.storage == nil {
		return StorageNotConfiguredError{Op: "Delete"}
	}

	r.logger.Debug("deleting image", "ref", ref)

	// A digest-pinned name@sha256:<hex> is stored as name:sha256:<hex>,
	// the way Pull reads it.
	storageRef := pinnedStorageRef(ref)
	manifest, err := r.storage.GetManifest(ctx, storageRef)
	if err != nil {
		var notFound ManifestNotFoundError
		if errors.As(err, &notFound) {
			return ImageNotFoundError{Reference: ref}
		}
		return err
	}
	if manifest == nil {
		return ImageNotFoundError{Reference: ref}
	}

	// Deleting by digest goes through the distribution digest-deletion
	// path, so every tag that names the digest is removed with it.
	if digest := pushRefDigest(ref); digest != "" {
		name, _ := splitPushRef(ref)
		return r.DeleteManifest(ctx, name, digest)
	}
	return r.storage.DeleteManifest(ctx, ref)
}

// List returns image manifests matching the given options. The
// underlying QuicBaaSStorage performs the prefix-scan and pagination;
// IncludeEncrypted is honored at the storage layer (Phase 5 ignores
// it since encryption is deferred).
func (r *Registry) List(ctx context.Context, opts RegistryListOptions) ([]*ImageManifest, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.storage == nil {
		return nil, StorageNotConfiguredError{Op: "List"}
	}

	r.logger.Debug("listing images",
		"repository", opts.Repository,
		"tag_prefix", opts.TagPrefix,
		"limit", opts.Limit,
	)

	// List reports tagged images: the digest record a push also writes
	// (<repo>:sha256:<hex>) is the same image and is not listed again.
	// Digest records are dropped before counting, so List keeps reading
	// storage pages until it has opts.Limit tagged images or storage is
	// exhausted.
	var out []*ImageManifest
	cursor := ""
	for {
		sopts := ListOptions{
			Repository:  opts.Repository,
			Prefix:      opts.TagPrefix,
			Cursor:      cursor,
			IncludeTags: true,
		}
		if opts.Limit > 0 {
			sopts.Limit = opts.Limit - len(out)
		}
		res, err := r.storage.ListManifests(ctx, sopts)
		if err != nil {
			return nil, err
		}
		for i := range res.Manifests {
			m := res.Manifests[i]
			if strings.Contains(m.Reference, ":sha256:") {
				continue
			}
			out = append(out, &m)
		}
		if (opts.Limit > 0 && len(out) >= opts.Limit) || !res.HasMore || res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cursor = res.NextCursor
	}
	if out == nil {
		out = []*ImageManifest{}
	}
	return out, nil
}

// IssueChallenge returns a fresh single-use attestation nonce for clientID,
// valid for the configured NonceValidityDuration. The client quotes it as
// the TPM qualifying data and presents the quote, with the nonce, to
// VerifyClient. Challenges are held in this instance's memory, so the
// quote must come back to the instance that issued it.
func (r *Registry) IssueChallenge(ctx context.Context, clientID string) ([]byte, error) {
	if err := r.checkState(); err != nil {
		return nil, err
	}
	if clientID == "" {
		return nil, AttestationFailedError{Reason: "missing client ID"}
	}
	// A quote over the nonce is never older than the nonce, so bounding
	// the nonce's life by QuoteMaxAge bounds the quote's age.
	ttl := r.config.Attestation.NonceValidityDuration
	if maxAge := r.config.Attestation.QuoteMaxAge; maxAge > 0 && maxAge < ttl {
		ttl = maxAge
	}
	return r.challenges.issue(clientID, r.now(), ttl)
}

// VerifyClient verifies a client's attestation evidence.
func (r *Registry) VerifyClient(ctx context.Context, attestation *AttestationEvidence) error {
	if err := r.checkState(); err != nil {
		return err
	}

	if !r.config.Attestation.RequireAttestation {
		return nil
	}

	if attestation == nil {
		return AttestationRequiredError{}
	}

	if r.attestor == nil {
		return AttestationFailedError{Reason: "no attestation verifier configured"}
	}
	switch {
	case len(attestation.Quote) == 0:
		return AttestationFailedError{Reason: "missing quote"}
	case len(attestation.Signature) == 0:
		return AttestationFailedError{Reason: "missing signature"}
	case len(attestation.AIK) == 0:
		return AttestationFailedError{Reason: "missing AIK"}
	case attestation.ClientID == "":
		return AttestationFailedError{Reason: "missing client ID"}
	}

	r.logger.Debug("verifying client attestation",
		"client_id", attestation.ClientID,
	)

	// Freshness comes from the server's challenge, never the caller's
	// Timestamp: the nonce must be one IssueChallenge gave this client,
	// unexpired and unused, and it is spent here whatever the outcome.
	if reason := r.challenges.consume(attestation.ClientID, attestation.Nonce, r.now()); reason != "" {
		return InvalidQuoteError{Reason: reason}
	}

	// The quote signature is checked against the AIK and its qualifying
	// data against the nonce; only the PCR values the attestor verified
	// are trusted, never the caller's own claim.
	verified, err := r.attestor.VerifyQuote(ctx, attestation.Quote, attestation.Signature, attestation.AIK, attestation.Nonce)
	if err != nil {
		return InvalidQuoteError{Cause: err}
	}

	// Check if AIK is allowed
	if len(r.config.Attestation.AllowedAIKs) > 0 {
		allowed := false
		aikStr := aikToString(attestation.AIK)
		for _, aik := range r.config.Attestation.AllowedAIKs {
			if aik == aikStr {
				allowed = true
				break
			}
		}
		if !allowed {
			return AIKNotAllowedError{AIK: aikStr}
		}
	}

	// Verify required PCR values against the verified quote
	for pcrIndex, expectedValue := range r.config.Attestation.RequiredPCRs {
		actualValue, ok := verified[pcrIndex]
		if !ok {
			return PCRMismatchError{
				PCRIndex: pcrIndex,
				Expected: expectedValue,
				Actual:   nil,
			}
		}
		if !bytesEqual(expectedValue, actualValue) {
			return PCRMismatchError{
				PCRIndex: pcrIndex,
				Expected: expectedValue,
				Actual:   actualValue,
			}
		}
	}

	// Cache the session
	session := &RegistrySessionView{
		ClientID:   attestation.ClientID,
		AIK:        aikToString(attestation.AIK),
		PCRs:       verified,
		ValidUntil: r.now().Add(r.config.Attestation.CacheSessionDuration),
	}
	r.sessions.Store(attestation.ClientID, session)

	r.logger.Info("client attestation verified",
		"client_id", attestation.ClientID,
		"valid_until", session.ValidUntil,
	)

	return nil
}

// Close releases all resources held by the registry.
func (r *Registry) Close() error {
	if !r.closed.CompareAndSwap(false, true) {
		return RegistryClosedError{}
	}

	r.logger.Info("closing trusted registry")

	// Clear sessions
	r.sessions.Range(func(key, value interface{}) bool {
		r.sessions.Delete(key)
		return true
	})

	// The semaphores stay open: a Push or Pull waiting on one would panic
	// on a closed channel. Each re-checks the state once it has a slot.

	r.initialized.Store(false)

	r.logger.Info("trusted registry closed")

	return nil
}

// checkState verifies the registry is ready for operations.
func (r *Registry) checkState() error {
	// Check closed first - a closed registry should return RegistryClosedError
	// even if initialized is also false
	if r.closed.Load() {
		return RegistryClosedError{}
	}
	if !r.initialized.Load() {
		return RegistryNotInitializedError{}
	}
	return nil
}

// GetSession retrieves a cached session for a client.
func (r *Registry) GetSession(clientID string) (*RegistrySessionView, bool) {
	value, ok := r.sessions.Load(clientID)
	if !ok {
		return nil, false
	}

	session, isView := value.(*RegistrySessionView)
	if !isView || r.now().After(session.ValidUntil) {
		r.sessions.Delete(clientID)
		return nil, false
	}

	return session, true
}

// InvalidateSession removes a session from the cache.
func (r *Registry) InvalidateSession(clientID string) {
	r.sessions.Delete(clientID)
}

// imageRefRegex validates image references
// Supports:
// - Simple names: alpine
// - With tag: alpine:latest
// - With repository: myrepo/myimage, myrepo/myimage:v1
// - With registry: registry.example.com/myrepo/myimage:v1
// - With port: localhost:5000/myimage:v1, registry.io:443/myrepo/myimage:tag
// - With digest: myrepo/myimage@sha256:abc123...
//
// Repository path components and tags follow the OCI distribution-spec
// grammar ("Pulling manifests"): a component is
// [a-z0-9]+((\.|_|__|-+)[a-z0-9]+)* and a tag is
// [a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}.
var imageRefRegex = regexp.MustCompile(`^(?:(?:[a-z0-9]+(?:[._-][a-z0-9]+)*(?::[0-9]+)?)/)?` +
	ociPathComponent + `(?:/` + ociPathComponent + `)*` +
	`(?::` + ociTag + `)?(?:@sha256:[a-f0-9]{64})?$`)

const (
	// ociPathComponent is one OCI distribution-spec repository path component.
	ociPathComponent = `[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*`
	// ociTag is an OCI distribution-spec tag (at most 128 characters).
	ociTag = `[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}`
	// maxRepositoryNameLength bounds a repository name, as the OCI
	// distribution spec allows registries to.
	maxRepositoryNameLength = 255
)

// repositoryNameRegex is the OCI distribution-spec repository name
// grammar: path components separated by single slashes.
var repositoryNameRegex = regexp.MustCompile("^" + ociPathComponent + "(?:/" + ociPathComponent + ")*$")

// ValidRepositoryName reports whether name is an OCI distribution-spec
// repository name of at most 255 characters.
func ValidRepositoryName(name string) bool {
	return len(name) <= maxRepositoryNameLength && repositoryNameRegex.MatchString(name)
}

// validateImageRef validates an image reference format.
func validateImageRef(ref string) error {
	if ref == "" {
		return InvalidImageRefError{Reference: ref, Reason: "reference cannot be empty"}
	}

	// Check for overly long references
	if len(ref) > 256 {
		return InvalidImageRefError{Reference: ref, Reason: "reference too long"}
	}

	// Validate the reference
	if !imageRefRegex.MatchString(ref) {
		return InvalidImageRefError{Reference: ref, Reason: "invalid format"}
	}

	return nil
}

// validateImageDigests checks that every layer and the config are stored
// under the sha256 of their plaintext bytes and that the manifest's layer
// descriptors name exactly the pushed layers, so a push cannot write
// bytes under a digest another image references.
func validateImageDigests(ref string, image *Image) error {
	for i := range image.Layers {
		l := &image.Layers[i]
		if !strings.HasPrefix(l.Digest, "sha256:") {
			return InvalidDigestError{Digest: l.Digest, Reason: "layer digest must be sha256"}
		}
		if actual := sha256Digest(l.Content); l.Digest != actual {
			return DigestMismatchError{Expected: l.Digest, Actual: actual}
		}
	}
	if len(image.Manifest.Layers) != len(image.Layers) {
		return InvalidManifestError{Reference: ref, Reason: "manifest layers do not match the pushed layers"}
	}
	for i := range image.Layers {
		if image.Manifest.Layers[i].Digest != image.Layers[i].Digest {
			return InvalidManifestError{Reference: ref, Reason: "manifest layer descriptor does not match the pushed layer"}
		}
	}
	if len(image.Config) > 0 {
		if actual := sha256Digest(image.Config); image.Manifest.Config.Digest != actual {
			return DigestMismatchError{Expected: image.Manifest.Config.Digest, Actual: actual}
		}
	}
	return nil
}

// aikToString converts an AIK byte slice to a string representation.
func aikToString(aik []byte) string {
	if len(aik) == 0 {
		return ""
	}
	return computeAIKFingerprint(aik)
}
