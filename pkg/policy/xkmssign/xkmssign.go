// Package xkmssign signs and verifies policy documents with the tenant's key
// in go-xkms. It adapts pkg/crypto's MemoryCryptoManager (which runs over
// pkg/kms and go-xkms) to policy.Signer and policy.Verifier.
//
// sdk/go/xkms has no general Sign/Verify (only a PKCS#11 sign server), so the
// tenant-key operations come from pkg/crypto, the same path the service's
// sign and verify verbs use.
package xkmssign

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// HashAlgorithm is the digest the adapter asks KeyOps to compute over the
// document payload.
const HashAlgorithm = "SHA256"

// KeyOps is the tenant-key sign and verify surface, exactly the signatures of
// pkg/crypto.MemoryCryptoManager. It is an interface so this package imports
// neither pkg/service nor a transport.
type KeyOps interface {
	Sign(ctx context.Context, keyID string, input []byte, hashAlgorithm string, preHashed bool) ([]byte, error)
	Verify(ctx context.Context, keyID string, input, signature []byte, hashAlgorithm string) (bool, error)
}

// ErrNilKeyOps is returned by New when ops is nil.
var ErrNilKeyOps = errors.New("xkmssign: key operations are required")

// KeyName is the tenant's policy-signing key name as the tenant sees it
// through its own KMS API.
func KeyName(tenant string) string { return "policy-signing-" + tenant }

// DefaultKeyFor is the KMS key ID of the tenant's policy-signing key: its
// KeyName in the tenant's own KMS namespace, tenant/<tenant>/<name>, which is
// how the KMS service scopes a non-system tenant's keys. Provisioning,
// signing and verification all use it, so the tenant can inspect and rotate
// the key through its KMS API and a platform key of the same bare name is
// never adopted. The system tenant is platform-scoped: its ID is the bare
// name.
func DefaultKeyFor(tenant string) string {
	if qrdbsdk.IsSystemTenant(tenant) {
		return KeyName(tenant)
	}
	return "tenant/" + tenant + "/" + KeyName(tenant)
}

// IsSigningKey reports whether keyID, a full KMS key ID, is the
// policy-signing key of some tenant, in any generation: under DefaultKeyFor,
// or under the bare KeyName that Verify also accepts. A generation is named
// <id>#v<n> in an envelope and <id>_v<n> in the KMS. The policy document
// service signs with it; the key and crypto services refuse it by name.
func IsSigningKey(keyID string) bool {
	keyID, _, _ = strings.Cut(keyID, "#")
	if isSigningKeyID(keyID) {
		return true
	}
	i := strings.LastIndex(keyID, kmsVersionSeparator)
	if i < 0 {
		return false
	}
	n, err := strconv.ParseUint(keyID[i+len(kmsVersionSeparator):], 10, 64)
	return err == nil && n >= 2 && isSigningKeyID(keyID[:i])
}

// kmsVersionSeparator separates a key ID from its generation in the ID the
// KMS stores a rotated generation under.
const kmsVersionSeparator = "_v"

// isSigningKeyID is IsSigningKey for a key ID that names no generation.
func isSigningKeyID(keyID string) bool {
	if rest, ok := strings.CutPrefix(keyID, "tenant/"); ok {
		tenant, name, found := strings.Cut(rest, "/")
		return found && name == KeyName(tenant)
	}
	tenant, ok := strings.CutPrefix(keyID, KeyName(""))
	return ok && tenant != ""
}

// VersionedKeyOps is KeyOps that also signs and verifies with a specific
// generation of a key, as the KMS service does after rotation. An Adapter
// over VersionedKeyOps signs with the key's current generation and records it
// in the envelope's key ID, so a re-signed document carries the rotated
// material and an older envelope still verifies with the generation it
// names.
type VersionedKeyOps interface {
	KeyOps
	CurrentKeyVersion(ctx context.Context, keyID string) (int, error)
	SignVersion(ctx context.Context, keyID string, version int, input []byte, hashAlgorithm string) ([]byte, error)
	VerifyVersion(ctx context.Context, keyID string, version int, input, signature []byte, hashAlgorithm string) (bool, error)
}

// versionSeparator separates a key ID from the generation an envelope was
// signed with. Generation 1 is written as the bare key ID, as envelopes
// were before generations were recorded.
const versionSeparator = "#v"

// VersionedKeyID is the envelope key ID of keyID's generation version.
func VersionedKeyID(keyID string, version int) string {
	if version <= 1 {
		return keyID
	}
	return keyID + versionSeparator + strconv.Itoa(version)
}

// ParseVersionedKeyID splits an envelope key ID into the key ID and the
// generation it names; a bare key ID is generation 1.
func ParseVersionedKeyID(envelopeKeyID string) (string, int, error) {
	i := strings.LastIndex(envelopeKeyID, versionSeparator)
	if i < 0 {
		return envelopeKeyID, 1, nil
	}
	digits := envelopeKeyID[i+len(versionSeparator):]
	n, err := strconv.Atoi(digits)
	if err != nil || n < 2 || strconv.Itoa(n) != digits {
		return "", 0, fmt.Errorf("xkmssign: malformed key generation in %q", envelopeKeyID)
	}
	return envelopeKeyID[:i], n, nil
}

