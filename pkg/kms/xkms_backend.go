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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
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

	// registry is the durable key registry (guarded by mu). This backend
	// writes one kind of record to it: each key's version record, its
	// highest rotated version. Ownership of encoded names is proved by the
	// keyNames records, not by the registry; DeleteKey only removes a
	// registry owner record (ownerRecordKey) that it finds. With no
	// registry (unit tests), versions are inferred from the contiguous
	// stored run keyID_v2..vN.
	registry interfaces.KVStore

	// versionRecordMu serializes RotateKey's version-record write with
	// migrateVersionRecord's, so a migration never overwrites a rotation's
	// record on this node.
	versionRecordMu sync.Mutex

	// storeMu orders this backend's full listings of the key store against
	// its own writes to that store. The file key store's listing walks the
	// whole store and fails when a write renames or removes a file mid-walk,
	// so each full listing holds storeMu exclusively and each write holds it
	// shared. It is a leaf lock: nothing is locked or called back while it
	// is held.
	storeMu sync.RWMutex
}

// SetKeyRegistry sets the durable key registry that records each key's
// rotated version.
func (kb *XKMSBackend) SetKeyRegistry(kv interfaces.KVStore) {
	kb.mu.Lock()
	kb.registry = kv
	kb.mu.Unlock()
}

