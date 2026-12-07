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

// Package kms provides key management services for QuicBaaS.
package kms

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strings"
	"sync"
	"time"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// ErrBackendNotReady indicates the backend is not ready for operations.
var ErrBackendNotReady = stderrors.New("backend not ready")

// XKMSBackend adapts the QuicBaaS xkms package to the kms.Backend interface.
// This allows the KMS Manager to use go-xkms for all cryptographic operations.
//
// All key operations are delegated to the go-xkms service which may use:
//   - Software backend (PKCS#8 files)
//   - TPM2 backend (hardware security)
//   - PKCS#11 backend (HSM/smart cards)
//   - Cloud KMS (AWS, Azure, GCP)
//   - HashiCorp Vault
type XKMSBackend struct {
	backendType config.BackendType
	logger      interfaces.Logger
	metadata    map[keyRef]*KeyMetadata // cached metadata
	mu          sync.RWMutex
}

// XKMSBackendConfig configures the XKMSBackend.
// symmetricKeyType is the KeyType every symmetric key is generated and
// addressed under. go-xkms's symmetric provider lists only "secret" keys as
// symmetric, with their stored Exportable flag, and skips a symmetric key of
// any other type, so go-xkms could neither list nor export it (#1768).
const symmetricKeyType = kctypes.KeyTypeSecret

// SymmetricKeyType is the KeyType every QuicBaaS symmetric KMS key is made
// under. Callers that build their own KeyAttributes for a symmetric key,
// such as the crypto engine, use it so their keys match the service's (#1794).
const SymmetricKeyType = symmetricKeyType

// symmetricKeyTypeSegment is symmetricKeyType as the type segment of a
// go-xkms kid ("backend:type:algo:keyname").
var symmetricKeyTypeSegment = strings.ToLower(symmetricKeyType.String())

// legacySymmetricKeyTypeSegment is the kid type segment symmetric keys were
// stored under before symmetricKeyType (#1768). Lookups fall back to it so
// keys and rotated versions made before the change stay reachable.
const legacySymmetricKeyTypeSegment = "encryption"

type XKMSBackendConfig struct {
	// BackendType is the type of go-xkms backend to use.
	// Use config.BackendType constants (e.g., config.BackendTypeSoftware).
	BackendType config.BackendType

	// Logger for operation logging.
	Logger interfaces.Logger
}

// NewXKMSBackend creates a new backend that wraps go-xkms.
// Requires xkms.Initialize() to be called first.
func NewXKMSBackend(cfg *XKMSBackendConfig) (*XKMSBackend, error) {
	if cfg == nil {
		return nil, ErrConfigNil
	}
	if !xkms.IsInitialized() {
		return nil, xkms.ErrNotInitialized
	}

	backendType := cfg.BackendType
	if backendType == "" {
		backendType = config.BackendTypeSoftware
	}

	return &XKMSBackend{
		backendType: backendType,
		logger:      cfg.Logger,
		metadata:    make(map[keyRef]*KeyMetadata),
	}, nil
}

// Type returns the backend type identifier.
func (kb *XKMSBackend) Type() config.BackendType {
	return kb.backendType
}

// IsAvailable checks if the backend is available for operations.
func (kb *XKMSBackend) IsAvailable(ctx context.Context) bool {
	return xkms.IsInitialized()
}

// SupportedAlgorithms returns the list of cryptographic algorithms supported by this backend.
// This queries the underlying go-xkms backend's Capabilities to determine what's supported.
func (kb *XKMSBackend) SupportedAlgorithms(ctx context.Context) []string {
	// Get capabilities from go-xkms
	caps, err := xkms.GetBackendCapabilities(string(kb.backendType))
	if err != nil {
		// If we can't get capabilities, use defaults based on backend type
		return kb.defaultAlgorithms()
	}

	var algorithms []string
	isHardware := caps.IsHardwareBacked()
	supportsSymmetric := caps.SupportsSymmetricEncryption()
	supportsSign := caps.SupportsSign()

	// If capabilities report no support for basic operations, use defaults
	// This handles cases where go-xkms doesn't recognize the backend type
	if !supportsSymmetric && !supportsSign {
		// A backend that reports attestation has stated what it does, and it is
		// neither signing nor encryption (AVR): it offers no algorithm to route
		// on. The defaults are only for a backend whose capabilities say nothing.
		if caps.Attestation {
			return []string{}
		}
		return kb.defaultAlgorithms()
	}

	// Add symmetric algorithms if supported
	if supportsSymmetric {
		algorithms = append(algorithms, AlgAES128GCM, AlgAES192GCM, AlgAES256GCM)
		// ChaCha20-Poly1305 and XChaCha20-Poly1305 are only available in software backend (not hardware-backed)
		if !isHardware {
			algorithms = append(algorithms, AlgChaCha20Poly1305, AlgXChaCha20Poly1305)
		}
	}

	// Add signing algorithms if supported
	if supportsSign {
		algorithms = append(algorithms,
			AlgRSA2048, AlgRSA3072, AlgRSA4096,
			AlgECDSAP256, AlgECDSAP384, AlgECDSAP521,
			AlgEd25519,
			AlgHMACSHA256, AlgHMACSHA384, AlgHMACSHA512,
		)
		// Ed448, X25519, X448 only available in software backend (not hardware-backed)
		if !isHardware {
			algorithms = append(algorithms, AlgEd448, AlgX25519, AlgX448)
		}
	}

	return algorithms
}

// defaultAlgorithms returns the default algorithms for this backend type.
// Used as a fallback when capabilities cannot be determined.
func (kb *XKMSBackend) defaultAlgorithms() []string {
	// Software backends support all algorithms
	if kb.backendType == config.BackendTypeSoftware {
		return []string{
			// Symmetric
			AlgAES128GCM, AlgAES192GCM, AlgAES256GCM,
			AlgChaCha20Poly1305, AlgXChaCha20Poly1305,
			// Asymmetric
			AlgRSA2048, AlgRSA3072, AlgRSA4096,
			AlgECDSAP256, AlgECDSAP384, AlgECDSAP521,
			AlgEd25519, AlgEd448,
			// Key Exchange
			AlgX25519, AlgX448,
			// HMAC
			AlgHMACSHA256, AlgHMACSHA384, AlgHMACSHA512,
		}
	}

	// Hardware backends support a subset of algorithms
	return []string{
		AlgAES128GCM, AlgAES192GCM, AlgAES256GCM,
		AlgRSA2048, AlgRSA3072, AlgRSA4096,
		AlgECDSAP256, AlgECDSAP384, AlgECDSAP521,
		AlgEd25519,
		AlgHMACSHA256, AlgHMACSHA384, AlgHMACSHA512,
	}
}

