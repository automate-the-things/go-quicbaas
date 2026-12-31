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

// Package secrets provides secret storage and retrieval functionality for QuicBaaS.
// All cryptographic operations use the SecretsEncryptor interface for unified
// encryption support (DEK-based and direct KMS).
package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// secretsKeyPrefix is the storage prefix for all secrets.
const secretsKeyPrefix = "secrets/"

// DefaultAlgorithm is the default encryption algorithm for secrets.
const DefaultAlgorithm = "AES-256-GCM"

// SupportedAlgorithms lists the encryption algorithms supported for secrets.
var SupportedAlgorithms = []string{
	"AES-128-GCM",
	"AES-192-GCM",
	"AES-256-GCM",
	"CHACHA20-POLY1305",
	"XCHACHA20-POLY1305",
}

// EncryptedBackend provides encrypted secret storage using the SecretsEncryptor interface.
// All secret data is encrypted before storage and decrypted on retrieval.
// Uses interfaces.KVStore for underlying storage (memory, PebbleDB, or Raft).
type EncryptedBackend struct {
	// store is the underlying KV storage (memory, pebble, raft, etc.)
	store interfaces.KVStore

	// encryptor handles encryption/decryption operations
	encryptor interfaces.SecretsEncryptor

	// defaultKeyIdentifier is the key identifier used when none is specified (e.g., "dek:global")
	defaultKeyIdentifier string

	// defaultAlgorithm is the encryption algorithm when none is specified
	defaultAlgorithm string

	logger interfaces.Logger
	mu     sync.RWMutex
}

// EncryptedBackendOptions configures the encrypted backend.
type EncryptedBackendOptions struct {
	// Store is the underlying KV storage (required).
	// Can be a memory, PebbleDB, or Raft-backed store.
	Store interfaces.KVStore

	// Encryptor handles encryption/decryption operations (required).
	Encryptor interfaces.SecretsEncryptor

	// DefaultKeyIdentifier is the key identifier to use when none is specified.
	// If empty, "dek:global" will be used.
	// Can be a DEKID (e.g., "dek:global", "dek:tenant:acme-corp") or a KeyID.
	DefaultKeyIdentifier string

	// DefaultAlgorithm is the encryption algorithm when none is specified.
	// If empty, AES-256-GCM will be used.
	DefaultAlgorithm string

	// Logger for operation logging (optional).
	Logger interfaces.Logger
}

// StoreOptions provides flexible key selection for Store operations.
type StoreOptions struct {
	// TenantID specifies a tenant-specific DEK to use.
	// If set, uses "dek:tenant:{TenantID}" as the key identifier.
	TenantID string

	// KeyIdentifier specifies a custom key identifier to use.
	// Can be a DEKID or a KeyID in go-xkms format.
	// Takes precedence over TenantID.
	KeyIdentifier string

	// Algorithm specifies the encryption algorithm to use.
	// If empty, the backend's default algorithm is used.
	Algorithm string
}

// encryptedEntry stores encrypted secret data with metadata.
// This structure is persisted to storage as JSON.
type encryptedEntry struct {
	// KeyIdentifier is either a DEKID (e.g., "dek:global", "dek:tenant:{id}")
	// or a KeyID in go-xkms format for direct KMS key reference.
	KeyIdentifier string `json:"key_identifier"`

	// KeyVersion tracks the version of the key used for encryption.
	KeyVersion uint64 `json:"key_version"`

	// Algorithm is the encryption algorithm used
	Algorithm string `json:"algorithm"`

	// Nonce is the nonce/IV used for encryption
	Nonce []byte `json:"nonce"`

	// Ciphertext is the encrypted data
	Ciphertext []byte `json:"ciphertext"`

	// Tag is the authentication tag (for AEAD modes)
	Tag []byte `json:"tag"`

	// AAD is Additional Authenticated Data bound to the ciphertext
	AAD []byte `json:"aad"`

	// EncryptedAt records when the encryption occurred
	EncryptedAt time.Time `json:"encrypted_at"`

	// Metadata is unencrypted metadata about the secret
	Metadata map[string]string `json:"metadata"`

	// Version is the secret version number
	Version int `json:"version"`

	// Deleted indicates soft delete status
	Deleted bool `json:"deleted"`

	// CreatedAt is when this version was created
	CreatedAt time.Time `json:"created_at"`

	// CreatedBy is the authenticated principal that minted this version
	CreatedBy string `json:"created_by,omitempty"`

	// DeletedAt is when this version was deleted (if applicable)
	DeletedAt *time.Time `json:"deleted_at,omitempty"`

	// Legacy support: KeyID field for backward compatibility
	// If present and KeyIdentifier is empty, use KeyID as KeyIdentifier
	KeyID string `json:"key_id,omitempty"`
}

