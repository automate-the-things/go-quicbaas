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
	"crypto/fips140"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strconv"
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
	metadata    map[string]*KeyMetadata // cached metadata
	keyNames    kctypes.StorageBackend  // ownership records of encoded names
	mu          sync.RWMutex

	// decrypt is a test seam for the ownership proof decrypt; nil means
	// xkms.Decrypt.
	decrypt func(ctx context.Context, kid string, data *kctypes.EncryptedData, opts *kctypes.DecryptOptions) ([]byte, error)

	// getSymmetricKey is a test seam for GetKeyMetadata's symmetric probes;
	// nil means xkms.GetSymmetricKey.
	getSymmetricKey func(ctx context.Context, kid string) (kctypes.SymmetricKey, error)

	// deleteKey is a test seam for the delete that rolls back an unclaimed
	// key; nil means xkms.DeleteKey.
	deleteKey func(ctx context.Context, attrs *kctypes.KeyAttributes) error
}

// XKMSBackendConfig configures the XKMSBackend.
// symmetricKeyType is the KeyType every symmetric key is generated and
// addressed under. go-xkms's symmetric provider lists only "secret" keys as
// symmetric, with their stored Exportable flag, and skips a symmetric key of
// any other type, so go-xkms could neither list nor export it (#1768).
const symmetricKeyType = kctypes.KeyTypeSecret

// symmetricKeyTypeSegment is symmetricKeyType as the type segment of a
// go-xkms kid ("backend:type:algo:keyname").
var symmetricKeyTypeSegment = strings.ToLower(symmetricKeyType.String())

// legacySymmetricKeyType is the KeyType symmetric keys were generated,
// imported and rotated under before symmetricKeyType. go-xkms's storage ID
// includes the KeyType, so a key stored under it is found only by a lookup
// that names it: every symmetric lookup here tries symmetricKeyType first and
// this one second, so keys and rotated versions written before the change
// still decrypt what they encrypted.
const legacySymmetricKeyType = kctypes.KeyTypeEncryption

// legacySymmetricKeyTypeSegment is legacySymmetricKeyType as a kid's type
// segment.
var legacySymmetricKeyTypeSegment = strings.ToLower(legacySymmetricKeyType.String())

type XKMSBackendConfig struct {
	// BackendType is the type of go-xkms backend to use.
	// Use config.BackendType constants (e.g., config.BackendTypeSoftware).
	BackendType config.BackendType

	// Logger for operation logging.
	Logger interfaces.Logger

	// KeyNameStore is the persistent go-xkms key store that holds the
	// ownership records of the encoded go-xkms names this backend writes
	// (see xkms_key_owner.go). Nil keeps the records in memory, for this
	// backend only.
	KeyNameStore kctypes.StorageBackend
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

	keyNames := cfg.KeyNameStore
	if keyNames == nil {
		mem, err := kctypes.NewMemoryBackend()
		if err != nil {
			return nil, &XKMSKeyOwnershipError{Op: "open", Name: "", Err: err}
		}
		keyNames = mem
	}

	return &XKMSBackend{
		backendType: backendType,
		logger:      cfg.Logger,
		metadata:    make(map[string]*KeyMetadata),
		keyNames:    keyNames,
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
	if err := refuseReservedKeyName("XKMSBackend.CreateKey", attrs.CN); err != nil {
		return nil, err
	}
	if err := checkXKMSKeyName(attrs.CN); err != nil {
		return nil, err
	}

	// Ensure StoreType matches backend
	if attrs.StoreType == "" {
		attrs.StoreType = kctypes.StoreType(string(kb.backendType))
	}

	// Determine if symmetric or asymmetric based on attrs
	isSymmetric := attrs.SymmetricAlgorithm != ""

	// go-xkms stores the key under its go-xkms name; the caller's attrs keep
	// the service key ID.
	xattrs := *attrs
	xattrs.CN = xkmsKeyName(attrs.CN)
	if err := kb.checkXKMSKeyStorage(&xattrs); err != nil {
		return nil, err
	}

	// Generate key using go-xkms
	if isSymmetric {
		// Generate symmetric key under the type every lookup here addresses.
		xattrs.KeyType = symmetricKeyType
		if err := kb.refuseLegacySymmetricShadow(ctx, attrs.CN, kb.attrsToAlgorithmString(attrs)); err != nil {
			return nil, api.NewSymmetricKeyGenerationError("XKMSBackend.CreateKey", err)
		}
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
	if err := kb.claimXKMSKey(ctx, &xattrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, &xattrs, err)
	}

	// Build metadata
	now := time.Now()
	algorithm := kb.attrsToAlgorithmString(attrs)
	meta := &KeyMetadata{
		KeyID:      attrs.CN,
		Name:       attrs.CN,
		Algorithm:  algorithm,
		State:      KeyStateEnabled,
		Version:    1,
		Exportable: attrs.Exportable,
		Created:    now,
		Updated:    now,
	}

	// Cache metadata
	kb.mu.Lock()
	kb.metadata[attrs.CN] = meta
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
	if err := refuseReservedKeyName("XKMSBackend.ImportKey", keyID); err != nil {
		return nil, err
	}
	if err := checkXKMSKeyName(keyID); err != nil {
		return nil, err
	}

	if len(material) == 0 {
		return nil, ErrKeyMaterialEmpty
	}

	// Build key attributes for the imported key. go-xkms records Exportable
	// from these attributes at import and enforces it on export, so the flag
	// has to reach it here; the metadata below only mirrors it (#1779).
	attrs := kb.xkmsKeyAttributes(keyID, algorithm)
	attrs.Exportable = options["exportable"] == true
	if err := kb.checkXKMSKeyStorage(attrs); err != nil {
		return nil, err
	}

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
	} else if err := kb.refuseLegacySymmetricShadow(ctx, keyID, algorithm); err != nil {
		return nil, api.NewKeyImportError("XKMSBackend.ImportKey", kind, err)
	}

	if err := xkms.ImportKeyMaterial(ctx, string(kb.backendType), attrs, material); err != nil {
		return nil, api.NewKeyImportError("XKMSBackend.ImportKey", kind, err)
	}
	if err := kb.claimXKMSKey(ctx, attrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, attrs, err)
	}

	// Build metadata
	now := time.Now()
	meta := &KeyMetadata{
		KeyID:      keyID,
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
	kb.metadata[keyID] = meta
	kb.mu.Unlock()

	return meta, nil
}