// CreateKey creates a new cryptographic key.
func (kb *XKMSBackend) CreateKey(ctx context.Context, attrs *kctypes.KeyAttributes) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	if attrs == nil {
		return nil, ErrKeyAttributesNil
	}

	if attrs.CN == "" {
		return nil, ErrKeyCNEmpty
	}

	// Ensure StoreType matches backend
	if attrs.StoreType == "" {
		attrs.StoreType = kctypes.StoreType(string(kb.backendType))
	}

	// Determine if symmetric or asymmetric based on attrs
	isSymmetric := attrs.SymmetricAlgorithm != ""

	// The key is the caller's name in CN. Its tenant is attrs.TenantID when
	// set, else the tenant bound to ctx; the two must agree.
	ctx, tenantID, err := attrsTenant(ctx, attrs)
	if err != nil {
		return nil, err
	}
	if err := validateKeyName(attrs.CN); err != nil {
		return nil, err
	}
	name := attrs.CN
	ref := keyRef{tenantID: tenantID, name: name}
	attrs.TenantID = tenantID
	xattrs := *attrs

	// Generate key using go-xkms
	if isSymmetric {
		if kb.legacySymmetricKeyExists(ctx, tenantID, name, kb.attrsToAlgorithmString(attrs)) {
			return nil, api.NewAlreadyExistsError("XKMSBackend.CreateKey", "key", name)
		}
		// Generate symmetric key under the type every lookup here addresses,
		// named by the go-xkms form of the key ID.
		attrs.KeyType = symmetricKeyType
		xattrs.KeyType = symmetricKeyType
		_, err := xkms.GenerateSymmetricKey(ctx, string(kb.backendType), &xattrs)
		if err != nil {
			return nil, api.NewSymmetricKeyGenerationError("XKMSBackend.CreateKey", err)
		}
	} else {
		// Generate asymmetric key
		_, err := xkms.GenerateKeyWithBackend(ctx, string(kb.backendType), &xattrs)
		if err != nil {
			return nil, api.NewAsymmetricKeyGenerationError("XKMSBackend.CreateKey", err)
		}
	}

	// Build metadata
	now := time.Now()
	algorithm := kb.attrsToAlgorithmString(attrs)
	meta := &KeyMetadata{
		KeyID:      name,
		Name:       name,
		TenantID:   tenantID,
		Algorithm:  algorithm,
		State:      KeyStateEnabled,
		Version:    1,
		Exportable: attrs.Exportable,
		Created:    now,
		Updated:    now,
	}

	// Cache metadata
	kb.mu.Lock()
	kb.metadata[ref] = meta
	kb.mu.Unlock()

	return meta, nil
}

// ImportKey imports external key material.
func (kb *XKMSBackend) ImportKey(ctx context.Context, keyID string, material []byte, algorithm string, options map[string]interface{}) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	if keyID == "" {
		return nil, ErrKeyIDEmpty
	}

	if len(material) == 0 {
		return nil, ErrKeyMaterialEmpty
	}

	if err := validateKeyName(keyID); err != nil {
		return nil, err
	}
	tenantID := keyTenant(ctx)

	// Build key attributes for the imported key: the caller's name with the
	// caller's tenant. go-xkms records Exportable from these attributes at
	// import and enforces it on export, so the flag has to reach it here;
	// the metadata below only mirrors it (#1779).
	attrs := kb.xkmsKeyAttributes(tenantID, keyID, algorithm)
	attrs.Exportable = options["exportable"] == true

	// Symmetric and asymmetric import are ONE operation. The algorithm rides on
	// attrs, and go-xkms interprets the material accordingly: raw bytes for a
	// symmetric key, PKCS#8 DER for an asymmetric one, which the backend parses
	// and checks against attrs before storing.
	//
	// Asymmetric material was refused here, under a comment claiming the parsing
	// would have to be written. It was already written one layer down, so the
	// refusal withheld a capability we owned — and the CLI's asymmetric import
	// path terminated against it.
	kind := "symmetric"
	if !kb.isSymmetricAlgorithm(algorithm) {
		kind = "asymmetric"
	}

	if kind == "symmetric" && kb.legacySymmetricKeyExists(ctx, tenantID, keyID, algorithm) {
		return nil, api.NewAlreadyExistsError("XKMSBackend.ImportKey", "key", keyID)
	}

	if err := xkms.ImportKeyMaterial(ctx, string(kb.backendType), attrs, material); err != nil {
		return nil, api.NewKeyImportError("XKMSBackend.ImportKey", kind, err)
	}

	// Build metadata
	now := time.Now()
	meta := &KeyMetadata{
		KeyID:      keyID,
		Name:       keyID,
		TenantID:   tenantID,
		Algorithm:  algorithm,
		State:      KeyStateEnabled,
		Version:    1,
		Exportable: attrs.Exportable,
		Created:    now,
		Updated:    now,
	}

	// Extract options if provided
	if desc, ok := options["description"].(string); ok {
		meta.Description = desc
	}

	// Cache metadata
	kb.mu.Lock()
	kb.metadata[keyRef{tenantID: tenantID, name: keyID}] = meta
	kb.mu.Unlock()

	return meta, nil
}

// GetKeyMetadata retrieves metadata for a key.
func (kb *XKMSBackend) GetKeyMetadata(ctx context.Context, keyID string) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	if err := validateKeyName(keyID); err != nil {
		return nil, err
	}
	tenantID := keyTenant(ctx)
	cn := keyID
	ref := keyRef{tenantID: tenantID, name: keyID}

	// Check cache first. The entry is copied under the lock: RotateKey,
	// DisableKey and EnableKey update the cached record in place, and a
	// caller gets a snapshot.
	kb.mu.RLock()
	if cached, ok := kb.metadata[ref]; ok {
		snapshot := *cached
		kb.mu.RUnlock()
		meta := &snapshot
		return meta, nil
	}
	kb.mu.RUnlock()

	// Try to verify key exists in xkms using multiple lookup strategies
	// Since we don't know the algorithm, try common signing key formats first
	var foundAlgorithm string

	// A tenant key is never reachable by kid: it is found by its CN and
	// TenantID in the backend's key list below.
	if tenantID == "" {
		foundAlgorithm = kb.probeKIDAlgorithm(ctx, cn)
	}

	// Not under a probed format: find the key by name in the backend's key
	// list, which carries its algorithm. A name-only Signer or
	// GetSymmetricKey lookup is never answered by the software backend, so
	// it reported such keys missing (#2125).
	if foundAlgorithm == "" {
		attrs, err := kb.findKeyAttributesByName(ctx, tenantID, cn)
		if err != nil {
			return nil, err
		}
		foundAlgorithm = kb.attrsToAlgorithmString(attrs)
	}

	// A rotated key's versions live under the tenant as "<id>_v<n>". Without
	// the probe a key read after a restart would sign with its base material.
	version := 1
	if !kb.isSymmetricAlgorithm(foundAlgorithm) {
		version = kb.recoverXKMSKeyVersion(ctx, tenantID, keyID)
	}

	// Key exists but we don't have metadata - create minimal metadata
	fresh := KeyMetadata{
		KeyID:     keyID,
		Name:      keyID,
		TenantID:  tenantID,
		Algorithm: foundAlgorithm,
		State:     KeyStateEnabled,
		Version:   version,
		Created:   time.Now(),
		Updated:   time.Now(),
	}

	kb.mu.Lock()
	if cached, ok := kb.metadata[ref]; ok {
		// Another caller cached the key meanwhile; its record wins.
		fresh = *cached
	} else {
		stored := fresh
		kb.metadata[ref] = &stored
	}
	kb.mu.Unlock()

	return &fresh, nil
}

// recoverXKMSKeyVersion returns the current version of an asymmetric key
// whose metadata is not cached: RotateKey creates each new version as the
// "<id>_v<n>" key under the same tenant, so the current version is the last
// one go-xkms lists for tenantID.
func (kb *XKMSBackend) recoverXKMSKeyVersion(ctx context.Context, tenantID, keyID string) int {
	version := 1
	for n := 2; ; n++ {
		if _, err := kb.findKeyAttributesByName(ctx, tenantID, kb.buildVersionedKeyID(keyID, n)); err != nil {
			return version
		}
		version = n
	}
}

