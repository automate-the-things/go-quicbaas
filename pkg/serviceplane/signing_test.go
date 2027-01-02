package serviceplane

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
)

// failingSigner is a signer whose key is good and whose Sign fails.
type failingSigner struct{ pub crypto.PublicKey }

func (f failingSigner) Public() crypto.PublicKey { return f.pub }

func (failingSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errors.New("token removed")
}

// signedKinds signs one valid object of each signed kind with signer.
func signedKinds() []struct {
	name, domain string
	object       any
	sign         func(keyID string, signer crypto.Signer) (*Envelope, error)
} {
	m, j, r := validManifest(), validJob(), validRelease()
	return []struct {
		name, domain string
		object       any
		sign         func(keyID string, signer crypto.Signer) (*Envelope, error)
	}{
		{"manifest", ManifestDomain, m, func(id string, s crypto.Signer) (*Envelope, error) {
			sm, err := Sign(m, id, s)
			return (*Envelope)(sm), err
		}},
		{"job", jobDomain, j, func(id string, s crypto.Signer) (*Envelope, error) {
			sj, err := SignJob(j, id, s)
			return (*Envelope)(sj), err
		}},
		{"release", releaseDomain, r, func(id string, s crypto.Signer) (*Envelope, error) {
			sr, err := SignRelease(r, id, s)
			return (*Envelope)(sr), err
		}},
	}
}

func TestSign_EveryKindSignsItsDomainAndItsJSON(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range signedKinds() {
		t.Run(k.name, func(t *testing.T) {
			env, err := k.sign("k1", key)
			if err != nil {
				t.Fatalf("sign: %v", err)
			}
			body, err := json.Marshal(k.object)
			if err != nil {
				t.Fatal(err)
			}
			if env.KeyID != "k1" || !bytes.Equal(env.Payload, body) {
				t.Fatalf("key %q payload %s, want k1 and %s", env.KeyID, env.Payload, body)
			}
			if !ed25519.Verify(pub, append([]byte(k.domain), body...), env.Signature) {
				t.Fatal("the signature does not cover the domain and the payload")
			}
		})
	}
}

// Each kind's verifier refuses a signed payload that does not decode
// strictly, with the error type and the text of its own kind.
func TestVerify_EveryKindDecodesStrictly(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k1": pub}
	verify := map[string]func(Envelope) error{
		"manifest": func(e Envelope) error { sm := SignedManifest(e); _, err := ring.Verify(&sm); return err },
		"job":      func(e Envelope) error { sj := SignedJob(e); _, err := ring.VerifyJob(&sj); return err },
		"release":  func(e Envelope) error { sr := SignedRelease(e); _, err := ring.VerifyRelease(&sr); return err },
	}
	refusal := func(name, reason string) error {
		if name == "release" {
			return &ReleaseError{Field: name, Reason: reason}
		}
		return &ManifestError{Field: name, Reason: reason}
	}
	for _, k := range signedKinds() {
		t.Run(k.name, func(t *testing.T) {
			good, err := json.Marshal(k.object)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ name, payload, reason string }{
				{"unknown field", `{"surprise":1}`, `does not decode: json: unknown field "surprise"`},
				{"empty", "", "does not decode: EOF"},
				{"trailing data", string(good) + "{}", "trailing data after the " + k.name},
			} {
				sig := ed25519.Sign(key, append([]byte(k.domain), tc.payload...))
				err := verify[k.name](Envelope{Payload: []byte(tc.payload), KeyID: "k1", Signature: sig})
				want := refusal(k.name, tc.reason)
				if !reflect.DeepEqual(err, want) {
					t.Errorf("%s: error %v, want %v", tc.name, err, want)
				}
			}
		})
	}
}

func TestSign_EveryKindRefusesASignerItCannotUse(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const required = ": a signer and a key id are required"
	for _, k := range signedKinds() {
		t.Run(k.name, func(t *testing.T) {
			for _, tc := range []struct {
				name, keyID string
				signer      crypto.Signer
				want        error
				text        string
			}{
				{"no signer", "k1", nil, ErrConfig, ErrConfig.Error() + required},
				{"no key id", " ", key, ErrConfig, ErrConfig.Error() + required},
				{"unsupported key", "k1", failingSigner{pub: "text"}, ErrSignature,
					(&SignatureError{KeyID: "k1", Reason: "unsupported key type string: Ed25519, ECDSA P-256 or P-384"}).Error()},
				{"signing fails", "k1", failingSigner{pub: pub}, ErrSignature,
					(&SignatureError{KeyID: "k1", Reason: "signing failed: token removed"}).Error()},
			} {
				env, err := k.sign(tc.keyID, tc.signer)
				if env != nil || !errors.Is(err, tc.want) || err.Error() != tc.text {
					t.Errorf("%s: envelope %v, error %v; want %q", tc.name, env, err, tc.text)
				}
			}
		})
	}
}