// secretVersions stores all versions of a secret.
type secretVersions struct {
	Versions []*encryptedEntry `json:"versions"`
	Deleted  bool              `json:"deleted"`
	// Latest is the last version number issued in this lifetime. Pruning
	// drops versions from Versions, so a version number is not a list
	// position; a record written before Latest existed has 0 here and its
	// version numbers are list positions.
	Latest int `json:"latest,omitempty"`
	// Lifetime names this history (LifetimeReader): drawn when the path is
	// first written and kept until Destroy removes the history, so a
	// recreation that reaches the same version with the same content is
	// still another lifetime. A history written before it existed has "".
	Lifetime string `json:"lifetime,omitempty"`
}

// latest returns the last version number issued in this lifetime.
func (v *secretVersions) latest() int {
	if v == nil {
		return 0
	}
	if v.Latest > 0 {
		return v.Latest
	}
	return len(v.Versions)
}

// find returns the entry numbered version, or nil when it was dropped.
func (v *secretVersions) find(version int) *encryptedEntry {
	for _, e := range v.Versions {
		if e.Version == version {
			return e
		}
	}
	return nil
}

// isPrunedTombstone reports whether e is a pruned version: destroyed and
// holding no payload.
func (e *encryptedEntry) isPrunedTombstone() bool {
	return e.Deleted && e.Ciphertext == nil && e.Metadata == nil
}

// NewEncryptedBackend creates a new encrypted secrets backend.
// The encryptor must be provided and non-nil.
func NewEncryptedBackend(opts *EncryptedBackendOptions) (*EncryptedBackend, error) {
	if opts == nil {
		return nil, ErrNilOptions
	}
	if opts.Store == nil {
		return nil, ErrNilStore
	}
	if opts.Encryptor == nil {
		return nil, ErrNilEncryptor
	}

	// Set defaults
	defaultKeyIdentifier := opts.DefaultKeyIdentifier
	if defaultKeyIdentifier == "" {
		defaultKeyIdentifier = string(DEKIDGlobal)
	}

	defaultAlgorithm := opts.DefaultAlgorithm
	if defaultAlgorithm == "" {
		defaultAlgorithm = DefaultAlgorithm
	}

	// Validate algorithm
	if !isValidAlgorithm(defaultAlgorithm) {
		return nil, ErrUnsupportedAlgorithm
	}

	eb := &EncryptedBackend{
		store:                opts.Store,
		encryptor:            opts.Encryptor,
		defaultKeyIdentifier: defaultKeyIdentifier,
		defaultAlgorithm:     defaultAlgorithm,
		logger:               opts.Logger,
	}

	if eb.logger != nil {
		eb.logger.WithFields(map[string]interface{}{
			"default_key_identifier": defaultKeyIdentifier,
			"default_algorithm":      defaultAlgorithm,
		}).Info("Encrypted secrets backend initialized with SecretsEncryptor")
	}

	return eb, nil
}

// isValidAlgorithm checks if the algorithm is supported.
func isValidAlgorithm(algorithm string) bool {
	for _, a := range SupportedAlgorithms {
		if strings.EqualFold(a, algorithm) {
			return true
		}
	}
	return false
}

// Store saves a secret at the specified path with encryption using the default key identifier.
func (eb *EncryptedBackend) Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error {
	return eb.StoreWithOptions(ctx, path, data, metadata, nil)
}

// StoreWithKey saves a secret encrypted with the specified key identifier.
//
// Deprecated: Use StoreWithOptions for more flexibility.
func (eb *EncryptedBackend) StoreWithKey(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, keyIdentifier string) error {
	return eb.StoreWithOptions(ctx, path, data, metadata, &StoreOptions{
		KeyIdentifier: keyIdentifier,
	})
}

// StoreWithAlgorithm saves a secret encrypted with the specified key identifier and algorithm.
//
// Deprecated: Use StoreWithOptions for more flexibility.
func (eb *EncryptedBackend) StoreWithAlgorithm(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, keyIdentifier, algorithm string) error {
	return eb.StoreWithOptions(ctx, path, data, metadata, &StoreOptions{
		KeyIdentifier: keyIdentifier,
		Algorithm:     algorithm,
	})
}

// StoreWithOptions saves a secret encrypted with options for flexible key selection.
// If opts is nil or opts.KeyIdentifier is empty, uses the default key identifier.
// If opts.TenantID is set and KeyIdentifier is empty, uses "dek:tenant:{tenantID}".
func (eb *EncryptedBackend) StoreWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, opts *StoreOptions) error {
	_, err := eb.storeVersion(ctx, path, nil, data, metadata, opts)
	return err
}

// StoreVersion saves a secret as Store does and returns the version it
// assigned.
func (eb *EncryptedBackend) StoreVersion(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	return eb.storeVersion(ctx, path, nil, data, metadata, nil)
}