// probeKIDAlgorithm finds a platform key's algorithm by trying the common
// go-xkms kid formats, signing first. It returns "" when none answers.
func (kb *XKMSBackend) probeKIDAlgorithm(ctx context.Context, name string) string {
	// Try signing key formats: RSA, ECDSA (P-256, P-384, P-521), Ed25519
	signingFormats := []struct {
		algo   string
		format string
	}{
		{"RSA-4096", "rsa"},
		{"RSA-2048", "rsa"},
		{"ECDSA-P256", "ecdsa-p256"},
		{"ECDSA-P384", "ecdsa-p384"},
		{"ECDSA-P521", "ecdsa-p521"},
		{"ED25519", "ed25519"},
	}
	for _, sf := range signingFormats {
		kid := fmt.Sprintf("%s:signing:%s:%s", kb.backendType, sf.format, name)
		if _, err := xkms.SignerByID(ctx, kid); err == nil {
			return sf.algo
		}
	}

	// Not a signing key: try symmetric key formats
	symmetricFormats := []struct {
		algo   string
		format string
	}{
		{"AES-256-GCM", "aes256-gcm"},
		{"AES-128-GCM", "aes128-gcm"},
		{"CHACHA20-POLY1305", "chacha20-poly1305"},
	}
	for _, sf := range symmetricFormats {
		for _, segment := range []string{symmetricKeyTypeSegment, legacySymmetricKeyTypeSegment} {
			kid := fmt.Sprintf("%s:%s:%s:%s", kb.backendType, segment, sf.format, name)
			if _, err := xkms.GetSymmetricKey(ctx, kid); err == nil {
				return sf.algo
			}
		}
	}
	return ""
}

// findKeyAttributesByName returns the attributes of the key go-xkms holds
// on this backend under the CN name, or ErrKeyNotFound.
func (kb *XKMSBackend) findKeyAttributesByName(ctx context.Context, tenantID, cn string) (*kctypes.KeyAttributes, error) {
	keys, err := xkms.ListKeys(ctx, string(kb.backendType))
	if err != nil {
		return nil, ErrKeyNotFound
	}
	for _, attrs := range keys {
		if attrs != nil && attrs.TenantID == tenantID && attrs.CN == cn {
			return attrs, nil
		}
	}
	return nil, ErrKeyNotFound
}

// ListKeys lists keys matching the prefix.
func (kb *XKMSBackend) ListKeys(ctx context.Context, prefix string, limit int) ([]*KeyMetadata, string, error) {
	if !kb.IsAvailable(ctx) {
		return nil, "", ErrBackendNotReady
	}

	// A caller lists only its own tenant's keys, or only platform keys when
	// it acts for no tenant; the prefix then filters the bare names.
	tenantID := keyTenant(ctx)

	// Track seen keys to avoid duplicates
	seen := make(map[keyRef]bool)
	var result []*KeyMetadata

	// Get keys from go-xkms
	keys, err := xkms.ListKeys(ctx, string(kb.backendType))
	if err != nil {
		// Log but don't fail - we'll try the cache
		kb.logger.WithField("error", err.Error()).Warn("failed to list keys from xkms, using cache")
	}

	// Add keys from xkms
	for _, attrs := range keys {
		if attrs == nil {
			continue
		}
		if attrs.TenantID != tenantID {
			continue
		}
		keyID := attrs.CN
		// Filter by prefix
		if prefix != "" && !strings.HasPrefix(keyID, prefix) {
			continue
		}
		ref := keyRef{tenantID: tenantID, name: keyID}

		// Check cache for metadata
		kb.mu.RLock()
		meta, ok := kb.metadata[ref]
		kb.mu.RUnlock()

		if !ok {
			// Create minimal metadata
			meta = &KeyMetadata{
				KeyID:    keyID,
				Name:     keyID,
				TenantID: tenantID,
				State:    KeyStateEnabled,
				Version:  1,
			}
		}

		result = append(result, meta)
		seen[ref] = true

		// Apply limit
		if limit > 0 && len(result) >= limit {
			return result, "", nil
		}
	}

	// Also add keys from in-memory cache that weren't in xkms list
	// This handles cases where xkms.ListKeys doesn't return all keys
	kb.mu.RLock()
	for ref, meta := range kb.metadata {
		if seen[ref] || ref.tenantID != tenantID {
			continue
		}
		// Filter by prefix
		if prefix != "" && !strings.HasPrefix(ref.name, prefix) {
			continue
		}
		result = append(result, meta)
		// Apply limit
		if limit > 0 && len(result) >= limit {
			kb.mu.RUnlock()
			return result, "", nil
		}
	}
	kb.mu.RUnlock()

	// No pagination cursor for now
	return result, "", nil
}

// RotateKey rotates a key to a new version, creating versioned keys
// ("<id>_v<n>") while preserving old versions for decryption. This predates
// go-xkms's own key versions (its RotateKey now keeps earlier versions too,
// as "<id>--v<n>" with a version record); the two schemes are independent.
func (kb *XKMSBackend) RotateKey(ctx context.Context, keyID string) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	// The versioned key keeps the caller's tenant.
	tenantID := keyTenant(ctx)
	ref := keyRef{tenantID: tenantID, name: keyID}

	// Get key metadata to retrieve the algorithm. The entry is copied under
	// the lock, since the cached record is updated in place.
	kb.mu.RLock()
	cached, exists := kb.metadata[ref]
	var current KeyMetadata
	if exists {
		current = *cached
	}
	kb.mu.RUnlock()

	if !exists {
		return nil, ErrKeyNotFound
	}
	meta := &current

	// Calculate new version
	oldVersion := meta.Version
	newVersion := oldVersion + 1

	// Build attributes for the new versioned key
	versionedKeyID := kb.buildVersionedKeyID(keyID, newVersion)
	attrs := kb.xkmsKeyAttributes(tenantID, versionedKeyID, meta.Algorithm)

	// Generate new key with versioned ID
	// This backend's own version scheme (see the method comment).
	if kb.isSymmetricAlgorithm(meta.Algorithm) {
		_, err := xkms.GenerateSymmetricKey(ctx, string(kb.backendType), attrs)
		if err != nil {
			return nil, api.NewKeyVersionGenerationError("XKMSBackend.RotateKey", err)
		}
	} else {
		_, err := xkms.GenerateKeyWithBackend(ctx, string(kb.backendType), attrs)
		if err != nil {
			return nil, api.NewKeyVersionGenerationError("XKMSBackend.RotateKey", err)
		}
	}

	// Update cached metadata
	kb.mu.Lock()
	defer kb.mu.Unlock()

	now := time.Now()
	// Re-fetch metadata in case it was updated between RUnlock and Lock
	stored, exists := kb.metadata[ref]
	if !exists {
		stored = &KeyMetadata{
			KeyID:    keyID,
			Name:     keyID,
			TenantID: tenantID,
			State:    KeyStateEnabled,
			Version:  1,
			Created:  now,
		}
	}

	stored.Version = newVersion
	stored.Updated = now

	kb.metadata[ref] = stored

	// The caller gets a snapshot; the cached record stays behind the lock.
	result := *stored
	return &result, nil
}

// buildVersionedKeyID creates a versioned key identifier.
// Format: "keyID_vN" where N is the version number.
// Note: We use "_" as separator because go-xkms validation only allows
// alphanumeric characters plus - and _ in key names.
func (kb *XKMSBackend) buildVersionedKeyID(keyID string, version int) string {
	return fmt.Sprintf("%s_v%d", keyID, version)
}