// xkmsKeyProbe is one go-xkms key ID GetKeyMetadata probes for a key whose
// metadata is not cached.
type xkmsKeyProbe struct {
	algorithm, kid string
	symmetric      bool
}

// xkmsKeyProbes derives the probes for keyID from SupportedAlgorithms, so
// every algorithm a key can be created with resolves after a restart. An
// algorithm whose attributes fall to a default mapping (HMAC, Ed448, X25519,
// X448) names no key of its own and is dropped. Kids are unique, the first
// algorithm keeping a shared kid (all RSA sizes share "rsa"); signing probes
// come first, then symmetric ones. AES-256-GCM is the first symmetric probe:
// it is the default, the only size cloud KMS creates, and a backend that
// echoes the requested size (PKCS#11) labels a stored key with the first AES
// probe that finds it.
func (kb *XKMSBackend) xkmsKeyProbes(ctx context.Context, keyID string) []xkmsKeyProbe {
	var signing, symmetric []xkmsKeyProbe
	seen := make(map[string]bool)
	for _, alg := range kb.SupportedAlgorithms(ctx) {
		if kb.attrsToAlgorithmString(kb.xkmsKeyAttributes(keyID, alg)) != alg {
			continue
		}
		sym := kb.isSymmetricAlgorithm(alg)
		kid := kb.buildSigningKeyID(keyID, alg)
		if sym {
			kid = kb.buildFullKeyID(keyID, alg)
		}
		if seen[kid] {
			continue
		}
		seen[kid] = true
		p := xkmsKeyProbe{algorithm: alg, kid: kid, symmetric: sym}
		if sym {
			// The current type first, then the legacy one (see
			// legacySymmetricKeyType), so a key stored before the type
			// changed still resolves.
			probes := []xkmsKeyProbe{p}
			if legacyKid := kb.legacySymmetricKeyID(keyID, alg); !seen[legacyKid] {
				seen[legacyKid] = true
				probes = append(probes, xkmsKeyProbe{algorithm: alg, kid: legacyKid, symmetric: true})
			}
			if alg == AlgAES256GCM {
				symmetric = append(probes, symmetric...)
			} else {
				symmetric = append(symmetric, probes...)
			}
		} else {
			signing = append(signing, p)
		}
	}
	return append(signing, symmetric...)
}

// xkmsProbedSymmetricAlgorithm names the algorithm of key, the material a
// symmetric probe for probed returned. Cloud KMS backends look a symmetric
// key up by name only and echo the requested algorithm, so any AES probe can
// return a stored key of another size; the size is read from the key itself.
// A non-AES probe, or a size that is not an AES size, keeps probed.
func xkmsProbedSymmetricAlgorithm(probed string, key kctypes.SymmetricKey) string {
	if key == nil {
		return probed
	}
	switch probed {
	case AlgAES128GCM, AlgAES192GCM, AlgAES256GCM:
		switch key.KeySize() {
		case 128:
			return AlgAES128GCM
		case 192:
			return AlgAES192GCM
		case 256:
			return AlgAES256GCM
		}
	}
	return probed
}