// StoreVersionIfCurrent implements ConditionalVersionedBackend: it stores a
// new version only while the path's current record is the one read. Within
// the process the backend's lock holds the check and the write together;
// on a store that arbitrates both creation and rewrites (PutIfAbsent and
// CompareAndSwap), the write is also conditional on the exact bytes checked,
// so a writer in another process that lands between them refuses this one.
func (eb *EncryptedBackend) StoreVersionIfCurrent(ctx context.Context, path string, expected ReadVersion, data map[string][]byte, metadata map[string]string) (int, error) {
	if expected.Version <= 0 {
		return 0, staleReadError(expected, 0, false, false)
	}
	if _, guarded := eb.store.(historyGuardedKVStore); !guarded {
		return 0, errUnguardedConditionalWrite()
	}
	return eb.storeVersion(ctx, path, &expected, data, metadata, nil)
}

// StoreVersionIfAbsent stores a new version only while path has no current,
// undeleted record; the check is part of the guarded publication, so of two
// writers that both observed the path absent only one publishes and the
// other gets ErrWriteConflict. A store without compare-and-swap is refused.
func (eb *EncryptedBackend) StoreVersionIfAbsent(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) (int, error) {
	if _, guarded := eb.store.(historyGuardedKVStore); !guarded {
		return 0, errUnguardedConditionalWrite()
	}
	return eb.storeVersion(ctx, path, absentRead(), data, metadata, nil)
}

// storeVersion encrypts and saves a secret under opts and returns the
// version it assigned.
func (eb *EncryptedBackend) storeVersion(ctx context.Context, path string, expected *ReadVersion, data map[string][]byte, metadata map[string]string, opts *StoreOptions) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if len(data) == 0 {
		return 0, ErrEmptyData
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}

	eb.mu.Lock()
	defer eb.mu.Unlock()

	// Determine key identifier
	keyIdentifier := eb.defaultKeyIdentifier
	algorithm := eb.defaultAlgorithm

	if opts != nil {
		// KeyIdentifier takes precedence
		if opts.KeyIdentifier != "" {
			keyIdentifier = opts.KeyIdentifier
		} else if opts.TenantID != "" {
			// Build tenant-specific DEKID
			keyIdentifier = string(NewTenantDEKID(opts.TenantID))
			if keyIdentifier == "" {
				return 0, ErrInvalidTenantID
			}
		}

		// Use custom algorithm if specified
		if opts.Algorithm != "" {
			algorithm = opts.Algorithm
		}
	}

	// An unconditional write that loses its publication to another
	// instance (a concurrent write, prune or delete) reloads and reapplies;
	// a conditional one is refused instead.
	for attempt := 1; ; attempt++ {
		// Load existing versions or create new
		versions, observedRaw, err := eb.loadVersionsRaw(ctx, path)
		if err != nil && !errors.Is(err, ErrSecretNotFound) {
			return 0, &SecretsCauseError{Message: "failed to load existing versions", Cause: err}
		}
		if expected != nil {
			if err := eb.checkReadVersion(ctx, versions, *expected); err != nil {
				return 0, err
			}
			// A conditional write supersedes the record read (a scheduled
			// rotation): without explicit options it keeps that record's key and
			// algorithm, so a secret stored under a tenant DEK or an HSM key is
			// not re-encrypted under the backend's default key.
			if opts == nil && !expected.absent {
				last := versions.Versions[len(versions.Versions)-1]
				// The read path's key: KeyIdentifier, or a legacy record's KeyID.
				if last.KeyIdentifier != "" {
					keyIdentifier = last.KeyIdentifier
				} else if last.KeyID != "" {
					keyIdentifier = last.KeyID
				}
				if last.Algorithm != "" {
					algorithm = last.Algorithm
				}
			}
		}

		// Validate algorithm
		if !isValidAlgorithm(algorithm) {
			return 0, ErrUnsupportedAlgorithm
		}

		// Serialize the secret data for encryption
		plaintext, err := json.Marshal(data)
		if err != nil {
			return 0, ErrSerializationFailed
		}

		// Encrypt using SecretsEncryptor
		encryptOpts := &interfaces.EncryptOptions{
			Algorithm: algorithm,
			AAD:       []byte(path), // Use path as AAD for binding
		}
		blob, err := eb.encryptor.Encrypt(ctx, keyIdentifier, plaintext, encryptOpts)
		if err != nil {
			return 0, &SecretsSentinelCauseError{Sentinel: ErrEncryptionFailed, Cause: err}
		}
		if versions == nil {
			lifetime, err := newLifetime()
			if err != nil {
				return 0, err
			}
			versions = &secretVersions{
				Versions: make([]*encryptedEntry, 0, 1),
				Lifetime: lifetime,
			}
		}

		// Create new encrypted entry with all fields from blob
		now := time.Now()
		newVersion := versions.latest() + 1
		entry := &encryptedEntry{
			KeyIdentifier: blob.KeyIdentifier,
			KeyVersion:    blob.KeyVersion,
			Algorithm:     blob.Algorithm,
			Nonce:         blob.Nonce,
			Ciphertext:    blob.Ciphertext,
			Tag:           blob.Tag,
			AAD:           blob.AAD,
			EncryptedAt:   blob.EncryptedAt,
			Metadata:      metadata,
			Version:       newVersion,
			Deleted:       false,
			CreatedAt:     now,
			CreatedBy:     auth.PrincipalFromContext(ctx),
		}

		versions.Versions = append(versions.Versions, entry)
		versions.Latest = newVersion
		versions.Deleted = false

		// Save to storage
		if expected != nil {
			if err := eb.saveVersionsIfUnchanged(ctx, path, versions, observedRaw, *expected); err != nil {
				return 0, err
			}
		} else {
			stored, err := eb.publishVersions(ctx, path, versions, observedRaw)
			if err != nil {
				return 0, &SecretsCauseError{Message: "failed to save secret", Cause: err}
			}
			if !stored {
				if attempt < historyWriteAttempts {
					continue
				}
				return 0, &SecretsCauseError{Message: "failed to save secret", Cause: ErrWriteConflict}
			}
		}

		if eb.logger != nil {
			eb.logger.WithFields(map[string]interface{}{
				"path":           path,
				"key_identifier": blob.KeyIdentifier,
				"algorithm":      blob.Algorithm,
				"version":        newVersion,
			}).Info("Secret stored with SecretsEncryptor")
		}

		return newVersion, nil
	}
}