// deleteXKMSKeyVersions deletes the rotated versions of keyID (2, 3, ...)
// that RotateKey made under tenantID, highest first. Every version is found
// before any is deleted, and a failure returns before the caller deletes the
// base key, so a retry finds the remaining versions. Without this, a key
// recreated under the same name would resume the deleted key's versions on
// its next cold metadata read.
func (kb *XKMSBackend) deleteXKMSKeyVersions(ctx context.Context, tenantID, keyID, algorithm string) error {
	last := 1
	for n := 2; ; n++ {
		if _, err := kb.findKeyAttributesByName(ctx, tenantID, kb.buildVersionedKeyID(keyID, n)); err != nil {
			break
		}
		last = n
	}
	for n := last; n >= 2; n-- {
		attrs := kb.xkmsKeyAttributes(tenantID, kb.buildVersionedKeyID(keyID, n), algorithm)
		if err := kb.deleteWithLegacyFallback(ctx, attrs); err != nil && !isKeyNotFound(err) {
			return api.NewKeyDeletionError("XKMSBackend.DeleteKey", err)
		}
	}
	return nil
}

// DisableKey temporarily disables a key.
func (kb *XKMSBackend) DisableKey(ctx context.Context, keyID string) error {
	if !kb.IsAvailable(ctx) {
		return ErrBackendNotReady
	}

	// Update cached metadata - go-xkms doesn't have native disable
	kb.mu.Lock()
	defer kb.mu.Unlock()

	meta, ok := kb.metadata[keyRef{tenantID: keyTenant(ctx), name: keyID}]
	if !ok {
		return ErrKeyNotFound
	}

	meta.State = KeyStateDisabled
	meta.Updated = time.Now()

	return nil
}

// EnableKey enables a disabled key.
func (kb *XKMSBackend) EnableKey(ctx context.Context, keyID string) error {
	if !kb.IsAvailable(ctx) {
		return ErrBackendNotReady
	}

	// Update cached metadata - go-xkms doesn't have native enable
	kb.mu.Lock()
	defer kb.mu.Unlock()

	meta, ok := kb.metadata[keyRef{tenantID: keyTenant(ctx), name: keyID}]
	if !ok {
		return ErrKeyNotFound
	}

	meta.State = KeyStateEnabled
	meta.Updated = time.Now()

	return nil
}

// DeleteKey deletes a key.
func (kb *XKMSBackend) DeleteKey(ctx context.Context, keyID string) error {
	if !kb.IsAvailable(ctx) {
		return ErrBackendNotReady
	}

	tenantID := keyTenant(ctx)
	ref := keyRef{tenantID: tenantID, name: keyID}

	// First check if key exists in our metadata cache
	kb.mu.RLock()
	meta, exists := kb.metadata[ref]
	kb.mu.RUnlock()

	if !exists {
		// Key not in cache - try to see if it exists via xkms
		// by attempting to get metadata (which tries to access the key)
		var err error
		meta, err = kb.GetKeyMetadata(ctx, keyID)
		if err != nil {
			return ErrKeyNotFound
		}
	}

	// Build key attributes for deletion
	// Use DeleteKey(attrs) instead of DeleteKeyByID(kid) to avoid
	// key ID format validation issues with algorithms like ChaCha20-Poly1305
	var attrs *kctypes.KeyAttributes
	if meta != nil && meta.Algorithm != "" {
		attrs = kb.xkmsKeyAttributes(tenantID, keyID, meta.Algorithm)
	} else {
		// Default to AES-256-GCM if we don't have algorithm info
		attrs = kb.xkmsKeyAttributes(tenantID, keyID, AlgAES256GCM)
	}

	// The rotated versions go first: a key recreated under this name must never resume them.
	if meta != nil && meta.Algorithm != "" {
		if err := kb.deleteXKMSKeyVersions(ctx, tenantID, keyID, meta.Algorithm); err != nil {
			return err
		}
	}

	// Delete from go-xkms using attributes
	if err := kb.deleteWithLegacyFallback(ctx, attrs); err != nil {
		if stderrors.Is(err, xkms.ErrKeyNotFound) {
			return ErrKeyNotFound
		}
		// Try with default format as fallback
		defaultAttrs := kb.xkmsKeyAttributes(tenantID, keyID, AlgAES256GCM)
		if err2 := kb.deleteWithLegacyFallback(ctx, defaultAttrs); err2 != nil {
			if stderrors.Is(err2, xkms.ErrKeyNotFound) {
				return ErrKeyNotFound
			}
			return api.NewKeyDeletionError("XKMSBackend.DeleteKey", err)
		}
	}

	// Remove from cache
	kb.mu.Lock()
	delete(kb.metadata, ref)
	kb.mu.Unlock()

	return nil
}

// xkmsVersionSigner returns the signer of one version of keyID under
// tenantID: version 1 is the base key, a later version the "<id>_v<n>" key
// RotateKey created. A version that is absent is ErrKeyNotFound.
func (kb *XKMSBackend) xkmsVersionSigner(ctx context.Context, tenantID, keyID string, version int, algorithm string) (crypto.Signer, error) {
	name := keyID
	if version > 1 {
		name = kb.buildVersionedKeyID(keyID, version)
	}
	signer, err := kb.signerFor(ctx, tenantID, name, algorithm)
	if err != nil {
		if isKeyNotFound(err) {
			return nil, ErrKeyNotFound
		}
		return nil, err
	}
	return signer, nil
}

// formatKeyID returns the key ID as stored.
// Keys are stored using attrs.CN during generation, so we should use the same ID for lookup.
func (kb *XKMSBackend) formatKeyID(keyID string) string {
	// Use keyID directly - it matches the attrs.CN used during key generation.
	// Do NOT add any prefixes as that would cause key lookup to fail.
	return keyID
}

// buildFullKeyID constructs the full key ID format expected by go-xkms for crypto operations.
// Format: "backend:type:algo:keyname" (e.g., "software:secret:aes256-gcm:my-key").
func (kb *XKMSBackend) buildFullKeyID(keyID string, algorithm string) string {
	// Map algorithm to go-xkms format
	algoFormat := kb.algorithmToKeyIDFormat(algorithm)
	return fmt.Sprintf("%s:%s:%s:%s", kb.backendType, symmetricKeyTypeSegment, algoFormat, keyID)
}

// resolveSymmetricKID returns the go-xkms kid a symmetric key is stored
// under. It prefers the current secret-typed kid and falls back to the legacy
// encryption-typed kid (legacySymmetricKeyTypeSegment) so keys and rotated
// versions made before #1768 stay usable. When neither exists it returns the
// secret-typed kid, so the caller's error names the current form.
func (kb *XKMSBackend) resolveSymmetricKID(ctx context.Context, keyID, algorithm string) string {
	kid := kb.buildFullKeyID(keyID, algorithm)
	if _, err := xkms.GetSymmetricKey(ctx, kid); err == nil {
		return kid
	}
	legacyKID := fmt.Sprintf("%s:%s:%s:%s", kb.backendType, legacySymmetricKeyTypeSegment, kb.algorithmToKeyIDFormat(algorithm), keyID)
	if _, err := xkms.GetSymmetricKey(ctx, legacyKID); err == nil {
		return legacyKID
	}
	return kid
}

// legacySymmetricKeyExists reports whether a symmetric key named keyID is
// stored under the pre-#1768 encryption-typed kid. go-xkms checks existence
// only at the secret-typed kid a new key is generated or imported under, so
// without this check a new key would shadow the legacy key of the same name
// and old ciphertext would stop decrypting.
func (kb *XKMSBackend) legacySymmetricKeyExists(ctx context.Context, tenantID, keyID, algorithm string) bool {
	if tenantID != "" {
		attrs := kb.xkmsKeyAttributes(tenantID, keyID, algorithm)
		attrs.KeyType = kctypes.KeyTypeEncryption
		_, err := xkms.SymmetricKeyByAttributes(ctx, attrs)
		return err == nil
	}
	legacyKID := fmt.Sprintf("%s:%s:%s:%s", kb.backendType, legacySymmetricKeyTypeSegment, kb.algorithmToKeyIDFormat(algorithm), keyID)
	_, err := xkms.GetSymmetricKey(ctx, legacyKID)
	return err == nil
}