// keyGeneration reports the generation envelopeKeyID names of the known key
// ID: 1 for the bare ID, n for ID#vn with n >= 2 in canonical form.
func keyGeneration(envelopeKeyID, known string) (int, bool) {
	if known == "" {
		return 0, false
	}
	if envelopeKeyID == known {
		return 1, true
	}
	prefix := known + versionSeparator
	if !strings.HasPrefix(envelopeKeyID, prefix) {
		return 0, false
	}
	digits := envelopeKeyID[len(prefix):]
	n, err := strconv.Atoi(digits)
	if err != nil || n < 2 || strconv.Itoa(n) != digits {
		return 0, false
	}
	return n, true
}

// Adapter is a policy.Signer and policy.Verifier over a tenant's key.
type Adapter struct {
	ops    KeyOps
	keyFor func(tenant string) string
	// previousKeyFor maps a tenant to the key ID its documents were signed
	// with before DefaultKeyFor scoped the key under the tenant (KeyName).
	// Verify still accepts it, so those documents verify without a re-sign;
	// Sign never uses it. It is nil when New is given an explicit keyFor.
	previousKeyFor func(tenant string) string
}

var (
	_ policy.Signer   = (*Adapter)(nil)
	_ policy.Verifier = (*Adapter)(nil)
)

// New returns an Adapter over ops. keyFor maps a tenant to its signing key
// ID; nil means DefaultKeyFor, and then Verify also accepts a document signed
// with the tenant's previous key ID (KeyName).
func New(ops KeyOps, keyFor func(tenant string) string) (*Adapter, error) {
	if ops == nil {
		return nil, ErrNilKeyOps
	}
	if keyFor == nil {
		return &Adapter{ops: ops, keyFor: DefaultKeyFor, previousKeyFor: KeyName}, nil
	}
	return &Adapter{ops: ops, keyFor: keyFor}, nil
}

// Sign signs payload with the tenant's key and returns that key's ID.
func (a *Adapter) Sign(ctx context.Context, tenant string, payload []byte) (string, []byte, error) {
	if tenant == "" {
		return "", nil, policy.ErrTenantRequired
	}
	keyID := a.keyFor(tenant)
	vops, ok := a.ops.(VersionedKeyOps)
	if !ok {
		sig, err := a.ops.Sign(ctx, keyID, payload, HashAlgorithm, false)
		if err != nil {
			return "", nil, fmt.Errorf("xkmssign: sign with %s: %w", keyID, err)
		}
		return keyID, sig, nil
	}
	version, err := vops.CurrentKeyVersion(ctx, keyID)
	if err != nil {
		return "", nil, fmt.Errorf("xkmssign: current version of %s: %w", keyID, err)
	}
	if version < 1 {
		version = 1
	}
	sig, err := vops.SignVersion(ctx, keyID, version, payload, HashAlgorithm)
	if err != nil {
		return "", nil, fmt.Errorf("xkmssign: sign with %s version %d: %w", keyID, version, err)
	}
	return VersionedKeyID(keyID, version), sig, nil
}

// Verify checks signature over payload with the tenant's key. A keyID other
// than the tenant's own is refused: a document signed with another tenant's
// key never verifies. The tenant's previous key ID is accepted too (see
// Adapter.previousKeyFor).
func (a *Adapter) Verify(ctx context.Context, tenant, keyID string, payload, signature []byte) error {
	if tenant == "" {
		return policy.ErrTenantRequired
	}
	// The envelope's key ID is read relative to the tenant's known key IDs,
	// so a key ID that itself contains the generation separator still
	// matches its own generation-1 envelope.
	known := []string{a.keyFor(tenant)}
	if a.previousKeyFor != nil {
		if prev := a.previousKeyFor(tenant); prev != "" {
			known = append(known, prev)
		}
	}
	base, version, matched := "", 0, false
	for _, k := range known {
		if v, ok := keyGeneration(keyID, k); ok {
			base, version, matched = k, v, true
			break
		}
	}
	if !matched {
		return fmt.Errorf("%w: key %q is not tenant %q's key", policy.ErrWrongTenant, keyID, tenant)
	}
	var ok bool
	var err error
	if vops, versioned := a.ops.(VersionedKeyOps); versioned {
		ok, err = vops.VerifyVersion(ctx, base, version, payload, signature, HashAlgorithm)
	} else if version == 1 {
		ok, err = a.ops.Verify(ctx, base, payload, signature, HashAlgorithm)
	} else {
		return fmt.Errorf("%w: key %s version %d cannot be verified without versioned key operations", policy.ErrBadSignature, base, version)
	}
	if err != nil {
		return fmt.Errorf("xkmssign: verify with %s: %w", keyID, err)
	}
	if !ok {
		return fmt.Errorf("%w: key %s", policy.ErrBadSignature, keyID)
	}
	return nil
}