// PruneVersions destroys every version of path older than its newest keep
// live versions. The earliest version is kept as a tombstone (ciphertext,
// nonce, tag, AAD and metadata dropped, CreatedAt kept) so the secret's
// creation time survives; every other pruned version is removed from the
// record, which stays at keep live versions plus that tombstone. The record
// tracks the latest version number separately, so numbering continues past
// the removed versions. Only a store that guards both creation and rewrites
// (PutIfAbsent and CompareAndSwap) can prune; the rewrite holds only while the record is the one read: a write that lands in between wins,
// and the prune stores nothing and reports nothing pruned (the next write
// prunes again).
func (eb *EncryptedBackend) PruneVersions(ctx context.Context, path string, keep int) (int, error) {
	return eb.pruneVersions(ctx, path, keep, nil)
}

// PruneVersionsIfCurrent prunes as PruneVersions does only while the path's
// current record is expected, checked against the history the prune
// publishes over: a write that lands in between (a newer retention policy)
// wins, and the prune removes nothing and returns ErrWriteConflict.
func (eb *EncryptedBackend) PruneVersionsIfCurrent(ctx context.Context, path string, expected ReadVersion, keep int) (int, error) {
	return eb.pruneVersions(ctx, path, keep, &expected)
}

func (eb *EncryptedBackend) pruneVersions(ctx context.Context, path string, keep int, expected *ReadVersion) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if keep < 1 {
		return 0, ErrVersionMustBePositive
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}

	eb.mu.Lock()
	defer eb.mu.Unlock()

	versions, observedRaw, err := eb.loadVersionsRaw(ctx, path)
	if err != nil {
		return 0, err
	}
	if expected != nil {
		if err := eb.checkReadVersion(ctx, versions, *expected); err != nil {
			return 0, err
		}
	}
	// Retained: the newest keep entries that can be rolled back to, and the
	// latest entry. A soft-deleted entry keeps its payload, but GetVersion and
	// Rollback refuse it, so it never counts toward keep.
	all := versions.Versions
	last := len(all) - 1
	retain := make([]bool, len(all))
	retain[last] = true
	for i, live := last, 0; i >= 0 && live < keep; i-- {
		if !all[i].Deleted {
			retain[i] = true
			live++
		}
	}
	// THE EARLIEST ENTRY IS THE SECRET'S CREATION TIME: when not retained it
	// is pruned to a tombstone (payload dropped, CreatedAt kept) so a
	// listing's created_at stays the first write's time. Every other entry
	// not retained is dropped outright, so the history stays at keep live
	// versions plus the latest entry and one tombstone. An existing
	// tombstone never counts as pruned.
	pruned, dropped := 0, 0
	now := time.Now()
	first := all[0]
	if !retain[0] && !first.isPrunedTombstone() {
		first.Deleted = true
		first.Nonce = nil
		first.Ciphertext = nil
		first.Tag = nil
		first.AAD = nil
		first.Metadata = nil
		if first.DeletedAt == nil {
			first.DeletedAt = &now
		}
		pruned++
	}
	kept := make([]*encryptedEntry, 0, len(all))
	kept = append(kept, first)
	for i := 1; i < len(all); i++ {
		if retain[i] {
			kept = append(kept, all[i])
			continue
		}
		dropped++
		if !all[i].isPrunedTombstone() {
			pruned++
		}
	}
	if pruned == 0 && dropped == 0 {
		return 0, nil
	}
	// Latest is fixed before the slice shrinks, so a record written before
	// Latest existed keeps its numbering.
	versions.Latest = versions.latest()
	versions.Versions = kept

	// Publication is a compare-and-swap of the exact history this prune
	// read. eb.mu is per instance: another instance on the same store can
	// Delete, Destroy or write the secret after the read, and an
	// unconditional save would revive the deleted secret or drop the
	// acknowledged write. A store without both PutIfAbsent and
	// CompareAndSwap cannot prune: a creation on a CAS-only store is a plain
	// Put that could overwrite the pruned history.
	g, guarded := eb.store.(historyGuardedKVStore)
	if !guarded {
		return 0, &SecretsSentinelCauseError{Sentinel: ErrPruneUnsupported,
			Cause: errors.New("the backing store does not guard both creation and compare-and-swap to arbitrate the prune")}
	}
	raw, err := json.Marshal(versions)
	if err != nil {
		return 0, ErrSerializationFailed
	}
	stored, err := g.CompareAndSwap(ctx, secretKey(path), observedRaw, raw)
	if err != nil {
		return 0, &SecretsCauseError{Message: "prune versions", Cause: err}
	}
	if !stored {
		if expected != nil {
			// A conditional prune decided on a history another writer
			// changed before the swap: the decision is stale, which the
			// caller must tell apart from a retention already satisfied.
			return 0, ErrWriteConflict
		}
		return 0, nil
	}
	return pruned, nil
}