// deleteWithLegacyFallback deletes the key attrs names. When a symmetric key
// is not found under symmetricKeyType it retries once under the legacy
// KeyTypeEncryption, so a key made before #1768 can still be deleted.
func (kb *XKMSBackend) deleteWithLegacyFallback(ctx context.Context, attrs *kctypes.KeyAttributes) error {
	err := xkms.DeleteKey(ctx, attrs)
	if err == nil || !isKeyNotFound(err) || attrs.KeyType != symmetricKeyType {
		return err
	}
	legacyAttrs := *attrs
	legacyAttrs.KeyType = kctypes.KeyTypeEncryption
	return xkms.DeleteKey(ctx, &legacyAttrs)
}

// isKeyNotFound reports whether err is a key-not-found error from this
// package's xkms layer or from the go-xkms SDK backend beneath it. The SDK's
// delete wraps its not-found in an *xkms.ErrKeyOperation that does not unwrap
// to a sentinel, so its message is matched as well.
func isKeyNotFound(err error) bool {
	return stderrors.Is(err, xkms.ErrKeyNotFound) || stderrors.Is(err, kctypes.ErrKeyNotFound) ||
		strings.Contains(err.Error(), "key not found")
}

// buildSigningKeyID constructs the full key ID format for signing operations.
// Format: "backend:signing:algo:keyname" (e.g., "software:signing:rsa:my-key").
func (kb *XKMSBackend) buildSigningKeyID(keyID string, algorithm string) string {
	// Map algorithm to go-xkms signing format
	algoFormat := kb.signingAlgorithmToKeyIDFormat(algorithm)
	return fmt.Sprintf("%s:signing:%s:%s", kb.backendType, algoFormat, keyID)
}

// signingAlgorithmToKeyIDFormat converts signing algorithm strings to go-xkms key ID format.
// Preserves ECDSA curve information (e.g., "ecdsa-p256") so the signer can determine the curve.
func (kb *XKMSBackend) signingAlgorithmToKeyIDFormat(algorithm string) string {
	alg := strings.ToUpper(algorithm)
	switch {
	case strings.Contains(alg, "RSA"):
		return "rsa"
	case strings.Contains(alg, "P-521") || strings.Contains(alg, "P521"):
		return "ecdsa-p521"
	case strings.Contains(alg, "P-384") || strings.Contains(alg, "P384"):
		return "ecdsa-p384"
	case strings.Contains(alg, "P-256") || strings.Contains(alg, "P256"):
		return "ecdsa-p256"
	case strings.Contains(alg, "ECDSA") || strings.Contains(alg, "EC"):
		// Default ECDSA to P-256 if no specific curve mentioned
		return "ecdsa-p256"
	case strings.Contains(alg, "ED25519"):
		return "ed25519"
	default:
		// Default to RSA for unknown signing algorithms
		return "rsa"
	}
}

// algorithmToKeyIDFormat converts our algorithm string to go-xkms key ID format.
func (kb *XKMSBackend) algorithmToKeyIDFormat(algorithm string) string {
	switch strings.ToUpper(algorithm) {
	case "AES-128-GCM", "AES128-GCM", "AES128GCM":
		return "aes128-gcm"
	case "AES-192-GCM", "AES192-GCM", "AES192GCM":
		return "aes192-gcm"
	case "AES-256-GCM", "AES256-GCM", "AES256GCM":
		return "aes256-gcm"
	case "CHACHA20-POLY1305", "CHACHA20POLY1305":
		return "chacha20-poly1305"
	case "XCHACHA20-POLY1305", "XCHACHA20POLY1305":
		return "xchacha20-poly1305"
	default:
		// Default to AES-256-GCM
		return "aes256-gcm"
	}
}

// keyVersionMetadataKey is the metadata key used to store key version in encrypted data.
const keyVersionMetadataKey = "kv" // "kv" = key version

// Encrypt encrypts plaintext using the specified key.
// The current key version is stored in the encrypted data's metadata to ensure
// decryption uses the correct key version after key rotation.
func (kb *XKMSBackend) Encrypt(ctx context.Context, keyID string, plaintext, aad []byte) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	// Get key metadata to determine algorithm and current version
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Encrypt", err)
	}

	// Determine which key to use based on version
	// Version 1 uses the base key (backward compatible)
	// Version 2+ uses versioned keys (keyID:v2, keyID:v3, etc.)
	var actualKeyID string
	if meta.Version == 1 {
		actualKeyID = keyID
	} else {
		actualKeyID = kb.buildVersionedKeyID(keyID, meta.Version)
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname"
	// A tenant key is addressed by its attributes, a platform key by kid.
	opts := &kctypes.EncryptOptions{
		AdditionalData: aad,
	}

	var encrypted *kctypes.EncryptedData
	if tenantID := keyTenant(ctx); tenantID != "" {
		encrypted, err = xkms.EncryptWithAttributes(ctx, kb.resolveSymmetricAttrs(ctx, tenantID, actualKeyID, meta.Algorithm), plaintext, opts)
	} else {
		encrypted, err = xkms.Encrypt(ctx, kb.resolveSymmetricKID(ctx, actualKeyID, meta.Algorithm), plaintext, opts)
	}
	if err != nil {
		return nil, api.NewEncryptionOperationError("XKMSBackend.Encrypt", err)
	}

	// Store key version in metadata for decryption after rotation
	if encrypted.Metadata == nil {
		encrypted.Metadata = make(map[string][]byte)
	}
	encrypted.Metadata[keyVersionMetadataKey] = []byte(fmt.Sprintf("%d", meta.Version))

	// Serialize encrypted data for storage
	return kb.serializeEncryptedData(encrypted)
}

// Decrypt decrypts ciphertext using the specified key.
// The key version is read from the encrypted data's metadata to ensure
// the correct key version is used after key rotation.
func (kb *XKMSBackend) Decrypt(ctx context.Context, keyID string, ciphertext, aad []byte) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	// Deserialize encrypted data
	encrypted, err := kb.deserializeEncryptedData(ciphertext)
	if err != nil {
		return nil, api.NewCiphertextDeserializationError("XKMSBackend.Decrypt", err)
	}

	// Get key metadata to determine algorithm
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Decrypt", err)
	}

	// Read key version from encrypted data metadata
	// If not present (legacy data), assume version 1
	version := 1
	if encrypted.Metadata != nil {
		if versionBytes, ok := encrypted.Metadata[keyVersionMetadataKey]; ok {
			if _, err := fmt.Sscanf(string(versionBytes), "%d", &version); err != nil {
				// If we can't parse the version, fall back to version 1
				version = 1
			}
		}
	}

	// Determine which key to use based on version
	// Version 1 uses the base key (backward compatible)
	// Version 2+ uses versioned keys (keyID:v2, keyID:v3, etc.)
	var actualKeyID string
	if version == 1 {
		actualKeyID = keyID
	} else {
		actualKeyID = kb.buildVersionedKeyID(keyID, version)
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname"
	// A tenant key is addressed by its attributes, a platform key by kid.
	opts := &kctypes.DecryptOptions{
		AdditionalData: aad,
	}

	var plaintext []byte
	if tenantID := keyTenant(ctx); tenantID != "" {
		plaintext, err = xkms.DecryptWithAttributes(ctx, kb.resolveSymmetricAttrs(ctx, tenantID, actualKeyID, meta.Algorithm), encrypted, opts)
	} else {
		plaintext, err = xkms.Decrypt(ctx, kb.resolveSymmetricKID(ctx, actualKeyID, meta.Algorithm), encrypted, opts)
	}
	if err != nil {
		return nil, api.NewDecryptionOperationError("XKMSBackend.Decrypt", err)
	}

	return plaintext, nil
}