// GetKeyMetadata retrieves metadata for a key.
func (kb *XKMSBackend) GetKeyMetadata(ctx context.Context, keyID string) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.GetKeyMetadata", keyID); err != nil {
		return nil, err
	}

	// Check cache first. A cached entry is checked against the ownership
	// record too: the material under its identity may have been replaced
	// since it was cached.
	// The entry is copied under the lock: RotateKey, DisableKey and EnableKey
	// update the cached record in place, and a caller gets a snapshot.
	kb.mu.RLock()
	cached, ok := kb.metadata[keyID]
	var snapshot KeyMetadata
	if ok {
		snapshot = *cached
	}
	kb.mu.RUnlock()
	if ok {
		meta := &snapshot
		if err := kb.checkOwnedXKMSKey(ctx, keyID, meta.Algorithm); err != nil {
			if stderrors.Is(err, ErrKeyNotFound) {
				kb.mu.Lock()
				delete(kb.metadata, keyID)
				kb.mu.Unlock()
				return nil, ErrKeyNotFound
			}
			return nil, err
		}
		return meta, nil
	}

	xkmsName := xkmsKeyName(keyID)

	// Probe every algorithm this backend supports, signing formats first,
	// since the algorithm is not known without the cached metadata.
	// A probe read error that does not confirm absence leaves the key's state
	// unknown; it is kept so a failed read is never reported as "not found".
	var foundAlgorithm string
	var probeErr error
	for _, p := range kb.xkmsKeyProbes(ctx, keyID) {
		var rsaBits int
		var symKey kctypes.SymmetricKey
		if p.symmetric {
			key, err := kb.xkmsGetSymmetricKey(ctx, p.kid)
			if err != nil {
				if !isXKMSMaterialAbsent(err) && probeErr == nil {
					probeErr = err
				}
				continue
			}
			symKey = key
		} else {
			signer, err := xkms.SignerByID(ctx, p.kid)
			if err != nil {
				if !isXKMSMaterialAbsent(err) && probeErr == nil {
					probeErr = err
				}
				continue
			}
			if pub, ok := signer.Public().(*rsa.PublicKey); ok {
				rsaBits = pub.N.BitLen()
			}
		}
		// A key under an encoded name that another writer stored (the
		// node's native go-xkms service) is not this backend's key; only a
		// recorded identity resolves, so probe the next format.
		owned, err := kb.ownsXKMSKey(ctx, xkmsName, p.kid, p.symmetric)
		if err != nil {
			return nil, err
		}
		if !owned {
			continue
		}
		foundAlgorithm = xkmsProbedSymmetricAlgorithm(p.algorithm, symKey)
		// Every RSA size shares the kid "rsa"; the key itself names its size.
		if rsaBits > 0 {
			foundAlgorithm = "RSA-" + strconv.Itoa(rsaBits)
		}
		break
	}

	if foundAlgorithm == "" && probeErr != nil {
		return nil, fmt.Errorf("XKMSBackend.GetKeyMetadata: read key %q: %w", keyID, probeErr)
	}

	// The legacy lookups by bare name cannot name a key identity, so an
	// encoded name never resolves through them.
	if foundAlgorithm == "" {
		if _, ok := decodeXKMSKeyName(xkmsName); ok {
			return nil, ErrKeyNotFound
		}
	}

	// If still not found, try legacy lookup methods
	if foundAlgorithm == "" {
		// Pin the lookup to this backend; go-xkms falls back to its default backend when attrs and kid name none.
		attrs := &kctypes.KeyAttributes{
			CN:        xkmsName,
			StoreType: kctypes.StoreType(string(kb.backendType)),
			Backend:   string(kb.backendType),
		}

		// Try to get signer with just CN
		if _, err := xkms.Signer(ctx, attrs); err != nil {
			// Try symmetric key by ID
			if _, err := xkms.GetSymmetricKey(ctx, string(kb.backendType)+":::"+xkmsName); err != nil {
				return nil, ErrKeyNotFound
			}
			foundAlgorithm = "AES-256-GCM" // Default for symmetric
		} else {
			foundAlgorithm = "RSA-4096" // Default for signing
		}
	}

	// A rotated key's versions stay claimed as "<id>_v<n>" with this key as
	// their parent, so its current version is the last owned one. Without
	// the probe a key read after a restart would sign with its base material.
	version := 1
	if !kb.isSymmetricAlgorithm(foundAlgorithm) {
		recovered, err := kb.recoverXKMSKeyVersion(ctx, keyID, foundAlgorithm)
		if err != nil {
			return nil, err
		}
		version = recovered
	}

	// Key exists but we don't have metadata - create minimal metadata
	fresh := KeyMetadata{
		KeyID:     keyID,
		Algorithm: foundAlgorithm,
		State:     KeyStateEnabled,
		Version:   version,
		Created:   time.Now(),
		Updated:   time.Now(),
	}

	kb.mu.Lock()
	if cached, ok := kb.metadata[keyID]; ok {
		// Another caller cached the key meanwhile; its record wins.
		fresh = *cached
	} else {
		stored := fresh
		kb.metadata[keyID] = &stored
	}
	kb.mu.Unlock()

	return &fresh, nil
}

// recoverXKMSKeyVersion returns the current version of an asymmetric key
// whose metadata is not cached: RotateKey claims each new version as
// "<id>_v<n>" with keyID as its parent, so versions 2, 3, … are probed until
// one is not owned, and the last owned one is current. A probe error other
// than absence is returned, so a failed read never reports an older version.
func (kb *XKMSBackend) recoverXKMSKeyVersion(ctx context.Context, keyID, algorithm string) (int, error) {
	version := 1
	for n := 2; ; n++ {
		_, err := kb.ownedXKMSVersionSigner(ctx, keyID, n, algorithm)
		if err != nil {
			if stderrors.Is(err, ErrKeyNotFound) || isXKMSMaterialAbsent(err) {
				return version, nil
			}
			return 0, fmt.Errorf("XKMSBackend.GetKeyMetadata: read version %d of key %q: %w", n, keyID, err)
		}
		version = n
	}
}