// Get retrieves a secret from the specified path.
func (eb *EncryptedBackend) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	if path == "" {
		return nil, nil, ErrInvalidPath
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}

	eb.mu.RLock()
	defer eb.mu.RUnlock()

	versions, err := eb.loadVersions(ctx, path)
	if err != nil {
		return nil, nil, err
	}

	if versions.Deleted || len(versions.Versions) == 0 {
		return nil, nil, ErrSecretDeleted
	}

	// Get latest version
	entry := versions.Versions[len(versions.Versions)-1]
	if entry.Deleted {
		return nil, nil, ErrSecretDeleted
	}

	// Decrypt the data
	data, err := eb.decryptEntry(ctx, entry)
	if err != nil {
		return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrDecryptionFailed, Cause: err}
	}

	// Include version in metadata
	metadata := make(map[string]string)
	for k, v := range entry.Metadata {
		metadata[k] = v
	}
	metadata["version"] = fmt.Sprintf("%d", entry.Version)

	return data, metadata, nil
}

// GetVersion retrieves a specific version of a secret.
func (eb *EncryptedBackend) GetVersion(ctx context.Context, path string, version int) (map[string][]byte, map[string]string, error) {
	if path == "" {
		return nil, nil, ErrInvalidPath
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}

	eb.mu.RLock()
	defer eb.mu.RUnlock()

	versions, err := eb.loadVersions(ctx, path)
	if err != nil {
		return nil, nil, err
	}

	if version < 1 || version > versions.latest() {
		return nil, nil, ErrVersionNotFound
	}

	entry := versions.find(version)
	if entry == nil || entry.Deleted {
		return nil, nil, ErrVersionDestroyed
	}

	// Decrypt the data
	data, err := eb.decryptEntry(ctx, entry)
	if err != nil {
		return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrDecryptionFailed, Cause: err}
	}

	// Include version in metadata
	metadata := make(map[string]string)
	for k, v := range entry.Metadata {
		metadata[k] = v
	}
	metadata["version"] = fmt.Sprintf("%d", entry.Version)

	return data, metadata, nil
}

// List returns all secret paths matching the prefix.
func (eb *EncryptedBackend) List(ctx context.Context, prefix string) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	eb.mu.RLock()
	defer eb.mu.RUnlock()

	allKeys, err := eb.store.List(ctx, secretKey(prefix))
	if err != nil {
		return nil, err
	}

	// Filter out deleted secrets and strip prefix
	var paths []string
	for _, key := range allKeys {
		// Strip our internal prefix
		cleanPath := strings.TrimPrefix(key, "secrets/")

		// Check if deleted
		versions, err := eb.loadVersions(ctx, cleanPath)
		if err != nil {
			continue
		}
		if !versions.Deleted {
			paths = append(paths, cleanPath)
		}
	}

	return paths, nil
}

