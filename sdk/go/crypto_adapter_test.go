package quicbaas

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"math/big"
	"testing"

	sdkcrypto "github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

func TestSignRequestForOpts(t *testing.T) {
	digest := make([]byte, 32)
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pub := &priv.PublicKey

	tests := []struct {
		name     string
		opts     crypto.SignerOpts
		wantPad  service.SignaturePadding
		wantSalt int
	}{
		{"plain hash is PKCS1v15", crypto.SHA256, "", 0},
		{"PSS salt equals hash", &rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthEqualsHash}, service.SignaturePaddingPSS, 0},
		{"PSS salt auto", &rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthAuto}, service.SignaturePaddingPSS, service.PSSSaltLengthAuto},
		{"PSS explicit salt kept", &rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: 20}, service.SignaturePaddingPSS, 20},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := signRequestForOpts("key-1", pub, digest, tc.opts)
			if err != nil {
				t.Fatalf("signRequestForOpts: %v", err)
			}
			if req.KeyID != "key-1" || !req.PreHashed || req.HashAlg != sdkcrypto.HashSHA256 {
				t.Errorf("unexpected base request: %+v", req)
			}
			if req.Padding != tc.wantPad {
				t.Errorf("Padding = %q, want %q", req.Padding, tc.wantPad)
			}
			if req.PSSSaltLength != tc.wantSalt {
				t.Errorf("PSSSaltLength = %d, want %d", req.PSSSaltLength, tc.wantSalt)
			}
			if req.MGF1Hash != nil {
				t.Errorf("MGF1Hash = %v, want nil", *req.MGF1Hash)
			}
		})
	}

	if _, err := signRequestForOpts("key-1", pub, digest, crypto.MD5); err == nil {
		t.Error("expected an error for an unsupported hash")
	}
}

func TestSignRequestForOpts_PSSAutoSalt(t *testing.T) {
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey 2048: %v", err)
	}
	// A constructed 1024-bit public key: FIPS 140-3 mode refuses to
	// generate one, and signRequestForOpts reads only the key size.
	n := new(big.Int).SetBit(new(big.Int).SetBit(new(big.Int), 1023, 1), 0, 1)
	rsa1024Pub := &rsa.PublicKey{N: n, E: 65537}

	// Auto is sent as -1 whatever the key size and hash: the server's
	// signer chooses the salt under its own (e.g. FIPS) policy.
	auto := []struct {
		name string
		pub  *rsa.PublicKey
		hash crypto.Hash
	}{
		{"RSA-2048 SHA-256", &rsa2048.PublicKey, crypto.SHA256},
		{"RSA-2048 SHA-384", &rsa2048.PublicKey, crypto.SHA384},
		{"RSA-2048 SHA-512", &rsa2048.PublicKey, crypto.SHA512},
		{"RSA-1024 SHA-512", rsa1024Pub, crypto.SHA512},
	}
	for _, tc := range auto {
		t.Run("PSS auto sends -1 "+tc.name, func(t *testing.T) {
			digest := make([]byte, tc.hash.Size())
			req, err := signRequestForOpts("key-1", tc.pub, digest,
				&rsa.PSSOptions{Hash: tc.hash, SaltLength: rsa.PSSSaltLengthAuto})
			if err != nil {
				t.Fatalf("signRequestForOpts: %v", err)
			}
			if req.Padding != service.SignaturePaddingPSS {
				t.Errorf("Padding = %q, want PSS", req.Padding)
			}
			if req.PSSSaltLength != service.PSSSaltLengthAuto {
				t.Errorf("PSSSaltLength = %d, want %d (automatic)", req.PSSSaltLength, service.PSSSaltLengthAuto)
			}
		})
	}

	t.Run("auto on a non-RSA key is refused", func(t *testing.T) {
		ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("ecdsa.GenerateKey: %v", err)
		}
		_, err = signRequestForOpts("key-1", &ec.PublicKey, make([]byte, 32),
			&rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthAuto})
		var target *ErrUnsupportedKeyType
		if !errors.As(err, &target) {
			t.Fatalf("err = %v, want *ErrUnsupportedKeyType", err)
		}
	})

	t.Run("any PSS salt on a non-RSA key is refused", func(t *testing.T) {
		ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("ecdsa.GenerateKey: %v", err)
		}
		for _, salt := range []int{rsa.PSSSaltLengthEqualsHash, 32} {
			req, err := signRequestForOpts("key-1", &ec.PublicKey, make([]byte, 32),
				&rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: salt})
			var target *ErrUnsupportedKeyType
			if !errors.As(err, &target) {
				t.Fatalf("salt %d: err = %v, want *ErrUnsupportedKeyType", salt, err)
			}
			if req != nil {
				t.Errorf("salt %d: request = %+v, want nil", salt, req)
			}
		}
	})

	t.Run("other negative salt is refused", func(t *testing.T) {
		_, err := signRequestForOpts("key-1", &rsa2048.PublicKey, make([]byte, 32),
			&rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: -2})
		var target *ErrSignerPSSSaltLength
		if !errors.As(err, &target) {
			t.Fatalf("err = %v, want *ErrSignerPSSSaltLength", err)
		}
		if target.SaltLength != -2 {
			t.Errorf("SaltLength = %d, want -2", target.SaltLength)
		}
	})

	t.Run("equals hash and explicit salt unchanged", func(t *testing.T) {
		for _, c := range []struct{ in, want int }{{rsa.PSSSaltLengthEqualsHash, 0}, {20, 20}} {
			req, err := signRequestForOpts("key-1", &rsa2048.PublicKey, make([]byte, 32),
				&rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: c.in})
			if err != nil {
				t.Fatalf("signRequestForOpts(%d): %v", c.in, err)
			}
			if req.PSSSaltLength != c.want {
				t.Errorf("salt %d: PSSSaltLength = %d, want %d", c.in, req.PSSSaltLength, c.want)
			}
		}
	})

	t.Run("PSS auto request carries the wire sentinel", func(t *testing.T) {
		sum := sha256.Sum256([]byte("pss auto salt"))
		req, err := signRequestForOpts("key-1", &rsa2048.PublicKey, sum[:],
			&rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthAuto})
		if err != nil {
			t.Fatalf("signRequestForOpts: %v", err)
		}
		if req.PSSSaltLength != -1 {
			t.Errorf("PSSSaltLength = %d, want -1", req.PSSSaltLength)
		}
		if !req.PreHashed {
			t.Error("PreHashed = false, want true")
		}
	})
}