// Sign creates a digital signature.
// The digest parameter is expected to be a pre-hashed value.
func (kb *XKMSBackend) Sign(ctx context.Context, keyID string, digest []byte, algorithm string) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	// Get key metadata to determine the signing algorithm
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Sign", err)
	}

	// Build the full key ID with backend and algorithm info for go-xkms
	// Format: "backend:signing:algo:keyname"
	// Get the signer directly from go-xkms
	// This avoids the xkms.Sign() helper which always hashes the input,
	// causing double-hashing when digest is already a hash (e.g., from x509.CreateCertificate)
	signer, err := kb.signerFor(ctx, keyTenant(ctx), keyID, meta.Algorithm)
	if err != nil {
		return nil, api.NewSignerRetrievalError("XKMSBackend.Sign", err)
	}

	// Map algorithm to hash for SignerOpts
	hash := kb.algorithmToHash(algorithm)

	// Ed25519 signs the message itself, and crypto/ed25519 REFUSES any
	// SignerOpts whose hash is not crypto.Hash(0). The key decides this, not
	// the caller's requested digest algorithm — which is why it is read from
	// the key's own metadata rather than from the algorithm argument.
	if kb.isEd25519Algorithm(meta.Algorithm) {
		hash = crypto.Hash(0)
	}

	// Pass the pre-hashed digest directly to the signer.
	// The signer.Sign() interface expects a digest (pre-hashed data), not raw data.
	sig, err := signer.Sign(rand.Reader, digest, hash)
	if err != nil {
		return nil, api.NewSigningOperationError("XKMSBackend.Sign", err)
	}

	return sig, nil
}

// pssBackendSupported reports whether a backend type is verified to honor
// both the RSA-PSS padding and the requested salt length. Only the software
// backend is. PKCS#11 stays refused until a signature-verifying PKCS#11 test
// exists. Other backends at the pinned go-xkms drop the padding (TPM2, GCP
// KMS) or the salt length (AWS KMS, Azure Key Vault, Vault), or are not
// verified, so they are refused rather than returning a signature the caller
// did not ask for. Widening this list waits for a go-xkms change plus a
// per-backend verification test.
func pssBackendSupported(bt config.BackendType) bool {
	switch bt {
	case config.BackendTypeSoftware:
		return true
	default:
		return false
	}
}

// pssSaltLengthAuto is the wire salt length that lets the signer choose; it
// matches service.PSSSaltLengthAuto (pkg/kms does not import pkg/service).
const pssSaltLengthAuto = -1

// pssSaltLengthOption maps a wire salt length to the rsa.PSSOptions value:
// 0 is rsa.PSSSaltLengthEqualsHash, pssSaltLengthAuto is
// rsa.PSSSaltLengthAuto, a positive value is kept and any other negative
// value is refused with ErrPSSSaltLength.
func pssSaltLengthOption(saltLength int) (int, error) {
	switch {
	case saltLength == 0:
		return rsa.PSSSaltLengthEqualsHash, nil
	case saltLength == pssSaltLengthAuto:
		return rsa.PSSSaltLengthAuto, nil
	case saltLength > 0:
		return saltLength, nil
	default:
		return 0, fmt.Errorf("%w: %d", ErrPSSSaltLength, saltLength)
	}
}

// checkPSSHash accepts only the hashes RSA-PSS signing supports: SHA-256,
// SHA-384 and SHA-512. Any other value, including crypto.Hash(0) and values
// out of range, is refused with ErrPSSHash before hash.Size can panic.
func checkPSSHash(hash crypto.Hash) error {
	switch hash {
	case crypto.SHA256, crypto.SHA384, crypto.SHA512:
		return nil
	default:
		return fmt.Errorf("%w: hash %d", ErrPSSHash, uint(hash))
	}
}

// SignPSS signs a pre-hashed digest with an RSA key using RSA-PSS padding.
// A saltLength of 0 means the salt length equals the hash length, -1 lets the
// signer choose (rsa.PSSSaltLengthAuto) and any other negative value is
// refused with ErrPSSSaltLength. Non-RSA keys, and backends
// pssBackendSupported does not list, are refused with ErrPSSNotSupported.
// It signs with the key's current version (the base key until RotateKey adds
// a version) and returns that version.
func (kb *XKMSBackend) SignPSS(ctx context.Context, keyID string, digest []byte, hash crypto.Hash, saltLength int) ([]byte, int, error) {
	// hash.Size panics for a hash this binary does not know, so the hash is
	// checked before anything reads it.
	if err := checkPSSHash(hash); err != nil {
		return nil, 0, err
	}
	salt, err := pssSaltLengthOption(saltLength)
	if err != nil {
		return nil, 0, err
	}

	if !kb.IsAvailable(ctx) {
		return nil, 0, ErrBackendNotReady
	}

	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, 0, api.NewKeyMetadataRetrievalError("XKMSBackend.SignPSS", err)
	}
	// PSS is an RSA scheme: refuse any other key before a signer is looked
	// up, since an unknown algorithm would otherwise resolve to the RSA
	// signing identity of the same name.
	if kb.isSymmetricAlgorithm(meta.Algorithm) || !strings.HasPrefix(strings.ToUpper(meta.Algorithm), "RSA") {
		return nil, 0, fmt.Errorf("%w: key algorithm %s", ErrPSSNotSupported, meta.Algorithm)
	}

	// Sign with the key's current version, so a rotated key keeps signing
	// and its retired versions can be disabled.
	version := meta.Version
	if version < 1 {
		version = 1
	}
	// The backend check follows key resolution so that a missing key is
	// reported as missing on every backend. Nothing is signed on such a
	// backend, so resolving the key's metadata is enough there.
	if !pssBackendSupported(kb.backendType) {
		return nil, 0, fmt.Errorf("%w: backend %s", ErrPSSNotSupported, kb.backendType)
	}

	// The signer is the tenant's key of this version: another tenant's key of
	// the same name is never found.
	signer, err := kb.xkmsVersionSigner(ctx, keyTenant(ctx), keyID, version, meta.Algorithm)
	if err != nil {
		return nil, 0, err
	}

	pub, ok := signer.Public().(*rsa.PublicKey)
	if !ok {
		return nil, 0, fmt.Errorf("%w: key type %T", ErrPSSNotSupported, signer.Public())
	}
	// Caller errors are reported as such, not as signing failures.
	if saltLength > 0 && saltLength > pub.Size()-hash.Size()-2 {
		return nil, 0, fmt.Errorf("%w: %d is too long for a %d-bit key and %s", ErrPSSSaltLength, saltLength, pub.N.BitLen(), hash)
	}
	if len(digest) != hash.Size() {
		return nil, 0, fmt.Errorf("%w: got %d bytes, %s needs %d", ErrPSSDigestLength, len(digest), hash, hash.Size())
	}

	sig, err := signer.Sign(rand.Reader, digest, &rsa.PSSOptions{SaltLength: salt, Hash: hash})
	if err != nil {
		return nil, 0, api.NewSigningOperationError("XKMSBackend.SignPSS", err)
	}

	return sig, version, nil
}

