package serviceplane

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Envelope is a payload exactly as it was signed: the payload bytes are
// kept, so verification never depends on re-encoding. SignedManifest,
// SignedJob and SignedRelease are each an Envelope, and stay types of their
// own so that one is never passed where another is verified.
type Envelope struct {
	// Payload is the JSON encoding the signature covers (after the domain
	// prefix of what was signed).
	Payload []byte `json:"payload"`
	// KeyID names the signing key in the verifier's keyring.
	KeyID string `json:"key_id"`
	// Signature is the signature over the domain prefix and Payload.
	Signature []byte `json:"signature"`
}

// SignedManifest is a service manifest as signed, under ManifestDomain.
type SignedManifest Envelope

// signEnvelope signs the payload encode returns, prefixed with domain, with
// signer under keyID. It refuses a missing signer or key id before it calls
// encode, which validates what it encodes. Ed25519 signs the message; ECDSA
// signs its SHA-256 (P-256) or SHA-384 (P-384) digest.
func signEnvelope(domain, keyID string, signer crypto.Signer, encode func() ([]byte, error)) (*Envelope, error) {
	if signer == nil || strings.TrimSpace(keyID) == "" {
		return nil, fmt.Errorf("%w: a signer and a key id are required", ErrConfig)
	}
	payload, err := encode()
	if err != nil {
		return nil, err
	}
	data, opts, err := digestFor(signer.Public(), append([]byte(domain), payload...))
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: err.Error()}
	}
	sig, err := signer.Sign(rand.Reader, data, opts)
	if err != nil {
		return nil, &SignatureError{KeyID: keyID, Reason: "signing failed: " + err.Error()}
	}
	return &Envelope{Payload: payload, KeyID: keyID, Signature: sig}, nil
}

// Sign validates m and signs it with signer under keyID.
func Sign(m *Manifest, keyID string, signer crypto.Signer) (*SignedManifest, error) {
	env, err := signEnvelope(ManifestDomain, keyID, signer, func() ([]byte, error) {
		if err := m.Validate(); err != nil {
			return nil, err
		}
		msg, err := signingPayload(m)
		if err != nil {
			return nil, err
		}
		return msg[len(ManifestDomain):], nil
	})
	return (*SignedManifest)(env), err
}

// Verifier checks a signed manifest and returns the manifest it carries.
type Verifier interface {
	Verify(sm *SignedManifest) (*Manifest, error)
}

// Keyring is a Verifier over a fixed set of trusted public keys by key id.
type Keyring map[string]crypto.PublicKey

// Verify checks the signature against the key sm names, then decodes the
// payload strictly and validates it.
func (k Keyring) Verify(sm *SignedManifest) (*Manifest, error) {
	if sm == nil {
		return nil, &SignatureError{Reason: "no signed manifest"}
	}
	pub, ok := k[sm.KeyID]
	if !ok {
		return nil, &SignatureError{KeyID: sm.KeyID, Reason: "unknown key"}
	}
	msg := append([]byte(ManifestDomain), sm.Payload...)
	if !verifySignature(pub, msg, sm.Signature) {
		return nil, &SignatureError{KeyID: sm.KeyID, Reason: "signature mismatch"}
	}
	var m Manifest
	if err := decodeStrict(sm.Payload, &m, "manifest", manifestRefusal); err != nil {
		return nil, err
	}
	if err := refuseNullPerNode(sm.Payload); err != nil {
		return nil, err
	}
	if err := refuseNullHealth(sm.Payload); err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// decodeStrict decodes payload, the JSON of the object called name, into v.
// An unknown field and data after the object are refused with the error
// refuse makes of name and the reason.
func decodeStrict(payload []byte, v any, name string, refuse func(field, reason string) error) error {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return refuse(name, "does not decode: "+err.Error())
	}
	if !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		return refuse(name, "trailing data after the "+name)
	}
	return nil
}

// manifestRefusal is a ManifestError as decodeStrict's refusal.
func manifestRefusal(field, reason string) error {
	return &ManifestError{Field: field, Reason: reason}
}

// releaseRefusal is a ReleaseError as decodeStrict's refusal.
func releaseRefusal(field, reason string) error {
	return &ReleaseError{Field: field, Reason: reason}
}

func digestFor(pub crypto.PublicKey, msg []byte) ([]byte, crypto.SignerOpts, error) {
	switch p := pub.(type) {
	case ed25519.PublicKey:
		return msg, crypto.Hash(0), nil
	case *ecdsa.PublicKey:
		switch p.Curve {
		case elliptic.P256():
			d := sha256.Sum256(msg)
			return d[:], crypto.SHA256, nil
		case elliptic.P384():
			d := sha512.Sum384(msg)
			return d[:], crypto.SHA384, nil
		}
	}
	return nil, nil, fmt.Errorf("unsupported key type %T: Ed25519, ECDSA P-256 or P-384", pub)
}

func verifySignature(pub crypto.PublicKey, msg, sig []byte) bool {
	data, _, err := digestFor(pub, msg)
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