// Delete removes a secret (soft delete, keeps versions).
func (eb *EncryptedBackend) Delete(ctx context.Context, path string) error {
	if path == "" {
		return ErrInvalidPath
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	eb.mu.Lock()
	defer eb.mu.Unlock()

	for attempt := 1; ; attempt++ {
		versions, observedRaw, err := eb.loadVersionsRaw(ctx, path)
		if err != nil {
			return err
		}

		if versions.Deleted {
			return ErrSecretDeleted
		}

		now := time.Now()
		versions.Deleted = true

		// Mark latest version as deleted
		if len(versions.Versions) > 0 {
			latest := versions.Versions[len(versions.Versions)-1]
			latest.Deleted = true
			latest.DeletedAt = &now
		}

		// Published against the history read, so a prune or write by another
		// instance in between is not overwritten with this stale copy.
		stored, err := eb.publishVersions(ctx, path, versions, observedRaw)
		if err != nil {
			return err
		}
		if stored {
			return nil
		}
		if attempt >= historyWriteAttempts {
			return ErrWriteConflict
		}
	}
}

// Destroy permanently removes all versions of a secret.
func (eb *EncryptedBackend) Destroy(ctx context.Context, path string) error {
	if path == "" {
		return ErrInvalidPath
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	eb.mu.Lock()
	defer eb.mu.Unlock()

	return eb.store.Delete(ctx, secretKey(path))
}

// ListVersions returns metadata for all versions of a secret.
func (eb *EncryptedBackend) ListVersions(ctx context.Context, path string) ([]*VersionMetadata, error) {
	if path == "" {
		return nil, ErrInvalidPath
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	eb.mu.RLock()
	defer eb.mu.RUnlock()

	versions, err := eb.loadVersions(ctx, path)
	if err != nil {
		return nil, err
	}

	result := make([]*VersionMetadata, len(versions.Versions))
	for i, entry := range versions.Versions {
		result[i] = &VersionMetadata{
			Version:   entry.Version,
			CreatedAt: entry.CreatedAt,
			CreatedBy: entry.CreatedBy,
			Deleted:   entry.Deleted,
			DeletedAt: entry.DeletedAt,
			Pruned:    entry.isPrunedTombstone(),
		}
	}

	return result, nil
}

// RollbackVersion returns the version it stored. It restores a previous version as the current version.
func (eb *EncryptedBackend) RollbackVersion(ctx context.Context, path string, version int) (int, error) {
	if path == "" {
		return 0, ErrInvalidPath
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}

	eb.mu.Lock()
	defer eb.mu.Unlock()

	for attempt := 1; ; attempt++ {
		versions, observedRaw, err := eb.loadVersionsRaw(ctx, path)
		if err != nil {
			return 0, err
		}

		if version < 1 || version > versions.latest() {
			return 0, ErrVersionNotFound
		}

		oldEntry := versions.find(version)
		if oldEntry == nil || oldEntry.Deleted {
			return 0, ErrVersionDestroyed
		}

		// Create a new version that copies the old entry's encryption fields
		now := time.Now()
		newVersion := versions.latest() + 1
		newEntry := &encryptedEntry{
			KeyIdentifier: oldEntry.KeyIdentifier,
			KeyVersion:    oldEntry.KeyVersion,
			Algorithm:     oldEntry.Algorithm,
			Nonce:         oldEntry.Nonce,
			Ciphertext:    oldEntry.Ciphertext,
			Tag:           oldEntry.Tag,
			AAD:           oldEntry.AAD,
			EncryptedAt:   oldEntry.EncryptedAt, // Keep original encryption timestamp
			Metadata:      oldEntry.Metadata,
			Version:       newVersion,
			Deleted:       false,
			CreatedAt:     now,
			CreatedBy:     auth.PrincipalFromContext(ctx),
		}

		versions.Versions = append(versions.Versions, newEntry)
		versions.Latest = newVersion
		versions.Deleted = false

		// Published against the history read: a version another instance
		// pruned after this read is refused here and re-checked on reload,
		// not copied back from the stale history.
		stored, err := eb.publishVersions(ctx, path, versions, observedRaw)
		if err != nil {
			return 0, err
		}
		if stored {
			return newVersion, nil
		}
		if attempt >= historyWriteAttempts {
			return 0, ErrWriteConflict
		}
	}
}

// Rollback restores a previous version as RollbackVersion does.
func (eb *EncryptedBackend) Rollback(ctx context.Context, path string, version int) error {
	_, err := eb.RollbackVersion(ctx, path, version)
	return err
}

// Type returns the backend type identifier.
func (eb *EncryptedBackend) Type() string {
	return "encrypted"
}

// Close is a no-op since KVStore lifecycle is managed externally.
func (eb *EncryptedBackend) Close() error {
	return nil
}

// decryptEntry decrypts an encrypted entry using the SecretsEncryptor.
// Handles both new format (with EncryptedBlob fields) and legacy format (with KeyID).
func (eb *EncryptedBackend) decryptEntry(ctx context.Context, entry *encryptedEntry) (map[string][]byte, error) {
	// Check context
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Handle backward compatibility: migrate old KeyID field to KeyIdentifier
	keyIdentifier := entry.KeyIdentifier
	if keyIdentifier == "" && entry.KeyID != "" {
		// Legacy format detected
		keyIdentifier = entry.KeyID
		if eb.logger != nil {
			eb.logger.WithFields(map[string]interface{}{
				"legacy_key_id": entry.KeyID,
			}).Warn("Detected legacy KeyID field, migrating to KeyIdentifier")
		}
	}

	if keyIdentifier == "" {
		return nil, ErrMissingKeyIdentifier
	}

	// Build EncryptedBlob structure for decryption
	blob := &interfaces.EncryptedBlob{
		KeyIdentifier: keyIdentifier,
		KeyVersion:    entry.KeyVersion,
		Algorithm:     entry.Algorithm,
		Nonce:         entry.Nonce,
		Ciphertext:    entry.Ciphertext,
		Tag:           entry.Tag,
		AAD:           entry.AAD,
		EncryptedAt:   entry.EncryptedAt,
	}

	// Decrypt using SecretsEncryptor
	plaintext, err := eb.encryptor.Decrypt(ctx, blob)
	if err != nil {
		return nil, &SecretsSentinelCauseError{Sentinel: ErrDecryptionFailed, Cause: err}
	}

	// Deserialize the secret data, WIPING the decrypted serialization buffer
	// either way (review 979): json.Unmarshal copies every value into fresh
	// allocations, so after it returns the plaintext buffer is a dangling
	// reversible copy of the whole record — exactly what the guarded-use
	// wipe upstream cannot reach.
	var data map[string][]byte
	err = unmarshalWiped(plaintext, &data)
	if err != nil {
		return nil, ErrDeserializationFailed
	}

	return data, nil
}

// unmarshalWiped decodes buf into dst and zeroes buf before returning,
// success or failure: the buffer is a this-call plaintext copy, and decoding
// duplicates whatever dst needs, so nothing may keep reading it afterwards.
func unmarshalWiped(buf []byte, dst any) error {
	defer func() {
		for i := range buf {
			buf[i] = 0
		}
	}()
	return json.Unmarshal(buf, dst)
}

// CurrentLifetime returns the lifetime of path's history (LifetimeReader),
// or "" when the path has none.
func (eb *EncryptedBackend) CurrentLifetime(ctx context.Context, path string) (string, error) {
	if path == "" {
		return "", ErrInvalidPath
	}
	versions, err := eb.loadVersions(ctx, path)
	if err != nil {
		if errors.Is(err, ErrSecretNotFound) {
			return "", nil
		}
		return "", err
	}
	if versions == nil {
		return "", nil
	}
	return versions.Lifetime, nil
}

// loadVersions loads all versions of a secret from storage.
func (eb *EncryptedBackend) loadVersions(ctx context.Context, path string) (*secretVersions, error) {
	versions, _, err := eb.loadVersionsRaw(ctx, path)
	return versions, err
}

// checkReadVersion refuses a conditional write unless the path's current
// record is the one read: the number, undeleted, and (because Destroy lets
// the numbering restart) the same data and metadata.
func (eb *EncryptedBackend) checkReadVersion(ctx context.Context, versions *secretVersions, expected ReadVersion) error {
	if expected.absent {
		if versions == nil || len(versions.Versions) == 0 || versions.Deleted || versions.Versions[len(versions.Versions)-1].Deleted {
			return nil
		}
		return staleReadError(expected, versions.latest(), false, true)
	}
	if versions == nil || len(versions.Versions) == 0 {
		return staleReadError(expected, 0, false, false)
	}
	current := versions.latest()
	last := versions.Versions[len(versions.Versions)-1]
	if current != expected.Version || versions.Deleted || last.Deleted {
		return staleReadError(expected, current, versions.Deleted || last.Deleted, false)
	}
	if versions.Lifetime != expected.Lifetime {
		return staleReadError(expected, current, false, true)
	}
	data, err := eb.decryptEntry(ctx, last)
	if err != nil {
		return &SecretsSentinelCauseError{Sentinel: ErrDecryptionFailed, Cause: err}
	}
	defer func() {
		for _, v := range data {
			clear(v)
		}
	}()
	if !expected.holds(data, last.Metadata) {
		return staleReadError(expected, current, false, true)
	}
	return nil
}

// saveVersionsIfUnchanged writes versions only while the stored record is
// still the bytes the check read (observedRaw; nil: absent). A store that
// cannot arbitrate gets the plain write, held only by the backend's lock.
func (eb *EncryptedBackend) saveVersionsIfUnchanged(ctx context.Context, path string, versions *secretVersions, observedRaw []byte, expected ReadVersion) error {
	g, guarded := eb.store.(historyGuardedKVStore)
	if !guarded {
		return errUnguardedConditionalWrite()
	}
	raw, err := json.Marshal(versions)
	if err != nil {
		return ErrSerializationFailed
	}
	var stored bool
	switch {
	case observedRaw == nil && expected.absent:
		// A first write publishes only while no record exists: of two
		// writers that both observed the path absent, one publishes.
		creator, ok := eb.store.(interface {
			PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
		})
		if !ok {
			return errUnguardedConditionalWrite()
		}
		stored, err = creator.PutIfAbsent(ctx, secretKey(path), raw)
	case observedRaw == nil:
		// checkReadVersion refuses an absent record; nothing to publish over.
		return staleReadError(expected, 0, false, false)
	default:
		stored, err = g.CompareAndSwap(ctx, secretKey(path), observedRaw, raw)
	}
	if err != nil {
		return &SecretsCauseError{Message: "failed to save secret", Cause: err}
	}
	if !stored {
		return staleReadError(expected, 0, false, true)
	}
	return nil
}

// loadVersionsRaw is loadVersions that also returns the stored bytes (nil
// when the path is absent), for a write conditional on them.
func (eb *EncryptedBackend) loadVersionsRaw(ctx context.Context, path string) (*secretVersions, []byte, error) {
	data, err := eb.store.Get(ctx, secretKey(path))
	if err != nil {
		// ABSENCE AND OUTAGE STAY DISTINCT. The KVStore contract reports a
		// missing key as a QBError with ErrNotFound; only that is absence.
		// Every other failure — a Raft election, an I/O error, a timeout —
		// says nothing about whether the secret exists, and reporting it as
		// ErrSecretNotFound made every consumer that treats absence as
		// ordinary (the documented contract) fail open under an outage.
		var qbErr *dberrors.QBError
		if ok := dberrors.As(err, &qbErr); ok && qbErr.Code == dberrors.ErrNotFound {
			return nil, nil, ErrSecretNotFound
		}
		return nil, nil, &SecretsSentinelCauseError{Sentinel: ErrBackendUnavailable, Cause: err}
	}

	var versions secretVersions
	if err := json.Unmarshal(data, &versions); err != nil {
		return nil, nil, ErrDeserializationFailed
	}

	return &versions, data, nil
}

// saveVersions saves all versions of a secret to storage.
func (eb *EncryptedBackend) saveVersions(ctx context.Context, path string, versions *secretVersions) error {
	data, err := json.Marshal(versions)
	if err != nil {
		return ErrSerializationFailed
	}

	return eb.store.Put(ctx, secretKey(path), data)
}

// historyWriteAttempts bounds how often a history rewrite reloads and
// reapplies itself after another writer moved the record under it.
const historyWriteAttempts = 4

// historyGuardedKVStore is what arbitrates a path's history across instances:
// its creation is guarded (PutIfAbsent) and so are its rewrites
// (CompareAndSwap). A CAS-only store such as pkg/kvstore.Store creates with a
// plain Put, which can overwrite another instance's history.
type historyGuardedKVStore interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// publishVersions writes a rewritten history only while the store still holds
// the bytes it was read from (observedRaw; nil means the record was absent).
// eb.mu is per instance: another instance on the same store can prune, delete
// or write the history after this read, and an unconditional Put would then
// republish the stale history, restoring ciphertext a prune destroyed. A store
// with compare-and-swap arbitrates the rewrite; one with a guarded create
// arbitrates a first write. A store lacking either verb (including a CAS-only
// store, whose creation is a plain Put) has pruning and conditional writes
// refused, so no destroyed version can come back.
// It reports false when another writer moved the record: reload and reapply.
func (eb *EncryptedBackend) publishVersions(ctx context.Context, path string, versions *secretVersions, observedRaw []byte) (bool, error) {
	raw, err := json.Marshal(versions)
	if err != nil {
		return false, ErrSerializationFailed
	}
	if observedRaw == nil {
		if g, ok := eb.store.(interface {
			PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
		}); ok {
			return g.PutIfAbsent(ctx, secretKey(path), raw)
		}
	} else if g, ok := eb.store.(casKVStore); ok {
		return g.CompareAndSwap(ctx, secretKey(path), observedRaw, raw)
	}
	if err := eb.store.Put(ctx, secretKey(path), raw); err != nil {
		return false, err
	}
	return true, nil
}

// secretKey builds the storage key for a secret path.
func secretKey(path string) string {
	return secretsKeyPrefix + path
}

// GetKeyIdentifier returns the key identifier used for a secret.
// This is useful for key rotation to know which key encrypted a secret.
func (eb *EncryptedBackend) GetKeyIdentifier(ctx context.Context, path string) (string, error) {
	if path == "" {
		return "", ErrInvalidPath
	}

	eb.mu.RLock()
	defer eb.mu.RUnlock()

	versions, err := eb.loadVersions(ctx, path)
	if err != nil {
		return "", err
	}

	if len(versions.Versions) == 0 {
		return "", ErrSecretNotFound
	}

	// Return key identifier of latest version
	latest := versions.Versions[len(versions.Versions)-1]
	keyIdentifier := latest.KeyIdentifier

	// Handle legacy format
	if keyIdentifier == "" && latest.KeyID != "" {
		keyIdentifier = latest.KeyID
	}

	return keyIdentifier, nil
}

// GetKeyID returns the key ID used for a secret.
//
// Deprecated: Use GetKeyIdentifier instead.
func (eb *EncryptedBackend) GetKeyID(ctx context.Context, path string) (string, error) {
	return eb.GetKeyIdentifier(ctx, path)
}

// ReencryptWithKey re-encrypts a secret with a different key identifier.
// This creates a new version with the same data but different encryption.
func (eb *EncryptedBackend) ReencryptWithKey(ctx context.Context, path string, newKeyIdentifier string) error {
	if path == "" {
		return ErrInvalidPath
	}
	if newKeyIdentifier == "" {
		return ErrMissingKeyIdentifier
	}

	// Get current data
	data, metadata, err := eb.Get(ctx, path)
	if err != nil {
		return err
	}

	// Store with new key identifier (creates new version)
	return eb.StoreWithOptions(ctx, path, data, metadata, &StoreOptions{
		KeyIdentifier: newKeyIdentifier,
	})
}