// Verify verifies a digital signature.
// The digest parameter is expected to be a pre-hashed value.
func (kb *XKMSBackend) Verify(ctx context.Context, keyID string, digest, signature []byte, algorithm string) (bool, error) {
	if !kb.IsAvailable(ctx) {
		return false, ErrBackendNotReady
	}

	// Get key metadata to determine the signing algorithm
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return false, api.NewKeyMetadataRetrievalError("XKMSBackend.Verify", err)
	}

	// Build the full key ID with backend and algorithm info for go-xkms
	// Format: "backend:signing:algo:keyname"
	// Get the signer directly from go-xkms to extract the public key
	// This avoids the xkms.Verify() helper which always hashes the input,
	// causing double-hashing when digest is already a hash
	signer, err := kb.signerFor(ctx, keyTenant(ctx), keyID, meta.Algorithm)
	if err != nil {
		return false, api.NewSignerRetrievalError("XKMSBackend.Verify", err)
	}

	// Get the public key from the signer
	pubKey := signer.Public()

	// Verify the signature directly based on key type
	// The digest is already hashed, so we verify directly without re-hashing
	switch pk := pubKey.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(pk, digest, signature), nil
	case *rsa.PublicKey:
		hash := kb.algorithmToHash(algorithm)
		err := rsa.VerifyPKCS1v15(pk, hash, digest, signature)
		return err == nil, nil
	case ed25519.PublicKey:
		// Ed25519 uses the full message, not a digest, but we pass through
		// what we have since the caller should have handled this appropriately
		return ed25519.Verify(pk, digest, signature), nil
	default:
		return false, api.NewUnsupportedPublicKeyTypeError("XKMSBackend.Verify", fmt.Sprintf("%T", pubKey))
	}
}

// GenerateDataKey generates a new data encryption key (DEK).
func (kb *XKMSBackend) GenerateDataKey(ctx context.Context, keyID string, keyBytes int) (plaintext, wrapped []byte, err error) {
	if !kb.IsAvailable(ctx) {
		return nil, nil, ErrBackendNotReady
	}

	// Generate random plaintext DEK using xkms RNG
	plaintext, err = xkms.Rand(keyBytes)
	if err != nil {
		return nil, nil, api.NewRandomKeyGenerationError("XKMSBackend.GenerateDataKey", err)
	}

	// Encrypt (wrap) the DEK using the KEK
	wrapped, err = kb.Encrypt(ctx, keyID, plaintext, nil)
	if err != nil {
		return nil, nil, api.NewDEKWrappingError("XKMSBackend.GenerateDataKey", err)
	}

	return plaintext, wrapped, nil
}

// ExportPublicKey exports the DER-encoded public key for an asymmetric key.
func (kb *XKMSBackend) ExportPublicKey(ctx context.Context, keyID string) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	// Build the full key ID for go-xkms
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.ExportPublicKey", err)
	}

	// Get the signer which has access to the public key
	signer, err := kb.signerFor(ctx, keyTenant(ctx), keyID, meta.Algorithm)
	if err != nil {
		return nil, api.NewSignerRetrievalError("XKMSBackend.ExportPublicKey", err)
	}

	// Get the public key from the signer
	publicKey := signer.Public()
	if publicKey == nil {
		return nil, api.NewNoPublicComponentError("XKMSBackend.ExportPublicKey")
	}

	// Marshal the public key to DER format
	derBytes, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return nil, api.NewPublicKeyMarshalError("XKMSBackend.ExportPublicKey", err)
	}

	return derBytes, nil
}

// ExportPublicKeyVersion exports the DER-encoded public key of one version of
// an asymmetric key: version 1 is the base key, a later version the material
// RotateKey created. A version above the key's current version, or one the
// caller's tenant has no key for, is ErrKeyNotFound.
func (kb *XKMSBackend) ExportPublicKeyVersion(ctx context.Context, keyID string, version int) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}

	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.ExportPublicKeyVersion", err)
	}
	if version < 1 || version > meta.Version {
		return nil, ErrKeyNotFound
	}
	if kb.isSymmetricAlgorithm(meta.Algorithm) {
		return nil, api.NewNoPublicComponentError("XKMSBackend.ExportPublicKeyVersion")
	}

	signer, err := kb.xkmsVersionSigner(ctx, keyTenant(ctx), keyID, version, meta.Algorithm)
	if err != nil {
		return nil, err
	}

	derBytes, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return nil, api.NewPublicKeyMarshalError("XKMSBackend.ExportPublicKeyVersion", err)
	}
	return derBytes, nil
}

// Close releases resources held by the backend.
func (kb *XKMSBackend) Close() error {
	// No resources to release - xkms lifecycle is managed globally
	return nil
}

// xkmsKeyAttributes is algorithmToKeyAttributes for the key named keyID and
// owned by tenantID ("" for a platform key), for attributes handed straight
// to go-xkms.
func (kb *XKMSBackend) xkmsKeyAttributes(tenantID, keyID, algorithm string) *kctypes.KeyAttributes {
	attrs := kb.algorithmToKeyAttributes(keyID, algorithm)
	attrs.TenantID = tenantID
	return attrs
}

// keyRef identifies a key this backend caches: a tenant's key and a
// platform key may share a name, so the tenant is part of the identity.
type keyRef struct {
	tenantID string
	name     string
}

// resolveSymmetricAttrs returns the attributes of a tenant's symmetric key,
// under the current key type or, failing that, the legacy encryption type.
func (kb *XKMSBackend) resolveSymmetricAttrs(ctx context.Context, tenantID, keyID, algorithm string) *kctypes.KeyAttributes {
	attrs := kb.xkmsKeyAttributes(tenantID, keyID, algorithm)
	attrs.KeyType = symmetricKeyType
	if _, err := xkms.SymmetricKeyByAttributes(ctx, attrs); err == nil {
		return attrs
	}
	legacy := *attrs
	legacy.KeyType = kctypes.KeyTypeEncryption
	if _, err := xkms.SymmetricKeyByAttributes(ctx, &legacy); err == nil {
		return &legacy
	}
	return attrs
}

// signerFor returns the go-xkms signer of keyID: by attributes for a tenant
// key, by kid for a platform key.
func (kb *XKMSBackend) signerFor(ctx context.Context, tenantID, keyID, algorithm string) (crypto.Signer, error) {
	if tenantID != "" {
		return xkms.Signer(ctx, kb.xkmsKeyAttributes(tenantID, keyID, algorithm))
	}
	return xkms.SignerByID(ctx, kb.buildSigningKeyID(keyID, algorithm))
}