// fakeSignClient answers Sign with a fixed signature through
// Security().Crypto(); every other method is left unimplemented.
type fakeSignClient struct {
	Client
	sig []byte
}

func (f *fakeSignClient) Security() SecurityService { return fakeSignSecurity{sig: f.sig} }

type fakeSignSecurity struct {
	SecurityService
	sig []byte
}

func (f fakeSignSecurity) Crypto() CryptoClient { return fakeSignCrypto{sig: f.sig} }

type fakeSignCrypto struct {
	sdkcrypto.Client
	sig []byte
}

func (f fakeSignCrypto) Sign(_ context.Context, _ *sdkcrypto.SignRequest) (*sdkcrypto.SignResponse, error) {
	return &sdkcrypto.SignResponse{Signature: f.sig}, nil
}

// TestQuicBaaSSigner_PSSVerifiesSignature proves the signer checks an RSA-PSS
// signature against its public key before returning it.
func TestQuicBaaSSigner_PSSVerifiesSignature(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("pss message"))
	opts := &rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthEqualsHash}

	t.Run("wrong signature is refused", func(t *testing.T) {
		s := &QuicBaaSSigner{client: &fakeSignClient{sig: make([]byte, 256)}, keyID: "k", publicKey: &priv.PublicKey}
		sig, err := s.Sign(rand.Reader, sum[:], opts)
		if sig != nil {
			t.Fatalf("expected no signature, got %d bytes", len(sig))
		}
		var verr *ErrSignatureVerification
		if !errors.As(err, &verr) {
			t.Fatalf("expected ErrSignatureVerification, got %v", err)
		}
	})

	t.Run("valid signature is returned", func(t *testing.T) {
		good, err := rsa.SignPSS(rand.Reader, priv, crypto.SHA256, sum[:], opts)
		if err != nil {
			t.Fatal(err)
		}
		s := &QuicBaaSSigner{client: &fakeSignClient{sig: good}, keyID: "k", publicKey: &priv.PublicKey}
		sig, err := s.Sign(rand.Reader, sum[:], opts)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if string(sig) != string(good) {
			t.Fatal("signature changed")
		}
	})
}