// ListKeys lists keys matching the prefix.
func (kb *XKMSBackend) ListKeys(ctx context.Context, prefix string, limit int) ([]*KeyMetadata, string, error) {
	if !kb.IsAvailable(ctx) {
		return nil, "", ErrBackendNotReady
	}

	// Track seen keys to avoid duplicates
	seen := make(map[string]bool)
	var result []*KeyMetadata

	// Get keys from go-xkms
	keys, err := xkms.ListKeys(ctx, string(kb.backendType))
	if err != nil {
		// Log but don't fail - we'll try the cache
		kb.logger.WithField("error", err.Error()).Warn("failed to list keys from xkms, using cache")
	}

	// Add keys from xkms
	for _, attrs := range keys {
		// A key under an encoded name is listed only when its full identity
		// (backend, type, algorithm, name) is recorded: another writer's key
		// cannot be reached through this backend, so it is not listed either.
		owned, err := kb.ownsXKMSKey(ctx, attrs.CN, kb.xkmsKeyIdentity(attrs), attrs.SymmetricAlgorithm != "")
		if err != nil {
			return nil, "", err
		}
		if !owned {
			continue
		}
		keyID := keyIDFromXKMSName(attrs.CN)
		// Filter by prefix
		if prefix != "" && !strings.HasPrefix(keyID, prefix) {
			continue
		}

		// Check cache for metadata
		kb.mu.RLock()
		meta, ok := kb.metadata[keyID]
		kb.mu.RUnlock()

		if !ok {
			// Create minimal metadata
			meta = &KeyMetadata{
				KeyID:   keyID,
				State:   KeyStateEnabled,
				Version: 1,
			}
		}

		result = append(result, meta)
		seen[keyID] = true

		// Apply limit
		if limit > 0 && len(result) >= limit {
			return result, "", nil
		}
	}

	// Also add keys from in-memory cache that weren't in xkms list
	// This handles cases where xkms.ListKeys doesn't return all keys.
	// Candidates are copied under the lock and checked against their
	// ownership records outside it, so a replaced key is never listed.
	kb.mu.RLock()
	type cachedKey struct {
		keyID string
		meta  *KeyMetadata
	}
	var cached []cachedKey
	for keyID, meta := range kb.metadata {
		if seen[keyID] {
			continue
		}
		// Filter by prefix
		if prefix != "" && !strings.HasPrefix(keyID, prefix) {
			continue
		}
		cached = append(cached, cachedKey{keyID: keyID, meta: meta})
	}
	kb.mu.RUnlock()
	for _, c := range cached {
		meta := c.meta
		if err := kb.checkOwnedXKMSKey(ctx, c.keyID, meta.Algorithm); err != nil {
			if stderrors.Is(err, ErrKeyNotFound) {
				continue
			}
			return nil, "", err
		}
		result = append(result, meta)
		// Apply limit
		if limit > 0 && len(result) >= limit {
			return result, "", nil
		}
	}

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
	if err := refuseReservedKeyName("XKMSBackend.RotateKey", keyID); err != nil {
		return nil, err
	}

	// Get key metadata to retrieve the algorithm. The entry is copied under
	// the lock, since the cached record is updated in place.
	kb.mu.RLock()
	cached, exists := kb.metadata[keyID]
	var current KeyMetadata
	if exists {
		current = *cached
	}
	kb.mu.RUnlock()

	if !exists {
		return nil, ErrKeyNotFound
	}
	meta := &current
	// The cached key must still be this backend's before a version of it is
	// generated.
	if err := kb.checkOwnedXKMSKey(ctx, keyID, meta.Algorithm); err != nil {
		return nil, err
	}

	// Calculate new version
	oldVersion := meta.Version
	newVersion := oldVersion + 1
	// A version rotated in under legacySymmetricKeyType is never written
	// again under the current type: that would shadow it and the data it
	// encrypted, so rotation moves past every version the legacy type holds.
	// Each candidate is checked against the storage limits before it is
	// looked up, so a name too long to store is refused as such.
	var versionedKeyID string
	var attrs *kctypes.KeyAttributes
	for {
		versionedKeyID = kb.buildVersionedKeyID(keyID, newVersion)
		if err := checkXKMSKeyName(versionedKeyID); err != nil {
			return nil, err
		}
		attrs = kb.xkmsKeyAttributes(versionedKeyID, meta.Algorithm)
		if err := kb.checkXKMSKeyStorage(attrs); err != nil {
			return nil, err
		}
		if !kb.isSymmetricAlgorithm(meta.Algorithm) {
			break
		}
		held, err := kb.holdsLegacySymmetricKey(ctx, versionedKeyID, meta.Algorithm)
		if err != nil {
			return nil, api.NewKeyVersionGenerationError("XKMSBackend.RotateKey", err)
		}
		if !held {
			break
		}
		newVersion++
	}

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
	if err := kb.claimXKMSKeyAs(ctx, attrs, keyID); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, attrs, err)
	}

	// Update cached metadata
	kb.mu.Lock()
	defer kb.mu.Unlock()

	now := time.Now()
	// Re-fetch metadata in case it was updated between RUnlock and Lock
	stored, exists := kb.metadata[keyID]
	if !exists {
		stored = &KeyMetadata{
			KeyID:   keyID,
			State:   KeyStateEnabled,
			Version: 1,
			Created: now,
		}
	}

	stored.Version = newVersion
	stored.Updated = now

	kb.metadata[keyID] = stored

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

// checkOwnedXKMSKey refuses a standalone key identity, derived from keyID and
// algorithm taken from cached metadata, that this backend does not own as a
// key of its own, under either symmetric type. Cached metadata outlives the material it describes, so the
// key must be one this backend wrote and whose ownership proof still
// verifies; native material stored under that name is not this key, and a
// rotated version is not a standalone key (see checkOwnedXKMSKeyVersion). It
// returns ErrKeyNotFound when the key is not owned, and an ownership read
// error unchanged.
func (kb *XKMSBackend) checkOwnedXKMSKey(ctx context.Context, keyID, algorithm string) error {
	_, err := kb.ownedXKMSKeyAttrs(ctx, keyID, algorithm, "")
	return err
}

// checkOwnedXKMSKeyVersion refuses version of keyID unless this backend wrote
// it as keyID's version, under either symmetric type. The version a ciphertext names is caller input, so
// the version key must be one whose ownership record names keyID as its
// parent and whose proof still verifies. A key under the versioned name that
// was claimed standalone, or as another key's version, is not used. It
// returns ErrKeyNotFound when the version is not owned, and an ownership read
// error unchanged.
func (kb *XKMSBackend) checkOwnedXKMSKeyVersion(ctx context.Context, keyID string, version int, algorithm string) error {
	_, err := kb.ownedXKMSKeyAttrs(ctx, kb.buildVersionedKeyID(keyID, version), algorithm, keyID)
	return err
}

