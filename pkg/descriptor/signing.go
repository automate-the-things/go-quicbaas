package descriptor

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

// PayloadTypeBase is the DSSE payload type of a descriptor without its
// scheme parameter.
const PayloadTypeBase = "application/vnd.quicbaas.descriptor+json"

// Scheme identifies a signature scheme. It is carried in the DSSE payload
// type, `<PayloadTypeBase>; scheme=<id>`, which the DSSE PAE covers: the
// scheme is a parameter inside what is signed.
type Scheme string

// The signature schemes this build implements.
const (
	SchemeECDSAP256SHA256 Scheme = "ecdsa-p256-sha256"
	SchemeECDSAP384SHA384 Scheme = "ecdsa-p384-sha384"
	SchemeEd25519         Scheme = "ed25519"
)

// DefaultScheme is the scheme a policy with no list accepts.
const DefaultScheme = SchemeECDSAP256SHA256

// PayloadType returns the DSSE payload type that identifies scheme.
func PayloadType(scheme Scheme) string { return PayloadTypeBase + "; scheme=" + string(scheme) }

// schemeOf returns the scheme a payload type identifies.
func schemeOf(payloadType string) (Scheme, error) {
	base, params, ok := strings.Cut(payloadType, ";")
	if !ok || strings.TrimSpace(base) != PayloadTypeBase {
		return "", fmt.Errorf("payload type %q is not a descriptor with a scheme", payloadType)
	}
	name, value, ok := strings.Cut(strings.TrimSpace(params), "=")
	if !ok || name != "scheme" || value == "" {
		return "", fmt.Errorf("payload type %q names no scheme", payloadType)
	}
	return Scheme(value), nil
}

// digest returns what the scheme signs over msg and the signer options.
func digest(scheme Scheme, pub crypto.PublicKey, msg []byte) ([]byte, crypto.SignerOpts, error) {
	switch scheme {
	case SchemeECDSAP256SHA256:
		if k, ok := pub.(*ecdsa.PublicKey); ok && k.Curve == elliptic.P256() {
			sum := sha256.Sum256(msg)
			return sum[:], crypto.SHA256, nil
		}
	case SchemeECDSAP384SHA384:
		if k, ok := pub.(*ecdsa.PublicKey); ok && k.Curve == elliptic.P384() {
			sum := sha512.Sum384(msg)
			return sum[:], crypto.SHA384, nil
		}
	case SchemeEd25519:
		if _, ok := pub.(ed25519.PublicKey); ok {
			return msg, crypto.Hash(0), nil
		}
	default:
		return nil, nil, fmt.Errorf("scheme %q is not implemented", scheme)
	}
	return nil, nil, fmt.Errorf("the key does not match scheme %q", scheme)
}

// Sign signs a descriptor's bytes, as submitted, as a DSSE envelope under
// scheme with signer, whose key id is keyID.
func Sign(doc []byte, scheme Scheme, keyID string, signer crypto.Signer) (*provenance.Envelope, error) {
	if signer == nil || strings.TrimSpace(keyID) == "" {
		return nil, &SignatureError{KeyID: keyID, Reason: "a signer and a key id are required"}
	}
	if len(doc) == 0 {
		return nil, &SignatureError{KeyID: keyID, Reason: "the document is empty"}
	}
	pt := PayloadType(scheme)
	data, opts, err := digest(scheme, signer.Public(), provenance.PAE(pt, doc))
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: err.Error()}
	}
	sig, err := signer.Sign(rand.Reader, data, opts)
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: "signing failed: " + err.Error()}
	}
	payload := make([]byte, len(doc))
	copy(payload, doc)
	return &provenance.Envelope{PayloadType: pt, Payload: payload, Signatures: []provenance.Signature{{KeyID: keyID, Sig: sig}}}, nil
}

// Verifier verifies a descriptor envelope for a tenant and returns the
// document bytes it covers.
type Verifier interface {
	Verify(ctx context.Context, tenant string, env *provenance.Envelope) ([]byte, error)
}

// TenantPolicy is the signing policy of one tenant: the keys whose
// signature it accepts and the schemes it negotiates.
type TenantPolicy struct {
	// Keys maps a key id to its public key.
	Keys map[string]crypto.PublicKey
	// Schemes lists the accepted schemes; empty accepts DefaultScheme only.
	Schemes []Scheme
}

// Keyring is a Verifier over per-tenant policies. Its zero value accepts
// nothing.
type Keyring struct {
	mu       sync.RWMutex
	policies map[string]TenantPolicy
}

// SetPolicy sets the tenant's signing policy.
func (k *Keyring) SetPolicy(tenant string, p TenantPolicy) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.policies == nil {
		k.policies = map[string]TenantPolicy{}
	}
	keys := make(map[string]crypto.PublicKey, len(p.Keys))
	for id, pub := range p.Keys {
		keys[id] = pub
	}
	k.policies[tenant] = TenantPolicy{Keys: keys, Schemes: slices.Clone(p.Schemes)}
}

// Verify implements Verifier. It refuses an envelope with no signature, a
// scheme it cannot identify or the tenant's policy does not list, a key
// that is not the tenant's, and a signature that does not verify; one
// signature of a tenant key that verifies is enough.
func (k *Keyring) Verify(_ context.Context, tenant string, env *provenance.Envelope) ([]byte, error) {
	if tenant == "" {
		return nil, ErrTenant
	}
	if env == nil || len(env.Payload) == 0 {
		return nil, &SignatureError{Reason: "the document is not signed"}
	}
	if len(env.Signatures) == 0 {
		return nil, &SignatureError{Reason: provenance.ErrUnsigned.Error()}
	}
	scheme, err := schemeOf(env.PayloadType)
	if err != nil {
		return nil, &SignatureError{Reason: err.Error()}
	}
	k.mu.RLock()
	p, ok := k.policies[tenant]
	k.mu.RUnlock()
	if !ok {
		return nil, &SignatureError{Reason: fmt.Sprintf("tenant %q has no signing policy", tenant)}
	}
	allowed := p.Schemes
	if len(allowed) == 0 {
		allowed = []Scheme{DefaultScheme}
	}
	if !slices.Contains(allowed, scheme) {
		return nil, &SignatureError{Reason: fmt.Sprintf("scheme %q is outside the tenant's policy", scheme)}
	}
	pae := env.PAE()
	var last error = &SignatureError{Reason: "no signature is by a key of the tenant"}
	for _, s := range env.Signatures {
		pub, ok := p.Keys[s.KeyID]
		if !ok {
			continue
		}
		if verifyOne(scheme, pub, pae, s.Sig) {
			return env.Payload, nil
		}
		last = &SignatureError{KeyID: s.KeyID, Reason: "the signature does not verify"}
	}
	return nil, last
}

func verifyOne(scheme Scheme, pub crypto.PublicKey, msg, sig []byte) bool {
	data, _, err := digest(scheme, pub, msg)
	if err != nil {
		return false
	}
	switch p := pub.(type) {
	case ed25519.PublicKey:
		return ed25519.Verify(p, data, sig)
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(p, data, sig)
	}
	return false
}