// XKMSBackendConfig configures the XKMSBackend.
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

	if err := kb.refuseVersionName(ctx, attrs.CN); err != nil {
		return nil, fmt.Errorf("%w: key ID %q names a version of an existing key", ErrInvalidKeyID, attrs.CN)
	}

	if err := kb.refuseHidingName(ctx, attrs.CN); err != nil {
		return nil, err
	}

	// The caller's attrs and the metadata keep the quicbaas key ID; go-xkms
	// sees the encoded name (xattrs below), and main's ownership claim
	// (claimXKMSKey) records who owns it.
	keyID := attrs.CN
	backendAttrs := *attrs
	if backendAttrs.StoreType == "" {
		backendAttrs.StoreType = kctypes.StoreType(string(kb.backendType))
	}
	attrs = &backendAttrs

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
		// Generate symmetric key
		err := kb.storeWrite(func() error {
			_, genErr := xkms.GenerateSymmetricKey(ctx, string(kb.backendType), &xattrs)
			return genErr
		})
		if err != nil {
			return nil, api.NewSymmetricKeyGenerationError("XKMSBackend.CreateKey", err)
		}
	} else {
		// Generate asymmetric key
		err := kb.storeWrite(func() error {
			_, genErr := xkms.GenerateKeyWithBackend(ctx, string(kb.backendType), &xattrs)
			return genErr
		})
		if err != nil {
			return nil, api.NewAsymmetricKeyGenerationError("XKMSBackend.CreateKey", err)
		}
	}
	if err := kb.recordXKMSKeyExportable(ctx, &xattrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, &xattrs, err)
	}
	if err := kb.claimXKMSKey(ctx, &xattrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, &xattrs, err)
	}

	// Build metadata
	now := time.Now()
	algorithm := kb.attrsToAlgorithmString(attrs)
	meta := &KeyMetadata{
		KeyID:      keyID,
		Name:       keyID,
		Algorithm:  algorithm,
		State:      KeyStateEnabled,
		Version:    1,
		Exportable: attrs.Exportable,
		Created:    now,
		Updated:    now,
	}

	// Cache metadata
	kb.mu.Lock()
	kb.metadata[keyID] = meta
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

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
		return nil, fmt.Errorf("%w: key ID %q names a version of an existing key", ErrInvalidKeyID, keyID)
	}

	if err := kb.refuseHidingName(ctx, keyID); err != nil {
		return nil, err
	}

	if len(material) == 0 {
		return nil, ErrKeyMaterialEmpty
	}

	// Build key attributes for the imported key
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
	}

	if err := kb.storeWrite(func() error {
		return xkms.ImportKeyMaterial(ctx, string(kb.backendType), attrs, material)
	}); err != nil {
		return nil, api.NewKeyImportError("XKMSBackend.ImportKey", kind, err)
	}
	if err := kb.recordXKMSKeyExportable(ctx, attrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, attrs, err)
	}
	if err := kb.claimXKMSKey(ctx, attrs); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, attrs, err)
	}

	// Build metadata
	now := time.Now()
	meta := &KeyMetadata{
		KeyID:     keyID,
		Algorithm: algorithm,
		State:     KeyStateEnabled,
		Version:   1,
		Created:   now,
		Updated:   now,
	}

	// Extract options if provided
	if options != nil {
		if desc, ok := options["description"].(string); ok {
			meta.Description = desc
		}
		if exp, ok := options["exportable"].(bool); ok {
			meta.Exportable = exp
		}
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
			if alg == AlgAES256GCM {
				symmetric = append([]xkmsKeyProbe{p}, symmetric...)
			} else {
				symmetric = append(symmetric, p)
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
// KeyExportable reports whether keyID may be exported, from the
// exportability record this backend wrote when it generated or imported the
// key (see xkmsKeyExportableRecordPrefix for why go-xkms cannot answer). The
// record is persisted with the ownership records, so the answer does not
// depend on the metadata cache and survives a restart. A key with no record
// (one written before the record existed) is answered from go-xkms's key
// listing. It returns ErrKeyNotFound when the key does not resolve.
func (kb *XKMSBackend) KeyExportable(ctx context.Context, keyID string) (bool, error) {
	if !kb.IsAvailable(ctx) {
		return false, ErrBackendNotReady
	}
	if keyID == "" {
		return false, ErrKeyIDEmpty
	}
	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return false, err
	}
	identity := kb.xkmsKeyIdentity(kb.xkmsKeyAttributes(keyID, meta.Algorithm))
	exportable, found, err := kb.readXKMSKeyExportable(ctx, identity)
	if err != nil {
		return false, err
	}
	if found {
		return exportable, nil
	}
	return kb.listedKeyExportable(ctx, keyID)
}

// listedKeyExportable answers KeyExportable from go-xkms's key listing, for a
// key that has no exportability record.
func (kb *XKMSBackend) listedKeyExportable(ctx context.Context, keyID string) (bool, error) {
	records, err := kb.storeList(ctx, xkms.ListKeys)
	if err != nil {
		return false, fmt.Errorf("XKMSBackend.KeyExportable: list keys: %w", err)
	}
	name := xkmsKeyName(keyID)
	for _, rec := range records {
		if rec != nil && rec.CN == name {
			return rec.Exportable, nil
		}
	}
	return false, ErrKeyNotFound
}

func (kb *XKMSBackend) GetKeyMetadata(ctx context.Context, keyID string) (*KeyMetadata, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.GetKeyMetadata", keyID); err != nil {
		return nil, err
	}

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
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

	// The current version is the one recorded at rotation (with a registry),
	// else the last of the contiguous rotated versions keyID_v2, keyID_v3, ...
	// that go-xkms stores: an ordinary key such as report_v2026 is not a
	// version of report. A failed read leaves the version unknown, so nothing
	// is cached and the caller sees the error.
	version, err := kb.storedVersionFor(ctx, keyID, foundAlgorithm)
	if err != nil {
		return nil, err
	}
	// Without a registry an asymmetric key's run is also capped at the
	// versions RotateKey claimed with this key as their parent, so an
	// independent key named like a version is never taken as one. This only
	// narrows: no stored version is adopted.
	if kb.keyRegistry() == nil && !kb.isSymmetricAlgorithm(foundAlgorithm) && version > 1 {
		owned, err := kb.recoverXKMSKeyVersion(ctx, keyID, foundAlgorithm)
		if err != nil {
			return nil, err
		}
		if owned < version {
			version = owned
		}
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

// CurrentVersion returns keyID's current version as recorded in durable
// storage (the key registry's version record, else the rotated versions
// go-xkms stores), not this node's cached metadata, which another node's
// rotation does not invalidate. The cached metadata is brought up to date
// with it. A key that does not exist is ErrKeyNotFound.
func (kb *XKMSBackend) CurrentVersion(ctx context.Context, keyID string) (int, error) {
	if _, err := kb.GetKeyMetadata(ctx, keyID); err != nil {
		return 0, err
	}
	version, err := kb.storedVersion(ctx, keyID)
	if err != nil {
		return 0, err
	}
	// A key's versions only grow. The durable read above ran without kb.mu,
	// so a version lower than the cached one is a read taken before a
	// rotation this backend has since recorded: it neither lowers the cache
	// nor is returned, or the rotation would be rolled back.
	kb.mu.Lock()
	defer kb.mu.Unlock()
	if meta, ok := kb.metadata[keyID]; ok {
		if meta.Version > version {
			return meta.Version, nil
		}
		if meta.Version < version {
			refreshed := *meta
			refreshed.Version = version
			refreshed.Updated = time.Now()
			kb.metadata[keyID] = &refreshed
		}
	}
	return version, nil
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
	keys, err := kb.storeList(ctx, listXKMSKeys)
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
		keyID := keyIDFromXKMSName(attrs.CN)
		// go-xkms may list several keys under one name (another writer's
		// key beside this backend's); the key ID is listed once.
		if seen[keyID] {
			continue
		}
		// A listing may carry no algorithm (a freshly started node lists a
		// symmetric key without one), so its identity is unknown: retry the
		// ownership check for each identity the key can have, as
		// GetKeyMetadata does after a restart.
		if !owned {
			for _, p := range kb.xkmsKeyProbes(ctx, keyID) {
				owned, err = kb.ownsXKMSKey(ctx, attrs.CN, p.kid, p.symmetric)
				if err != nil {
					return nil, "", err
				}
				if owned {
					break
				}
			}
		}
		if !owned {
			continue
		}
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

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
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

	// A key already holding the new version's name, or the next one, would be
	// overwritten or adopted into the rotated run: refuse the rotation.
	stored, err := kb.listStoredKeyIDs(ctx, keyID+"_v")
	if err != nil {
		return nil, err
	}
	for _, taken := range []int{newVersion, newVersion + 1} {
		if _, ok := stored[kb.buildVersionedKeyID(keyID, taken)]; ok {
			return nil, ErrVersionNameTaken
		}
	}

	// Build attributes for the new versioned key
	versionedKeyID := kb.buildVersionedKeyID(keyID, newVersion)
	if err := checkXKMSKeyName(versionedKeyID); err != nil {
		return nil, err
	}
	attrs := kb.xkmsKeyAttributes(versionedKeyID, meta.Algorithm)
	if err := kb.checkXKMSKeyStorage(attrs); err != nil {
		return nil, err
	}

	// Generate new key with versioned ID
	// This backend's own version scheme (see the method comment).
	if kb.isSymmetricAlgorithm(meta.Algorithm) {
		err := kb.storeWrite(func() error {
			_, genErr := xkms.GenerateSymmetricKey(ctx, string(kb.backendType), attrs)
			return genErr
		})
		if err != nil {
			return nil, api.NewKeyVersionGenerationError("XKMSBackend.RotateKey", err)
		}
	} else {
		err := kb.storeWrite(func() error {
			_, genErr := xkms.GenerateKeyWithBackend(ctx, string(kb.backendType), attrs)
			return genErr
		})
		if err != nil {
			return nil, api.NewKeyVersionGenerationError("XKMSBackend.RotateKey", err)
		}
	}
	if err := kb.claimXKMSKeyAs(ctx, attrs, keyID); err != nil {
		return nil, kb.rollbackUnclaimedXKMSKey(ctx, attrs, err)
	}

	// Record the new version. An unrecorded version is not one of keyID's
	// versions, so on failure it is removed and the rotation fails.
	if reg := kb.keyRegistry(); reg != nil {
		kb.versionRecordMu.Lock()
		err := reg.Put(ctx, kb.versionRecordKey(keyID), []byte(strconv.Itoa(newVersion)))
		kb.versionRecordMu.Unlock()
		if err != nil {
			recordErr := fmt.Errorf("xkms key registry: record version %d of %q: %w", newVersion, keyID, err)
			return nil, kb.rollbackUnrecordedXKMSVersion(ctx, attrs, recordErr)
		}
	}

	// Update cached metadata
	kb.mu.Lock()
	defer kb.mu.Unlock()

	now := time.Now()
	// Re-fetch metadata in case it was updated between RUnlock and Lock
	latest, ok := kb.metadata[keyID]
	if !ok {
		latest = &KeyMetadata{
			KeyID:   keyID,
			State:   KeyStateEnabled,
			Version: 1,
			Created: now,
		}
	}

	latest.Version = newVersion
	latest.Updated = now

	kb.metadata[keyID] = latest

	// The caller gets a snapshot; the cached record stays behind the lock.
	result := *latest
	return &result, nil
}

// rollbackUnrecordedXKMSVersion removes a rotated version whose version record
// could not be written: it deletes the key from this backend and releases its
// ownership claim, so a leftover version does not block later rotations. It
// returns recordErr joined with any delete or release failure.
func (kb *XKMSBackend) rollbackUnrecordedXKMSVersion(ctx context.Context, attrs *kctypes.KeyAttributes, recordErr error) error {
	// The record write can fail because the request's context ended; the
	// cleanup must still run, bounded on its own.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), xkmsRollbackTimeout)
	defer cancel()
	// go-xkms resolves the backend from attrs.Backend and falls back to its
	// default backend; delete from the backend that created the key.
	cleanup := *attrs
	cleanup.Backend = string(kb.backendType)
	errs := []error{recordErr}
	if err := kb.storeWrite(func() error { return deleteXKMSKey(cleanupCtx, &cleanup) }); err != nil &&
		!stderrors.Is(err, xkms.ErrKeyNotFound) && !stderrors.Is(err, kctypes.ErrBackendKeyNotFound) {
		errs = append(errs, fmt.Errorf("xkms: roll back version %q: delete: %w", attrs.CN, err))
	}
	if _, err := kb.releaseXKMSKey(cleanupCtx, attrs); err != nil && !stderrors.Is(err, ErrKeyNotFound) {
		errs = append(errs, fmt.Errorf("xkms: roll back version %q: release claim: %w", attrs.CN, err))
	}
	return stderrors.Join(errs...)
}

// buildVersionedKeyID creates a versioned key identifier.
// Format: "keyID_vN" where N is the version number.
// Note: We use "_" as separator because go-xkms validation only allows
// alphanumeric characters plus - and _ in key names.
func (kb *XKMSBackend) buildVersionedKeyID(keyID string, version int) string {
	return fmt.Sprintf("%s_v%d", keyID, version)
}

// versionNameBase returns the base key ID of a name of the form
// <base>_v<digits> (the name buildVersionedKeyID gives version N of key
// <base>), and false for any other ID.
func versionNameBase(keyID string) (string, bool) {
	idx := strings.LastIndex(keyID, "_v")
	if idx <= 0 {
		return "", false
	}
	digits := keyID[idx+2:]
	if digits == "" {
		return "", false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	base := keyID[:idx]
	if strings.HasSuffix(base, "/") {
		return "", false
	}
	return base, true
}

// refuseVersionName returns ErrKeyNotFound when keyID names a version of an
// existing key (<base>_v<digits> with <base> a key in the same scope). A
// version is stored by go-xkms under that name, but it is never a public key
// ID: callers address the parent key, so policy is always checked against
// the parent key ID. An ID of that form whose base does not exist is an
// ordinary key.
func (kb *XKMSBackend) refuseVersionName(ctx context.Context, keyID string) error {
	base, ok := versionNameBase(keyID)
	if !ok {
		return nil
	}
	n, err := strconv.Atoi(keyID[len(base)+len("_v"):])
	if err != nil || n < 2 || keyID != kb.buildVersionedKeyID(base, n) {
		// Rotation writes no such name, so keyID is an ordinary key.
		return nil
	}
	_, err = kb.GetKeyMetadata(ctx, base)
	switch {
	case err == nil:
	case stderrors.Is(err, ErrKeyNotFound):
		// The base is not a key, so keyID is an ordinary key.
		return nil
	default:
		// Fail closed: the lookup could not tell whether base is a key.
		return err
	}
	// Only base's versions base_v2..base_vk recorded at rotation (with a
	// registry) or the contiguous stored run (without one) are rotation
	// output; any other name is an ordinary key.
	current, err := kb.storedVersion(ctx, base)
	if err != nil {
		return err
	}
	if n <= current {
		return ErrKeyNotFound
	}
	return nil
}

// highestContiguousVersion returns the last version of keyID's contiguous
// rotated run keyID_v2, keyID_v3, ... in stored, or 1 when keyID_v2 is not
// stored. Walking up from 2 rather than taking the largest suffix keeps an
// ordinary key such as report_v2026 out of report's versions.
func (kb *XKMSBackend) highestContiguousVersion(stored map[string]struct{}, keyID string) int {
	version := 1
	for {
		if _, ok := stored[kb.buildVersionedKeyID(keyID, version+1)]; !ok {
			return version
		}
		version++
	}
}

// keyRegistry returns the durable key registry, or nil when none is set.
func (kb *XKMSBackend) keyRegistry() interfaces.KVStore {
	kb.mu.RLock()
	defer kb.mu.RUnlock()
	return kb.registry
}

// ownerRecordKey is the registry key of an owner record for a stored xkms
// name. This backend writes no such record; DeleteKey removes one under a
// deleted key's encoded name if it exists.
func (kb *XKMSBackend) ownerRecordKey(name string) string {
	return fmt.Sprintf("kms:xkms:owner:%s:%s", kb.backendType, name)
}

// versionRecordKey is the registry key holding keyID's highest rotated
// version, in decimal.
func (kb *XKMSBackend) versionRecordKey(keyID string) string {
	return fmt.Sprintf("kms:xkms:version:%s:%s", kb.backendType, keyID)
}

// readRegistryRecord reads a registry record; ok is false when it is absent.
func readRegistryRecord(ctx context.Context, reg interfaces.KVStore, key string) (string, bool, error) {
	data, err := reg.Get(ctx, key)
	if err != nil {
		if qberrors.IsNotFound(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("xkms key registry: read %q: %w", key, err)
	}
	if len(data) == 0 {
		return "", false, nil
	}
	return string(data), true, nil
}

// storedVersion is keyID's highest version held in go-xkms. With a registry
// it is the version recorded at rotation; a key without a record, which may
// have been rotated before versions were recorded, is migrated once from the
// versions it owns (see migrateVersionRecord). Without a registry it is the
// contiguous stored run keyID_v2..vN. The algorithm for the migration's
// ownership check comes from keyID's cached metadata.
func (kb *XKMSBackend) storedVersion(ctx context.Context, keyID string) (int, error) {
	kb.mu.RLock()
	algorithm := ""
	if cached, ok := kb.metadata[keyID]; ok {
		algorithm = cached.Algorithm
	}
	kb.mu.RUnlock()
	return kb.storedVersionFor(ctx, keyID, algorithm)
}

// storedVersionFor is storedVersion for a key of the given algorithm, for a
// caller that knows it before keyID's metadata is cached. With a registry, a
// key without a version record is migrated (see migrateVersionRecord).
func (kb *XKMSBackend) storedVersionFor(ctx context.Context, keyID, algorithm string) (int, error) {
	if reg := kb.keyRegistry(); reg != nil {
		n, ok, err := kb.readVersionRecord(ctx, reg, keyID)
		if err != nil {
			return 0, err
		}
		if !ok {
			return kb.migrateVersionRecord(ctx, reg, keyID, algorithm)
		}
		return n, nil
	}
	stored, err := kb.listStoredKeyIDs(ctx, keyID+"_v")
	if err != nil {
		return 0, err
	}
	return kb.highestContiguousVersion(stored, keyID), nil
}

// migrateVersionRecord gives a key rotated before the registry recorded
// versions its version record. RotateKey without a registry wrote keyID_vN
// and claimed it as keyID's version, but recorded nothing, so a key without
// a record may still have been rotated. Its version is the contiguous stored
// run keyID_v2..vN, cut at the first version this backend does not own as
// keyID's version: a stored key that only looks like a version (claimed
// standalone, or as another key's version) is never adopted. A run of more
// than version 1 is recorded once, never over a record a rotation wrote in
// the meantime; a key with no owned versions is version 1 and nothing is
// written. Without the key's algorithm ownership cannot be checked, so the
// key reports version 1 and nothing is written.
func (kb *XKMSBackend) migrateVersionRecord(ctx context.Context, reg interfaces.KVStore, keyID, algorithm string) (int, error) {
	if algorithm == "" {
		return 1, nil
	}
	stored, err := kb.listStoredKeyIDs(ctx, keyID+"_v")
	if err != nil {
		return 0, err
	}
	run := kb.highestContiguousVersion(stored, keyID)
	owned := 1
	for n := 2; n <= run; n++ {
		err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, n, algorithm)
		if stderrors.Is(err, ErrKeyNotFound) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("xkms key registry: migrate version %d of %q: %w", n, keyID, err)
		}
		owned = n
	}
	if owned == 1 {
		return 1, nil
	}

	// A rotation records its version under versionRecordMu: on this node
	// the migrated record is written only while no record exists. A store
	// with a guarded insert also keeps another node's record.
	kb.versionRecordMu.Lock()
	defer kb.versionRecordMu.Unlock()
	n, found, err := kb.readVersionRecord(ctx, reg, keyID)
	if err != nil {
		return 0, err
	}
	if found {
		return n, nil
	}
	value := []byte(strconv.Itoa(owned))
	if guarded, ok := reg.(interface {
		PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	}); ok {
		inserted, err := guarded.PutIfAbsent(ctx, kb.versionRecordKey(keyID), value)
		if err != nil {
			return 0, fmt.Errorf("xkms key registry: record migrated version %d of %q: %w", owned, keyID, err)
		}
		if inserted {
			return owned, nil
		}
		n, found, err := kb.readVersionRecord(ctx, reg, keyID)
		if err != nil {
			return 0, err
		}
		if !found {
			return 0, fmt.Errorf("xkms key registry: version record of %q vanished after a lost insert", keyID)
		}
		return n, nil
	}
	if err := reg.Put(ctx, kb.versionRecordKey(keyID), value); err != nil {
		return 0, fmt.Errorf("xkms key registry: record migrated version %d of %q: %w", owned, keyID, err)
	}
	return owned, nil
}

// readVersionRecord reads keyID's durable version record, reporting whether
// one exists. A record that is not a positive integer is an error.
func (kb *XKMSBackend) readVersionRecord(ctx context.Context, reg interfaces.KVStore, keyID string) (int, bool, error) {
	v, ok, err := readRegistryRecord(ctx, reg, kb.versionRecordKey(keyID))
	if err != nil || !ok {
		return 0, false, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, false, fmt.Errorf("xkms key registry: version record of %q is not a positive integer: %q", keyID, v)
	}
	return n, true, nil
}

// refuseHidingName refuses to create keyID when an ordinary key already
// exists whose name refuseVersionName would read as a version of keyID: once
// keyID exists, that key would be unreachable. When keyID itself already
// exists, the caller's own "already exists" result stands and nothing is
// checked here.
func (kb *XKMSBackend) refuseHidingName(ctx context.Context, keyID string) error {
	if _, err := kb.GetKeyMetadata(ctx, keyID); err == nil {
		return nil
	}
	id, err := kb.conflictingVersionKeys(ctx, keyID)
	if err != nil {
		return err
	}
	if id != "" {
		return fmt.Errorf("%w: key ID %q would hide existing key %q", ErrInvalidKeyID, keyID, id)
	}
	return nil
}

// conflictingVersionKeys returns the first existing key whose name reads as a
// version of keyID (keyID_v<digits>), or "" when there is none. A list error
// is returned, so the caller fails closed.
func (kb *XKMSBackend) conflictingVersionKeys(ctx context.Context, keyID string) (string, error) {
	// The stored listing, not ListKeys: ListKeys falls back to the cache when go-xkms cannot list, and a restarted node's cache misses keys that exist.
	ids, err := kb.listStoredKeyIDs(ctx, keyID+"_v")
	if err != nil {
		return "", err
	}
	conflicts := make([]string, 0, len(ids))
	for id := range ids {
		if base, ok := versionNameBase(id); ok && base == keyID {
			conflicts = append(conflicts, id)
		}
	}
	if len(conflicts) == 0 {
		return "", nil
	}
	sort.Strings(conflicts)
	return conflicts[0], nil
}

// listXKMSKeys is go-xkms's key listing; a package variable so tests can make it fail.
var listXKMSKeys = xkms.ListKeys

// deleteXKMSKey is go-xkms's key deletion; a package variable so tests can make it fail.
var deleteXKMSKey = xkms.DeleteKey

// storeWrite runs write, one write of this backend to its key store, while
// holding storeMu shared, so no full listing of the store runs beside it.
func (kb *XKMSBackend) storeWrite(write func() error) error {
	kb.storeMu.RLock()
	defer kb.storeMu.RUnlock()
	return write()
}

// storeList runs list, a full listing of this backend's key store, while
// holding storeMu exclusively, so none of this backend's writes renames or
// removes a file while the listing walks the store.
func (kb *XKMSBackend) storeList(ctx context.Context, list func(context.Context, ...string) ([]*kctypes.KeyAttributes, error)) ([]*kctypes.KeyAttributes, error) {
	kb.storeMu.Lock()
	defer kb.storeMu.Unlock()
	return list(ctx, string(kb.backendType))
}

// listStoredKeyIDs returns the QuicBaaS key IDs go-xkms stores under this backend whose ID starts with prefix.
// It never consults the metadata cache, and returns go-xkms's listing error unchanged.
func (kb *XKMSBackend) listStoredKeyIDs(ctx context.Context, prefix string) (map[string]struct{}, error) {
	keys, err := kb.storeList(ctx, listXKMSKeys)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(keys))
	for _, attrs := range keys {
		if attrs == nil {
			continue
		}
		// Filter on the decoded ID: a tenant-scoped name is stored hex-encoded.
		keyID := keyIDFromXKMSName(attrs.CN)
		if prefix != "" && !strings.HasPrefix(keyID, prefix) {
			continue
		}
		ids[keyID] = struct{}{}
	}
	return ids, nil
}

// checkOwnedXKMSKey refuses a standalone key identity, derived from keyID and
// algorithm taken from cached metadata, that this backend does not own as a
// key of its own. Cached metadata outlives the material it describes, so the
// key must be one this backend wrote and whose ownership proof still
// verifies; native material stored under that name is not this key, and a
// rotated version is not a standalone key (see checkOwnedXKMSKeyVersion). It
// returns ErrKeyNotFound when the key is not owned, and an ownership read
// error unchanged.
func (kb *XKMSBackend) checkOwnedXKMSKey(ctx context.Context, keyID, algorithm string) error {
	attrs := kb.xkmsKeyAttributes(keyID, algorithm)
	owned, err := kb.ownsXKMSKey(ctx, attrs.CN, kb.xkmsKeyIdentity(attrs), kb.isSymmetricAlgorithm(algorithm))
	if err != nil {
		return err
	}
	if !owned {
		return ErrKeyNotFound
	}
	return nil
}

// checkOwnedXKMSKeyVersion refuses version of keyID unless this backend wrote
// it as keyID's version. The version a ciphertext names is caller input, so
// the version key must be one whose ownership record names keyID as its
// parent and whose proof still verifies. A key under the versioned name that
// was claimed standalone, or as another key's version, is not used. It
// returns ErrKeyNotFound when the version is not owned, and an ownership read
// error unchanged.
func (kb *XKMSBackend) checkOwnedXKMSKeyVersion(ctx context.Context, keyID string, version int, algorithm string) error {
	attrs := kb.xkmsKeyAttributes(kb.buildVersionedKeyID(keyID, version), algorithm)
	owned, err := kb.ownsXKMSKeyAs(ctx, attrs.CN, kb.xkmsKeyIdentity(attrs), kb.isSymmetricAlgorithm(algorithm), keyID)
	if err != nil {
		return err
	}
	if !owned {
		return ErrKeyNotFound
	}
	return nil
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
		if err := kb.storeWrite(func() error { return xkms.DeleteKey(ctx, &del) }); err != nil &&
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

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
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

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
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

	if err := kb.refuseVersionName(ctx, keyID); err != nil {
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
			// completes after a restart too, and so is the registry cleanup
			// of an earlier deletion left undone.
			return kb.finishInterruptedDelete(ctx, keyID)
		}
	}

	name, err := xkmsKeyNameChecked(keyID)
	if err != nil {
		return err
	}

	// Delete every rotated version first. A version left behind would
	// outlive its base and, once the base is gone, refuseVersionName would
	// no longer hide it: it would read as an ordinary key without a policy.
	// The versions are v2..vk, k recorded at rotation (with a registry) or
	// else the contiguous run read from go-xkms's stored listing; the cached
	// meta.Version is not used, since after a restart the uncached metadata
	// may not know every version. A <keyID>_v<N> outside them (an independent key, or a version stranded by an
	// out-of-band gap) is kept as an ordinary key. The run is deleted
	// highest first, so a partial failure leaves a contiguous v2..vj that
	// GetKeyMetadata's version walk and a retry still read.
	algorithm := ""
	if meta != nil {
		algorithm = meta.Algorithm
	}
	current, err := kb.storedVersion(ctx, keyID)
	if err != nil {
		return err
	}
	for n := current; n > 1; n-- {
		versionedID := kb.buildVersionedKeyID(keyID, n)
		var versionAttrs *kctypes.KeyAttributes
		if algorithm != "" {
			if err := checkXKMSKeyName(versionedID); err != nil {
				return err
			}
			versionAttrs = kb.xkmsKeyAttributes(versionedID, algorithm)
		} else {
			versionName, err := xkmsKeyNameChecked(versionedID)
			if err != nil {
				return err
			}
			versionAttrs = &kctypes.KeyAttributes{
				CN:                 versionName,
				StoreType:          kctypes.StoreType(string(kb.backendType)),
				KeyType:            kctypes.KeyTypeEncryption,
				SymmetricAlgorithm: kctypes.SymmetricAES256GCM,
			}
		}
		// As for the base key below: go-xkms resolves the backend from
		// attrs.Backend, so delete from this backend.
		versionAttrs.Backend = string(kb.backendType)
		if err := kb.storeWrite(func() error { return deleteXKMSKey(ctx, versionAttrs) }); err != nil {
			// The go-xkms backend reports a missing key with its own
			// sentinel, which pkg/xkms passes through untranslated.
			if stderrors.Is(err, xkms.ErrKeyNotFound) || stderrors.Is(err, kctypes.ErrBackendKeyNotFound) {
				continue
			}
			return api.NewKeyDeletionError("XKMSBackend.DeleteKey", err)
		}
	}

	// Build key attributes for deletion
	// Use DeleteKey(attrs) instead of DeleteKeyByID(kid) to avoid
	// key ID format validation issues with algorithms like ChaCha20-Poly1305
	var attrs *kctypes.KeyAttributes
	if meta != nil && meta.Algorithm != "" {
		attrs = kb.xkmsKeyAttributes(keyID, meta.Algorithm)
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
			KeyType:            kctypes.KeyTypeEncryption,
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
	del := *attrs
	del.Backend = string(kb.backendType)
	if err := kb.storeWrite(func() error { return xkms.DeleteKey(ctx, &del) }); err != nil {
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

	kb.dropCachedMetadata(keyID)
	return kb.deleteRegistryRecords(ctx, keyID, name)
}

// dropCachedMetadata removes keyID's cached metadata. Once its key material is
// gone the cache must not outlive it, whether or not the registry cleanup that
// follows succeeds: a key recreated under the ID starts from version 1.
func (kb *XKMSBackend) dropCachedMetadata(keyID string) {
	kb.mu.Lock()
	delete(kb.metadata, keyID)
	kb.mu.Unlock()
}

// deleteRegistryRecords drops a deleted key's version record and then, for an
// encoded name, any registry owner record stored under that name. A failure is
// returned; a retried DeleteKey resumes it (resumeRegistryCleanup).
func (kb *XKMSBackend) deleteRegistryRecords(ctx context.Context, keyID, name string) error {
	reg := kb.keyRegistry()
	if reg == nil {
		return nil
	}
	if err := reg.Delete(ctx, kb.versionRecordKey(keyID)); err != nil && !qberrors.IsNotFound(err) {
		return fmt.Errorf("xkms key registry: delete version record of %q: %w", keyID, err)
	}
	if name != keyID {
		if err := reg.Delete(ctx, kb.ownerRecordKey(name)); err != nil && !qberrors.IsNotFound(err) {
			return fmt.Errorf("xkms key registry: delete owner record of %q: %w", keyID, err)
		}
	}
	return nil
}

// finishInterruptedDelete completes a DeleteKey whose key material is
// already gone: it releases ownership records left by a delete whose release
// failed (releaseStaleXKMSKeyRecords) and drops the registry records left by
// a delete whose registry cleanup failed (resumeRegistryCleanup). It returns
// ErrKeyNotFound only when neither left anything behind.
func (kb *XKMSBackend) finishInterruptedDelete(ctx context.Context, keyID string) error {
	relErr := kb.releaseStaleXKMSKeyRecords(ctx, keyID)
	if relErr != nil && !stderrors.Is(relErr, ErrKeyNotFound) {
		return relErr
	}
	regErr := kb.resumeRegistryCleanup(ctx, keyID)
	if regErr == nil || (relErr == nil && stderrors.Is(regErr, ErrKeyNotFound)) {
		return nil
	}
	return regErr
}

// releaseStaleXKMSKeyRecords drops the ownership records of keyID's encoded
// name whose material is confirmed absent: the record of a delete whose
// release failed. A record is released only after its material is confirmed
// absent; a record whose material is present stays, and a material read error
// is returned. It returns ErrKeyNotFound when no record was released, and for
// a literal name.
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

// resumeRegistryCleanup completes the deletion of a key whose base key material
// is already gone: an earlier DeleteKey deleted the material and then failed to
// drop its registry records. With a version record (or a registry owner
// record under its encoded name) left, it drops the cache and the records, and
// the deletion succeeds; with neither the key does not exist.
func (kb *XKMSBackend) resumeRegistryCleanup(ctx context.Context, keyID string) error {
	reg := kb.keyRegistry()
	if reg == nil {
		kb.dropCachedMetadata(keyID)
		return ErrKeyNotFound
	}
	name, err := xkmsKeyNameChecked(keyID)
	if err != nil {
		return err
	}
	_, leftover, err := readRegistryRecord(ctx, reg, kb.versionRecordKey(keyID))
	if err != nil {
		return err
	}
	if !leftover && name != keyID {
		_, leftover, err = readRegistryRecord(ctx, reg, kb.ownerRecordKey(name))
		if err != nil {
			return err
		}
	}
	kb.dropCachedMetadata(keyID)
	if !leftover {
		return ErrKeyNotFound
	}
	return kb.deleteRegistryRecords(ctx, keyID, name)
}

// formatKeyID returns the key ID as stored.
// Keys are stored using attrs.CN during generation, so we should use the same ID for lookup.
func (kb *XKMSBackend) formatKeyID(keyID string) string {
	// Use keyID directly - it matches the attrs.CN used during key generation.
	// Do NOT add any prefixes as that would cause key lookup to fail.
	return keyID
}

// xkmsKeyNameChecked is xkmsKeyName for a key ID about to be stored or
// resolved: it refuses an ID whose stored name go-xkms would refuse
// (checkXKMSKeyName).
func xkmsKeyNameChecked(keyID string) (string, error) {
	if err := checkXKMSKeyName(keyID); err != nil {
		return "", err
	}
	return xkmsKeyName(keyID), nil
}

// buildFullKeyID constructs the full key ID format expected by go-xkms for crypto operations.
// Format: "backend:type:algo:keyname" (e.g., "software:encryption:aes256-gcm:my-key").
func (kb *XKMSBackend) buildFullKeyID(keyID string, algorithm string) string {
	// Map algorithm to go-xkms format
	algoFormat := kb.algorithmToKeyIDFormat(algorithm)
	return fmt.Sprintf("%s:encryption:%s:%s", kb.backendType, algoFormat, xkmsKeyName(keyID))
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

	// GetKeyMetadata returns the shared cached pointer, which RotateKey
	// mutates under kb.mu. Copy the version and algorithm once under the
	// read lock so the key chosen and the version serialized into the blob
	// always agree.
	kb.mu.RLock()
	version := meta.Version
	algorithm := meta.Algorithm
	kb.mu.RUnlock()

	// Determine which key to use based on version
	// Version 1 is the base key
	// Version 2+ uses versioned keys (keyID:v2, keyID:v3, etc.)
	var actualKeyID string
	if version == 1 {
		actualKeyID = keyID
	} else {
		actualKeyID = kb.buildVersionedKeyID(keyID, version)
		if err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, version, algorithm); err != nil {
			return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Encrypt", err)
		}
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname"
	kid := kb.buildFullKeyID(actualKeyID, algorithm)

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
	encrypted.Metadata[keyVersionMetadataKey] = []byte(fmt.Sprintf("%d", version))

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

	// Read key version from encrypted data metadata. Encrypt always writes
	// it: a blob without one, or with one that is not a positive integer, is
	// refused, so no relabelled version can select a key outside keyID's versions.
	parsedVersion, err := encryptedKeyVersion(encrypted)
	if err != nil {
		return nil, api.NewCiphertextDeserializationError("XKMSBackend.Decrypt", err)
	}
	version := conv.ClampUint64ToInt(parsedVersion)

	// GetKeyMetadata returns the shared cached pointer, which RotateKey
	// mutates under kb.mu: copy the version and algorithm once under the
	// read lock, as Encrypt does.
	kb.mu.RLock()
	cachedVersion := meta.Version
	algorithm := meta.Algorithm
	kb.mu.RUnlock()

	if version > cachedVersion {
		// Above the cached version: accept it only inside keyID's stored
		// versions (this node's cache may be stale), never an independent
		// key that happens to be named keyID_v<N>.
		current, err := kb.storedVersion(ctx, keyID)
		if err != nil {
			return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Decrypt", err)
		}
		if version > current {
			// keyID has no such version: the key that version names does
			// not exist for keyID (ErrKeyNotFound, as main's ownership
			// check reports a forged version).
			return nil, api.NewCiphertextDeserializationError("XKMSBackend.Decrypt",
				fmt.Errorf("%w: version %d of %q: %w", ErrInvalidCiphertextKeyVersion, version, keyID, ErrKeyNotFound))
		}
	}

	// Determine which key to use based on version
	// Version 1 is the base key
	// Version 2+ uses versioned keys (keyID:v2, keyID:v3, etc.)
	var actualKeyID string
	if version == 1 {
		actualKeyID = keyID
	} else {
		actualKeyID = kb.buildVersionedKeyID(keyID, version)
		if err := kb.checkOwnedXKMSKeyVersion(ctx, keyID, version, algorithm); err != nil {
			return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.Decrypt", err)
		}
	}

	// Build the full key ID with algorithm info for go-xkms
	// Format: "backend:type:algo:keyname"
	kid := kb.buildFullKeyID(actualKeyID, algorithm)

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

	return kb.verifyDigestWithPublicKey("XKMSBackend.Verify", signer.Public(), digest, signature, algorithm)
}

// VerifyVersion verifies a pre-hashed digest against the public key of the
// given key version: version 1 is the base key, a later version the material
// RotateKey created. A version the key does not have is ErrKeyNotFound, as in
// ExportPublicKeyVersion.
func (kb *XKMSBackend) VerifyVersion(ctx context.Context, keyID string, version int, digest, signature []byte, algorithm string) (bool, error) {
	if !kb.IsAvailable(ctx) {
		return false, ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.VerifyVersion", keyID); err != nil {
		return false, err
	}

	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return false, api.NewKeyMetadataRetrievalError("XKMSBackend.VerifyVersion", err)
	}
	if version < 1 {
		return false, ErrKeyNotFound
	}
	if version > meta.Version {
		// The cached version may predate a rotation another node recorded:
		// the durable version (which refreshes the cache) decides.
		current, err := kb.CurrentVersion(ctx, keyID)
		if err != nil {
			return false, fmt.Errorf("XKMSBackend.VerifyVersion: read current version of %q: %w", keyID, err)
		}
		if version > current {
			return false, ErrKeyNotFound
		}
	}

	signer, err := kb.ownedXKMSVersionSigner(ctx, keyID, version, meta.Algorithm)
	if err != nil {
		return false, err
	}

	return kb.verifyDigestWithPublicKey("XKMSBackend.VerifyVersion", signer.Public(), digest, signature, algorithm)
}

// SignVersion signs a pre-hashed digest with the given key version: version
// 1 is the base key, a later version the material RotateKey created. A caller
// that records the version it signed with can verify later with
// VerifyVersion, after further rotations. A version the key does not have is
// ErrKeyNotFound.
func (kb *XKMSBackend) SignVersion(ctx context.Context, keyID string, version int, digest []byte, algorithm string) ([]byte, error) {
	if !kb.IsAvailable(ctx) {
		return nil, ErrBackendNotReady
	}
	if err := refuseReservedKeyName("XKMSBackend.SignVersion", keyID); err != nil {
		return nil, err
	}

	meta, err := kb.GetKeyMetadata(ctx, keyID)
	if err != nil {
		return nil, api.NewKeyMetadataRetrievalError("XKMSBackend.SignVersion", err)
	}
	if version < 1 || version > meta.Version {
		return nil, ErrKeyNotFound
	}

	signer, err := kb.ownedXKMSVersionSigner(ctx, keyID, version, meta.Algorithm)
	if err != nil {
		return nil, err
	}

	hash := kb.algorithmToHash(algorithm)
	if kb.isEd25519Algorithm(meta.Algorithm) {
		hash = crypto.Hash(0)
	}
	sig, err := signer.Sign(rand.Reader, digest, hash)
	if err != nil {
		return nil, api.NewSigningOperationError("XKMSBackend.SignVersion", err)
	}
	return sig, nil
}

// verifyDigestWithPublicKey checks a signature over an already hashed digest
// with pub, without hashing again.
func (kb *XKMSBackend) verifyDigestWithPublicKey(op string, pub crypto.PublicKey, digest, signature []byte, algorithm string) (bool, error) {
	switch pk := pub.(type) {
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
		return false, api.NewUnsupportedPublicKeyTypeError(op, fmt.Sprintf("%T", pub))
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
		KeyType:   kctypes.KeyTypeEncryption,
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