// ownedXKMSKeyAttrs returns the attributes of the identity this backend owns
// for keyID, as a standalone key when parent is empty or as parent's version.
// A symmetric key is tried under symmetricKeyType, then under
// legacySymmetricKeyType, so a key written before the type changed keeps the
// identity its record vouches for. It returns ErrKeyNotFound when neither is
// owned. A literal name matches the current type, since it has no record.
func (kb *XKMSBackend) ownedXKMSKeyAttrs(ctx context.Context, keyID, algorithm, parent string) (*kctypes.KeyAttributes, error) {
	attrs := kb.xkmsKeyAttributes(keyID, algorithm)
	symmetric := kb.isSymmetricAlgorithm(algorithm)
	candidates := []*kctypes.KeyAttributes{attrs}
	if symmetric {
		legacy := *attrs
		legacy.KeyType = legacySymmetricKeyType
		candidates = append(candidates, &legacy)
	}
	for _, c := range candidates {
		owned, err := kb.ownsXKMSKeyAs(ctx, c.CN, kb.xkmsKeyIdentity(c), symmetric, parent)
		if err != nil {
			return nil, err
		}
		if owned {
			return c, nil
		}
	}
	return nil, ErrKeyNotFound
}

// symmetricKidFor returns the go-xkms key ID that encrypts and decrypts
// actualKeyID, keyID itself or one of its versions. A literal name resolves
// as resolveSymmetricKeyID does; an encoded name uses the identity its
// ownership record vouches for, under either symmetric type.
func (kb *XKMSBackend) symmetricKidFor(ctx context.Context, keyID, actualKeyID, algorithm string) (string, error) {
	if _, encoded := decodeXKMSKeyName(xkmsKeyName(actualKeyID)); !encoded {
		return kb.resolveSymmetricKeyID(ctx, actualKeyID, algorithm), nil
	}
	parent := ""
	if actualKeyID != keyID {
		parent = keyID
	}
	attrs, err := kb.ownedXKMSKeyAttrs(ctx, actualKeyID, algorithm, parent)
	if err != nil {
		return "", err
	}
	return kb.xkmsKeyIdentity(attrs), nil
}

// deleteXKMSKeyVersions deletes the rotated versions of keyID (2, 3, ...)
// that this backend owns as keyID's children, with their ownership records,
// highest first. Every version is found before any is deleted, so a probe
// read error deletes nothing, and any failure returns before the caller
// deletes the base key: a retry finds the remaining versions. Without this,
// a key recreated under the same name would resume the deleted key's
// versions on its next cold metadata read.
func (kb *XKMSBackend) deleteXKMSKeyVersions(ctx context.Context, keyID, algorithm string) error {
	last := 1
	for n := 2; ; n++ {
		err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, n, algorithm)
		if stderrors.Is(err, ErrKeyNotFound) {
			break
		}
		if err != nil {
			return fmt.Errorf("XKMSBackend.DeleteKey: version %d: %w", n, err)
		}
		last = n
	}
	for n := last; n >= 2; n-- {
		attrs := kb.xkmsKeyAttributes(kb.buildVersionedKeyID(keyID, n), algorithm)
		del := *attrs
		del.Backend = string(kb.backendType)
		if err := xkms.DeleteKey(ctx, &del); err != nil &&
			!stderrors.Is(err, xkms.ErrKeyNotFound) && !stderrors.Is(err, kctypes.ErrBackendKeyNotFound) {
			return api.NewKeyDeletionError("XKMSBackend.DeleteKey", err)
		}
		if _, err := kb.releaseXKMSKey(ctx, attrs); err != nil {
			return err
		}
	}
	return nil
}

