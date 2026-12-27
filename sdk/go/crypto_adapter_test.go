// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package quicbaas

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"math/big"
	"testing"

	sdkcrypto "github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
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

// rotatingKMSClient is a fake client over one RSA key with two versions: it
// signs with the current version and reports it, as the server does after a
// rotation. A non-nil forgeSig replaces the signature it returns; noVersions
// leaves out GetPublicKeyVersion.
type rotatingKMSClient struct {
	Client
	keys       [2]*rsa.PrivateKey
	current    int
	forgeSig   []byte
	noVersions bool
}

func newRotatingKMSClient(t *testing.T) *rotatingKMSClient {
	t.Helper()
	f := &rotatingKMSClient{current: 1}
	for i := range f.keys {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		f.keys[i] = k
	}
	return f
}

func (f *rotatingKMSClient) rotate() { f.current = 2 }

func (f *rotatingKMSClient) pub(version int) *rsa.PublicKey { return &f.keys[version-1].PublicKey }

func (f *rotatingKMSClient) Security() SecurityService { return rotatingSecurity{f: f} }

type rotatingSecurity struct {
	SecurityService
	f *rotatingKMSClient
}

func (s rotatingSecurity) Crypto() CryptoClient { return rotatingCrypto{f: s.f} }

func (s rotatingSecurity) KMS() KMSClient {
	if s.f.noVersions {
		return rotatingKMSBase{f: s.f}
	}
	return rotatingKMS{rotatingKMSBase{f: s.f}}
}

type rotatingCrypto struct {
	sdkcrypto.Client
	f *rotatingKMSClient
}

func (c rotatingCrypto) Sign(_ context.Context, req *sdkcrypto.SignRequest) (*sdkcrypto.SignResponse, error) {
	if c.f.forgeSig != nil {
		return &sdkcrypto.SignResponse{Signature: c.f.forgeSig, KeyVersion: c.f.current}, nil
	}
	sig, err := rsa.SignPSS(rand.Reader, c.f.keys[c.f.current-1], crypto.SHA256, req.Data,
		&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: crypto.SHA256})
	if err != nil {
		return nil, err
	}
	return &sdkcrypto.SignResponse{Signature: sig, KeyVersion: c.f.current}, nil
}

// rotatingKMSBase has GetPublicKey only.
type rotatingKMSBase struct {
	kms.Client
	f *rotatingKMSClient
}

func (k rotatingKMSBase) GetPublicKey(_ context.Context, keyID string) (*kms.GetPublicKeyResponse, error) {
	der, err := x509.MarshalPKIXPublicKey(k.f.pub(k.f.current))
	if err != nil {
		return nil, err
	}
	return &kms.GetPublicKeyResponse{KeyID: keyID, PublicKey: der, Version: k.f.current}, nil
}

// rotatingKMS adds GetPublicKeyVersion.
type rotatingKMS struct{ rotatingKMSBase }

func (k rotatingKMS) GetPublicKeyVersion(_ context.Context, keyID string, version int) (*kms.GetPublicKeyResponse, error) {
	if version < 1 || version > len(k.f.keys) {
		return nil, errors.New("key version not found")
	}
	der, err := x509.MarshalPKIXPublicKey(k.f.pub(version))
	if err != nil {
		return nil, err
	}
	return &kms.GetPublicKeyResponse{KeyID: keyID, PublicKey: der, Version: version}, nil
}

// TestQuicBaaSSigner_PSSAfterRotation proves the signer verifies a PSS
// signature with the key version that made it: after a rotation it keeps
// signing, follows the new version in Public(), and fails closed when the
// version's key cannot be fetched or does not verify.
func TestQuicBaaSSigner_PSSAfterRotation(t *testing.T) {
	opts := &rsa.PSSOptions{Hash: crypto.SHA256, SaltLength: rsa.PSSSaltLengthEqualsHash}
	d1 := sha256.Sum256([]byte("before rotation"))
	d2 := sha256.Sum256([]byte("after rotation"))

	fake := newRotatingKMSClient(t)
	s, err := NewQuicBaaSSigner(fake, "k")
	if err != nil {
		t.Fatalf("NewQuicBaaSSigner: %v", err)
	}

	t.Run("before rotation", func(t *testing.T) {
		sig1, err := s.Sign(rand.Reader, d1[:], opts)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		if err := rsa.VerifyPSS(fake.pub(1), crypto.SHA256, d1[:], sig1, opts); err != nil {
			t.Fatalf("v1 signature does not verify with v1: %v", err)
		}
		if !fake.pub(1).Equal(s.Public()) {
			t.Fatal("Public() is not v1")
		}
	})

	t.Run("version-2 reply refused, Public unchanged", func(t *testing.T) {
		fake.rotate()
		var verr *ErrSignatureVerification
		if sig, err := s.Sign(rand.Reader, d2[:], opts); sig != nil || !errors.As(err, &verr) {
			t.Fatalf("version-2 reply: got sig=%v err=%v, want ErrSignatureVerification", sig != nil, err)
		}
		if !fake.pub(1).Equal(s.Public()) {
			t.Fatal("Public() moved after a version-2 reply")
		}
	})

	t.Run("signature by another key refused", func(t *testing.T) {
		forged := newRotatingKMSClient(t)
		fs, err := NewQuicBaaSSigner(forged, "k")
		if err != nil {
			t.Fatal(err)
		}
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		forged.forgeSig, err = rsa.SignPSS(rand.Reader, other, crypto.SHA256, d2[:], opts)
		if err != nil {
			t.Fatal(err)
		}
		var verr *ErrSignatureVerification
		if sig, err := fs.Sign(rand.Reader, d2[:], opts); sig != nil || !errors.As(err, &verr) {
			t.Fatalf("foreign signature: got sig=%v err=%v, want ErrSignatureVerification", sig != nil, err)
		}
	})
}

func TestQuicBaaSSigner_PKCS1v15Verified(t *testing.T) {
	digest := sha256.Sum256([]byte("pkcs1v15"))
	fake := newRotatingKMSClient(t)
	s, err := NewQuicBaaSSigner(fake, "k")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("signature by the bound key returned", func(t *testing.T) {
		good, err := rsa.SignPKCS1v15(rand.Reader, fake.keys[0], crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		fake.forgeSig = good
		sig, err := s.Sign(rand.Reader, digest[:], crypto.SHA256)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		if string(sig) != string(good) {
			t.Fatal("returned signature differs from the reply")
		}
	})

	t.Run("signature not made by the bound key refused", func(t *testing.T) {
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		fake.forgeSig, err = rsa.SignPKCS1v15(rand.Reader, other, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		var verr *ErrSignatureVerification
		if sig, err := s.Sign(rand.Reader, digest[:], crypto.SHA256); sig != nil || !errors.As(err, &verr) {
			t.Fatalf("foreign PKCS#1 v1.5 signature: got sig=%v err=%v, want ErrSignatureVerification", sig != nil, err)
		}
	})
}