// algorithmToKeyAttributes converts an algorithm string to KeyAttributes.
func (kb *XKMSBackend) algorithmToKeyAttributes(keyID, algorithm string) *kctypes.KeyAttributes {
	attrs := &kctypes.KeyAttributes{
		CN:        keyID,
		StoreType: kctypes.StoreType(string(kb.backendType)),
		KeyType:   symmetricKeyType,
	}

	alg := strings.ToUpper(algorithm)

	// Map algorithm to go-xkms attributes
	switch {
	case strings.HasPrefix(alg, "AES-256") || alg == "AES256-GCM" || alg == "AES-256-GCM":
		attrs.SymmetricAlgorithm = kctypes.SymmetricAES256GCM
	case strings.HasPrefix(alg, "AES-192"):
		attrs.SymmetricAlgorithm = kctypes.SymmetricAES192GCM
	case strings.HasPrefix(alg, "AES-128"):
		attrs.SymmetricAlgorithm = kctypes.SymmetricAES128GCM
	case strings.HasPrefix(alg, "XCHACHA20"):
		attrs.SymmetricAlgorithm = kctypes.SymmetricXChaCha20Poly1305
	case strings.HasPrefix(alg, "CHACHA20"):
		attrs.SymmetricAlgorithm = kctypes.SymmetricChaCha20Poly1305
	case strings.Contains(alg, "RSA-4096") || strings.Contains(alg, "RSA4096"):
		attrs.KeyAlgorithm = x509.RSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.RSAAttributes = &kctypes.RSAAttributes{KeySize: 4096}
	case strings.Contains(alg, "RSA-3072") || strings.Contains(alg, "RSA3072"):
		attrs.KeyAlgorithm = x509.RSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.RSAAttributes = &kctypes.RSAAttributes{KeySize: 3072}
	case strings.Contains(alg, "RSA-2048") || strings.Contains(alg, "RSA2048"):
		attrs.KeyAlgorithm = x509.RSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.RSAAttributes = &kctypes.RSAAttributes{KeySize: 2048}
	case strings.HasPrefix(alg, "RSA"):
		// Default RSA to 4096 bits
		attrs.KeyAlgorithm = x509.RSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.RSAAttributes = &kctypes.RSAAttributes{KeySize: 4096}
	case strings.Contains(alg, "P-521") || strings.Contains(alg, "P521"):
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.ECCAttributes = &kctypes.ECCAttributes{Curve: elliptic.P521()}
	case strings.Contains(alg, "P-384") || strings.Contains(alg, "P384"):
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.ECCAttributes = &kctypes.ECCAttributes{Curve: elliptic.P384()}
	case strings.Contains(alg, "P-256") || strings.Contains(alg, "P256"):
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.ECCAttributes = &kctypes.ECCAttributes{Curve: elliptic.P256()}
	case strings.HasPrefix(alg, "ECDSA") || strings.HasPrefix(alg, "EC"):
		// Default ECDSA to P-256
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = kctypes.KeyTypeSigning
		attrs.ECCAttributes = &kctypes.ECCAttributes{Curve: elliptic.P256()}
	case strings.Contains(alg, "ED25519"):
		attrs.KeyAlgorithm = x509.Ed25519
		attrs.KeyType = kctypes.KeyTypeSigning
	default:
		// Default to AES-256-GCM for symmetric
		attrs.SymmetricAlgorithm = kctypes.SymmetricAES256GCM
	}

	return attrs
}

// isEd25519Algorithm reports whether the algorithm names an Ed25519 key.
//
// Ed25519 is the only algorithm here that signs a message rather than a
// digest, so it is the only one that needs identifying by name at signing time.
func (kb *XKMSBackend) isEd25519Algorithm(algorithm string) bool {
	return strings.Contains(strings.ToUpper(algorithm), "ED25519")
}

// isSymmetricAlgorithm checks if the algorithm is for symmetric encryption.
func (kb *XKMSBackend) isSymmetricAlgorithm(algorithm string) bool {
	alg := strings.ToUpper(algorithm)
	return strings.HasPrefix(alg, "AES") || strings.HasPrefix(alg, "CHACHA") || strings.HasPrefix(alg, "XCHACHA")
}

// attrsToAlgorithmString converts KeyAttributes to a human-readable algorithm string.
func (kb *XKMSBackend) attrsToAlgorithmString(attrs *kctypes.KeyAttributes) string {
	// Check symmetric algorithms first
	switch attrs.SymmetricAlgorithm {
	case kctypes.SymmetricAES128GCM:
		return AlgAES128GCM
	case kctypes.SymmetricAES192GCM:
		return AlgAES192GCM
	case kctypes.SymmetricAES256GCM:
		return AlgAES256GCM
	case kctypes.SymmetricChaCha20Poly1305:
		return AlgChaCha20Poly1305
	case kctypes.SymmetricXChaCha20Poly1305:
		return AlgXChaCha20Poly1305
	}

	// Check asymmetric algorithms
	switch attrs.KeyAlgorithm {
	case x509.RSA:
		if attrs.RSAAttributes != nil {
			switch attrs.RSAAttributes.KeySize {
			case 2048:
				return AlgRSA2048
			case 3072:
				return AlgRSA3072
			case 4096:
				return AlgRSA4096
			}
		}
		return AlgRSA4096 // default
	case x509.ECDSA:
		if attrs.ECCAttributes != nil && attrs.ECCAttributes.Curve != nil {
			switch attrs.ECCAttributes.Curve.Params().BitSize {
			case 256:
				return AlgECDSAP256
			case 384:
				return AlgECDSAP384
			case 521:
				return AlgECDSAP521
			}
		}
		return AlgECDSAP256 // default
	case x509.Ed25519:
		return AlgEd25519
	}

	// Default
	return AlgAES256GCM
}

// normalizeAlgorithmForXKMS converts algorithm names to the format expected by go-xkms.
// go-xkms expects lowercase algorithm names without hyphens between letters and numbers.
// Examples: "AES-256-GCM" -> "aes256-gcm", "RSA-4096" -> "rsa-4096", "ChaCha20-Poly1305" -> "chacha20-poly1305".
func (kb *XKMSBackend) normalizeAlgorithmForXKMS(algorithm string) string {
	alg := strings.ToLower(algorithm)
	// Remove hyphen between letters and numbers (e.g., "aes-256" -> "aes256")
	// but keep hyphens between words (e.g., "chacha20-poly1305")
	result := strings.Builder{}
	for i := 0; i < len(alg); i++ {
		ch := alg[i]
		if ch == '-' && i > 0 && i < len(alg)-1 {
			prevChar := alg[i-1]
			nextChar := alg[i+1]
			// Skip hyphen if it's between a letter and a digit
			if (prevChar >= 'a' && prevChar <= 'z') && (nextChar >= '0' && nextChar <= '9') {
				continue
			}
			// Skip hyphen if it's between a digit and a letter that starts "gcm", "cbc", etc.
			if (prevChar >= '0' && prevChar <= '9') && (nextChar >= 'a' && nextChar <= 'z') {
				// Keep if this is word separator like "256-gcm" -> "256-gcm"
				result.WriteByte(ch)
				continue
			}
		}
		result.WriteByte(ch)
	}
	return result.String()
}

// algorithmToHash maps algorithm strings to crypto.Hash values.
func (kb *XKMSBackend) algorithmToHash(algorithm string) crypto.Hash {
	alg := strings.ToUpper(algorithm)
	switch {
	case strings.Contains(alg, "SHA-256") || strings.Contains(alg, "SHA256"):
		return crypto.SHA256
	case strings.Contains(alg, "SHA-384") || strings.Contains(alg, "SHA384"):
		return crypto.SHA384
	case strings.Contains(alg, "SHA-512") || strings.Contains(alg, "SHA512"):
		return crypto.SHA512
	case strings.Contains(alg, "SHA-1") || strings.Contains(alg, "SHA1"):
		return crypto.SHA1
	default:
		return crypto.SHA256
	}
}

// serializeEncryptedData converts EncryptedData to bytes for storage.
func (kb *XKMSBackend) serializeEncryptedData(data *kctypes.EncryptedData) ([]byte, error) {
	return json.Marshal(data)
}

// deserializeEncryptedData converts bytes back to EncryptedData.
func (kb *XKMSBackend) deserializeEncryptedData(data []byte) (*kctypes.EncryptedData, error) {
	var encrypted kctypes.EncryptedData
	if err := json.Unmarshal(data, &encrypted); err != nil {
		return nil, err
	}
	return &encrypted, nil
}

// Ensure XKMSBackend implements Backend.
var _ Backend = (*XKMSBackend)(nil)