// DisableKey temporarily disables a key.
func (kb *XKMSBackend) DisableKey(ctx context.Context, keyID string) error {
	if !kb.IsAvailable(ctx) {
		return ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.DisableKey", keyID); err != nil {
		return err
	}

	// Update cached metadata - go-xkms doesn't have native disable
	kb.mu.Lock()
	defer kb.mu.Unlock()

	meta, ok := kb.metadata[keyID]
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
	if err := refuseReservedKeyName("XKMSBackend.EnableKey", keyID); err != nil {
		return err
	}

	// Update cached metadata - go-xkms doesn't have native enable
	kb.mu.Lock()
	defer kb.mu.Unlock()

	meta, ok := kb.metadata[keyID]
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
	if err := refuseReservedKeyName("XKMSBackend.DeleteKey", keyID); err != nil {
		return err
	}

	// First check if key exists in our metadata cache
	kb.mu.RLock()
	meta, exists := kb.metadata[keyID]
	kb.mu.RUnlock()

	if !exists {
		// Key not in cache - try to see if it exists via xkms
		// by attempting to get metadata (which tries to access the key)
		var err error
		meta, err = kb.GetKeyMetadata(ctx, keyID)
		if err != nil {
			// An ownership read error is not "not found": the key may be
			// live, so the caller must not treat it as deleted.
			if !stderrors.Is(err, ErrKeyNotFound) {
				return fmt.Errorf("XKMSBackend.DeleteKey: %w", err)
			}
			// No owned key resolves. A record left by an earlier delete
			// whose release failed is still dropped, so that delete's retry
			// completes after a restart too.
			return kb.releaseStaleXKMSKeyRecords(ctx, keyID)
		}
	}

	// Build key attributes for deletion
	// Use DeleteKey(attrs) instead of DeleteKeyByID(kid) to avoid
	// key ID format validation issues with algorithms like ChaCha20-Poly1305
	var attrs *kctypes.KeyAttributes
	if meta != nil && meta.Algorithm != "" {
		// The identity the key's record vouches for, under either symmetric
		// type, so a key stored under the legacy type is deleted and its
		// record released under that type.
		owned, err := kb.ownedXKMSKeyAttrs(ctx, keyID, meta.Algorithm, "")
		if err != nil {
			if exists && stderrors.Is(err, ErrKeyNotFound) {
				kb.mu.Lock()
				delete(kb.metadata, keyID)
				kb.mu.Unlock()
				// No material is deleted. A record left by an earlier delete
				// whose release failed is dropped once its material is
				// confirmed absent, so that retry still completes.
				return kb.releaseStaleXKMSKeyRecords(ctx, keyID)
			}
			return fmt.Errorf("XKMSBackend.DeleteKey: %w", err)
		}
		attrs, err = kb.literalSymmetricKeyAttrs(ctx, owned)
		if err != nil {
			return fmt.Errorf("XKMSBackend.DeleteKey: %w", err)
		}
	} else {
		// No algorithm is known. An encoded name is deleted only under the
		// identity its record vouches for, so with none known there is no
		// owned key to delete. A literal name keeps the AES-256-GCM default.
		if _, encoded := decodeXKMSKeyName(xkmsKeyName(keyID)); encoded {
			return ErrKeyNotFound
		}
		attrs = &kctypes.KeyAttributes{
			CN:                 xkmsKeyName(keyID),
			StoreType:          kctypes.StoreType(string(kb.backendType)),
			KeyType:            symmetricKeyType,
			SymmetricAlgorithm: kctypes.SymmetricAES256GCM,
		}
	}

	// A cached key is deleted only while its ownership proof verifies. Material
	// that no longer matches belongs to another writer and is never deleted;
	// its stale record no longer verifies and is released once the material is
	// confirmed absent.
	if exists {
		owned, err := kb.ownsXKMSKey(ctx, attrs.CN, kb.xkmsKeyIdentity(attrs), attrs.SymmetricAlgorithm != "")
		if err != nil {
			return fmt.Errorf("XKMSBackend.DeleteKey: %w", err)
		}
		if !owned {
			kb.mu.Lock()
			delete(kb.metadata, keyID)
			kb.mu.Unlock()
			// No material is deleted. A record left by an earlier delete
			// whose release failed is dropped once its material is
			// confirmed absent, so that retry still completes.
			return kb.releaseStaleXKMSKeyRecords(ctx, keyID)
		}
	}

	// The rotated versions go first, with their records: a key recreated
	// under this name must never resume them.
	if meta != nil && meta.Algorithm != "" {
		if err := kb.deleteXKMSKeyVersions(ctx, keyID, meta.Algorithm); err != nil {
			return err
		}
	}

	// Delete from go-xkms using attributes.
	// go-xkms resolves the backend from attrs.Backend and falls back to its
	// default backend, not to StoreType; delete from this backend.
	// Only the identity ownedXKMSKeyAttrs verified is deleted: an owned key
	// stored under the legacy symmetric type already resolves to that type,
	// and no other identity is ever tried.
	del := *attrs
	del.Backend = string(kb.backendType)
	if err := goXKMSDeleteKey(ctx, &del); err != nil {
		if stderrors.Is(err, xkms.ErrKeyNotFound) || stderrors.Is(err, kctypes.ErrBackendKeyNotFound) {
			// The material is already gone: this is the retry of a delete
			// whose release failed, or the key never existed. The record,
			// if one is left, is still released so the identity can never
			// resolve again.
			released, relErr := kb.releaseXKMSKey(ctx, attrs)
			if relErr != nil {
				return relErr
			}
			kb.mu.Lock()
			delete(kb.metadata, keyID)
			kb.mu.Unlock()
			if released {
				return nil
			}
			return ErrKeyNotFound
		}
		// No other identity is tried: a fallback identity is not the one
		// this key's record vouches for, and deleting it could remove
		// another writer's key.
		return api.NewKeyDeletionError("XKMSBackend.DeleteKey", err)
	}

	// Drop the ownership record of the deleted key's identity, or a later
	// native key stored under it would resolve as the deleted key.
	if _, err := kb.releaseXKMSKey(ctx, attrs); err != nil {
		return err
	}

	// Remove from cache
	kb.mu.Lock()
	delete(kb.metadata, keyID)
	kb.mu.Unlock()

	return nil
}

// releaseStaleXKMSKeyRecords drops the ownership records of keyID's encoded
// name whose material is confirmed absent: the record of a delete whose
// release failed. A record is released only after its material is confirmed
// absent; a record whose material is present stays, and a material read error
// is returned. It returns ErrKeyNotFound when no record was released, and for
// a literal name.
// literalSymmetricKeyAttrs returns attrs, or for a symmetric key with a
// literal name stored only under legacySymmetricKeyType, attrs under that
// type. A literal name has no ownership record, so its identity is the type
// go-xkms holds the material under; an encoded name is returned unchanged,
// as ownedXKMSKeyAttrs already resolved it to the identity its record vouches
// for. A material read error is returned: the key may be live under either.
func (kb *XKMSBackend) literalSymmetricKeyAttrs(ctx context.Context, attrs *kctypes.KeyAttributes) (*kctypes.KeyAttributes, error) {
	if attrs.KeyType != symmetricKeyType {
		return attrs, nil
	}
	if _, encoded := decodeXKMSKeyName(attrs.CN); encoded {
		return attrs, nil
	}
	absent, err := kb.xkmsMaterialAbsent(ctx, kb.xkmsKeyIdentity(attrs), true)
	if err != nil || !absent {
		return attrs, err
	}
	legacy := *attrs
	legacy.KeyType = legacySymmetricKeyType
	absent, err = kb.xkmsMaterialAbsent(ctx, kb.xkmsKeyIdentity(&legacy), true)
	if err != nil {
		return nil, err
	}
	if absent {
		return attrs, nil
	}
	return &legacy, nil
}

func (kb *XKMSBackend) releaseStaleXKMSKeyRecords(ctx context.Context, keyID string) error {
	name := xkmsKeyName(keyID)
	if _, ok := decodeXKMSKeyName(name); !ok {
		return ErrKeyNotFound
	}
	releasedAny := false
	for _, p := range kb.xkmsKeyProbes(ctx, keyID) {
		// Only a record whose material is confirmed absent is released.
		// Present material is another writer's key, or one whose proof does
		// not verify, and its record stays; a read error is returned because
		// the material may be live.
		absent, err := kb.xkmsMaterialAbsent(ctx, p.kid, p.symmetric)
		if err != nil {
			return fmt.Errorf("XKMSBackend.DeleteKey: read key %q: %w", keyID, err)
		}
		if !absent {
			continue
		}
		released, err := kb.releaseXKMSKeyIdentity(ctx, p.kid)
		if err != nil {
			return err
		}
		releasedAny = releasedAny || released
	}
	if !releasedAny {
		return ErrKeyNotFound
	}
	return nil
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
	return fmt.Sprintf("%s:%s:%s:%s", kb.backendType, symmetricKeyTypeSegment, algoFormat, xkmsKeyName(keyID))
}

// resolveSymmetricKeyID is buildFullKeyID for a key that exists: the kid under
// symmetricKeyType when go-xkms holds the key there, else the kid under
// legacySymmetricKeyType when it holds it there, else the current kid, so the
// operation's own error names the type keys are written under now.
func (kb *XKMSBackend) resolveSymmetricKeyID(ctx context.Context, keyID string, algorithm string) string {
	kid := kb.buildFullKeyID(keyID, algorithm)
	if _, err := xkms.GetSymmetricKey(ctx, kid); err == nil {
		return kid
	}
	// A read: a failed legacy lookup resolves to the current name, whose use
	// then fails on its own; nothing is written under it.
	if held, _ := kb.holdsLegacySymmetricKey(ctx, keyID, algorithm); held {
		return kb.legacySymmetricKeyID(keyID, algorithm)
	}
	return kid
}

// legacySymmetricKeyID is buildFullKeyID under legacySymmetricKeyType.
func (kb *XKMSBackend) legacySymmetricKeyID(keyID string, algorithm string) string {
	return fmt.Sprintf("%s:%s:%s:%s", kb.backendType, legacySymmetricKeyTypeSegment, kb.algorithmToKeyIDFormat(algorithm), xkmsKeyName(keyID))
}

// holdsLegacySymmetricKey reports whether go-xkms holds keyID under
// legacySymmetricKeyType. go-xkms's storage ID includes the KeyType, so it
// would store a new key of the same name under symmetricKeyType beside it,
// and resolveSymmetricKeyID, which prefers the current type, would then
// shadow the legacy key and the data it encrypted.
// ErrLegacyKeyLookup is returned when the legacy symmetric key lookup fails
// for a reason other than the key's absence: a write that could shadow a
// legacy key is refused rather than allowed on an unconfirmed absence.
var ErrLegacyKeyLookup = stderrors.New("kms: legacy symmetric key lookup failed")

// goXKMSGetSymmetricKey is go-xkms's own key lookup, beneath the
// classification xkms.GetSymmetricKeyVia applies; tests replace it to inject
// the faults go-xkms returns.
var goXKMSGetSymmetricKey = kctypes.ServiceGetSymmetricKey

// goXKMSDeleteKey is the go-xkms delete DeleteKey calls; tests replace it to
// inject a failed delete.
var goXKMSDeleteKey = xkms.DeleteKey

func (kb *XKMSBackend) holdsLegacySymmetricKey(ctx context.Context, keyID string, algorithm string) (bool, error) {
	_, err := xkms.GetSymmetricKeyVia(ctx, kb.legacySymmetricKeyID(keyID, algorithm), goXKMSGetSymmetricKey)
	switch {
	case err == nil:
		return true, nil
	case stderrors.Is(err, xkms.ErrKeyNotFound):
		return false, nil
	default:
		// A lookup that failed is not an absence: treating it as one would let
		// a write shadow a legacy key, after which its ciphertext no longer
		// decrypts through that name.
		return false, fmt.Errorf("%w: legacy symmetric key lookup for %q: %w", ErrLegacyKeyLookup, keyID, err)
	}
}

// refuseLegacySymmetricShadow refuses to write a symmetric key named keyID
// when go-xkms holds that name under legacySymmetricKeyType, as go-xkms
// refused a duplicate before the type changed.
func (kb *XKMSBackend) refuseLegacySymmetricShadow(ctx context.Context, keyID string, algorithm string) error {
	held, err := kb.holdsLegacySymmetricKey(ctx, keyID, algorithm)
	if err != nil {
		return err
	}
	if held {
		return fmt.Errorf("%w: %q is held under the legacy symmetric key type", ErrKeyAlreadyExists, keyID)
	}
	return nil
}

// buildSigningKeyID constructs the full key ID format for signing operations.
// Format: "backend:signing:algo:keyname" (e.g., "software:signing:rsa:my-key").
func (kb *XKMSBackend) buildSigningKeyID(keyID string, algorithm string) string {
	// Map algorithm to go-xkms signing format
	algoFormat := kb.signingAlgorithmToKeyIDFormat(algorithm)
	return fmt.Sprintf("%s:signing:%s:%s", kb.backendType, algoFormat, xkmsKeyName(keyID))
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
	if err := refuseReservedKeyName("XKMSBackend.Encrypt", keyID); err != nil {
		return nil, err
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
		if err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, meta.Version, meta.Algorithm); err != nil {
			return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Encrypt", err)
		}
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname", under whichever type the key
	// (or this version of it) was stored (see legacySymmetricKeyType).
	kid, err := kb.symmetricKidFor(ctx, keyID, actualKeyID, meta.Algorithm)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Encrypt", err)
	}

	// Use go-xkms encrypt
	opts := &kctypes.EncryptOptions{
		AdditionalData: aad,
	}

	encrypted, err := xkms.Encrypt(ctx, kid, plaintext, opts)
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
	if err := refuseReservedKeyName("XKMSBackend.Decrypt", keyID); err != nil {
		return nil, err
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
		if err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, version, meta.Algorithm); err != nil {
			return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Decrypt", err)
		}
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname", under whichever type the key
	// (or this version of it) was stored (see legacySymmetricKeyType).
	kid, err := kb.symmetricKidFor(ctx, keyID, actualKeyID, meta.Algorithm)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Decrypt", err)
	}

	// Use go-xkms decrypt
	opts := &kctypes.DecryptOptions{
		AdditionalData: aad,
	}

	plaintext, err := xkms.Decrypt(ctx, kid, encrypted, opts)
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
	if err := refuseReservedKeyName("XKMSBackend.Sign", keyID); err != nil {
		return nil, err
	}

	// Get key metadata to determine the signing algorithm
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Sign", err)
	}

	// Build the full key ID with backend and algorithm info for go-xkms
	// Format: "backend:signing:algo:keyname"
	kid := kb.buildSigningKeyID(keyID, meta.Algorithm)

	// Get the signer directly from go-xkms
	// This avoids the xkms.Sign() helper which always hashes the input,
	// causing double-hashing when digest is already a hash (e.g., from x509.CreateCertificate)
	signer, err := xkms.SignerByID(ctx, kid)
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
	if err := refuseReservedKeyName("XKMSBackend.SignPSS", keyID); err != nil {
		return nil, 0, err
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
	// backend, so resolving ownership alone is enough there.
	if !pssBackendSupported(kb.backendType) {
		if err := kb.checkOwnedXKMSKey(ctx, keyID, meta.Algorithm); err != nil {
			return nil, 0, err
		}
		return nil, 0, fmt.Errorf("%w: backend %s", ErrPSSNotSupported, kb.backendType)
	}

	// The ownership proof and the signature use the same signer instance.
	signer, err := kb.ownedXKMSVersionSigner(ctx, keyID, version, meta.Algorithm)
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
	// FIPS 140-only mode refuses a salt longer than the hash; report it as the caller's error.
	if saltLength > 0 && fips140.Enabled() && saltLength > hash.Size() {
		return nil, 0, fmt.Errorf("%w: %d is longer than %s allows in FIPS 140-only mode", ErrPSSSaltLength, saltLength, hash)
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
	if err := refuseReservedKeyName("XKMSBackend.Verify", keyID); err != nil {
		return false, err
	}

	// Get key metadata to determine the signing algorithm
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return false, api.NewKeyMetadataRetrievalError("XKMSBackend.Verify", err)
	}

	// Build the full key ID with backend and algorithm info for go-xkms
	// Format: "backend:signing:algo:keyname"
	kid := kb.buildSigningKeyID(keyID, meta.Algorithm)

	// Get the signer directly from go-xkms to extract the public key
	// This avoids the xkms.Verify() helper which always hashes the input,
	// causing double-hashing when digest is already a hash
	signer, err := xkms.SignerByID(ctx, kid)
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
	if err := refuseReservedKeyName("XKMSBackend.GenerateDataKey", keyID); err != nil {
		return nil, nil, err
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
	if err := refuseReservedKeyName("XKMSBackend.ExportPublicKey", keyID); err != nil {
		return nil, err
	}

	// Build the full key ID for go-xkms
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.ExportPublicKey", err)
	}

	// Build the signing key ID format
	kid := kb.buildSigningKeyID(keyID, meta.Algorithm)

	// Get the signer which has access to the public key
	signer, err := xkms.SignerByID(ctx, kid)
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
// RotateKey created. A version above the key's current version, or one this
// backend does not own as keyID's version, is ErrKeyNotFound.
func (kb *XKMSBackend) ExportPublicKeyVersion(ctx context.Context, keyID string, version int) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.ExportPublicKeyVersion", keyID); err != nil {
		return nil, err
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

	signer, err := kb.ownedXKMSVersionSigner(ctx, keyID, version, meta.Algorithm)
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

// xkmsKeyAttributes is algorithmToKeyAttributes with CN set to the key's
// go-xkms name, for attributes handed straight to go-xkms.
func (kb *XKMSBackend) xkmsKeyAttributes(keyID, algorithm string) *kctypes.KeyAttributes {
	attrs := kb.algorithmToKeyAttributes(keyID, algorithm)
	attrs.CN = xkmsKeyName(keyID)
	return attrs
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
