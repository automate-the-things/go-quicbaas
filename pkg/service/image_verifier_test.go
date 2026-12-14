package service

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const imageTestDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

// signImage signs digest as an image signer issued by ca. The signer chain
// runs leaf to root, as the go-xkms anchored chain check requires.
func signImage(t *testing.T, ca *attestationtest.Authority, digest string) *orchestration.ImageSignature {
	t.Helper()
	cert, key, err := attestationtest.SignerUnder(ca)
	if err != nil {
		t.Fatal(err)
	}
	hashed := sha256.Sum256([]byte(digest))
	sig, err := key.Sign(rand.Reader, hashed[:], crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	return &orchestration.ImageSignature{
		Digest:    digest,
		Signature: sig,
		SignerChainPEM: [][]byte{
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}),
			ca.CertificatePEM(),
		},
	}
}

// newRSAImageCA creates a self-signed RSA image-signing CA, which the
// attestationtest fixtures (ECDSA only) do not build.
func newRSAImageCA(t *testing.T) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	// local-keygen-ok: models an external image-signing CA; the verifier only verifies under it.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "RSA Image Signing CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

// issueImageLeaf issues an ECDSA P-256 image-signer leaf under parent,
// which signs the certificate with issuerAlg.
func issueImageLeaf(t *testing.T, parent *x509.Certificate, parentKey crypto.Signer, issuerAlg x509.SignatureAlgorithm) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	// local-keygen-ok: models an external image signer's key; the verifier only verifies its signatures.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(time.Now().UnixNano()),
		Subject:            pkix.Name{CommonName: "image signer"},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(24 * time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		SignatureAlgorithm: issuerAlg,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if cert.SignatureAlgorithm != issuerAlg {
		t.Fatalf("leaf signed with %s, want %s", cert.SignatureAlgorithm, issuerAlg)
	}
	return cert, key
}

// signImageWith signs digest with key over hash and returns the signature
// with leaf's chain up to ca and the named algorithm (empty for none).
func signImageWith(t *testing.T, leaf *x509.Certificate, key *ecdsa.PrivateKey, ca *x509.Certificate, hash crypto.Hash, algName string) *orchestration.ImageSignature {
	t.Helper()
	var hashed []byte
	switch hash {
	case crypto.SHA256:
		sum := sha256.Sum256([]byte(imageTestDigest))
		hashed = sum[:]
	case crypto.SHA384:
		sum := sha512.Sum384([]byte(imageTestDigest))
		hashed = sum[:]
	default:
		t.Fatalf("unsupported hash %s", hash)
	}
	sig, err := ecdsa.SignASN1(rand.Reader, key, hashed)
	if err != nil {
		t.Fatal(err)
	}
	return &orchestration.ImageSignature{
		Digest:             imageTestDigest,
		Signature:          sig,
		SignatureAlgorithm: algName,
		SignerChainPEM: [][]byte{
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}),
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}),
		},
	}
}

func TestImageVerifier(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	store := attestationtest.NewMemoryStore()
	svc := NewAttestationService(nil, nil, WithAttestationStore(store))
	imageCA, err := attestationtest.NewAuthority("Image Signing CA")
	if err != nil {
		t.Fatal(err)
	}
	otherCA, err := attestationtest.NewAuthority("Other CA")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewImageVerifier(store)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("NoEndorsementIsRefused", func(t *testing.T) {
		if err := verifier.VerifyImageSignature(ctx, signImage(t, imageCA, imageTestDigest)); err == nil {
			t.Fatal("a signature must not verify before an image-signer is endorsed")
		}
	})

	if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "images", Kind: EndorsementImageSigner, CertificatePEM: imageCA.CertificatePEM()}); err != nil {
		t.Fatalf("PutEndorsement: %v", err)
	}

	t.Run("EndorsedSignerVerifies", func(t *testing.T) {
		if err := verifier.VerifyImageSignature(ctx, signImage(t, imageCA, imageTestDigest)); err != nil {
			t.Fatalf("VerifyImageSignature: %v", err)
		}
	})

	t.Run("UnendorsedSignerIsRefused", func(t *testing.T) {
		if err := verifier.VerifyImageSignature(ctx, signImage(t, otherCA, imageTestDigest)); err == nil {
			t.Fatal("a signer outside the image-signer endorsements must be refused")
		}
	})

	t.Run("SignatureOverAnotherDigestIsRefused", func(t *testing.T) {
		sig := signImage(t, imageCA, imageTestDigest)
		sig.Digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
		if err := verifier.VerifyImageSignature(ctx, sig); err == nil {
			t.Fatal("a signature over another digest must be refused")
		}
	})

	t.Run("OtherTenantsEndorsementDoesNotApply", func(t *testing.T) {
		other := tenantctx.WithTenant(context.Background(), "globex")
		if err := verifier.VerifyImageSignature(other, signImage(t, imageCA, imageTestDigest)); err == nil {
			t.Fatal("one tenant's image-signer must not endorse another tenant's launches")
		}
	})

	t.Run("NilSignatureIsRefused", func(t *testing.T) {
		if err := verifier.VerifyImageSignature(ctx, nil); err == nil {
			t.Fatal("a nil signature must be refused")
		}
	})

	// The detached signature is made with the leaf's own key, so its
	// algorithm comes from that key, never from how the leaf's issuer
	// signed the certificate.
	t.Run("EmptyAlgorithmUsesSignerKeyNotIssuer", func(t *testing.T) {
		// An RSA CA endorsing an ECDSA leaf: the issuer's algorithm
		// (SHA256-RSA) cannot apply to the leaf's ECDSA signature.
		rsaCA, rsaKey := newRSAImageCA(t)
		if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "images-rsa", Kind: EndorsementImageSigner,
			CertificatePEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rsaCA.Raw})}); err != nil {
			t.Fatalf("PutEndorsement: %v", err)
		}
		leaf, key := issueImageLeaf(t, rsaCA, rsaKey, x509.SHA256WithRSA)
		sig := signImageWith(t, leaf, key, rsaCA, crypto.SHA256, "")
		if err := verifier.VerifyImageSignature(ctx, sig); err != nil {
			t.Fatalf("an ECDSA leaf's SHA-256 signature under an RSA CA must verify: %v", err)
		}
	})

	t.Run("NamedAlgorithmMismatchingSignerKeyIsRefused", func(t *testing.T) {
		leaf, key := issueImageLeaf(t, imageCA.Certificate, imageCA.Key, x509.ECDSAWithSHA256)
		sig := signImageWith(t, leaf, key, imageCA.Certificate, crypto.SHA256, x509.SHA256WithRSA.String())
		if err := verifier.VerifyImageSignature(ctx, sig); err == nil {
			t.Fatal("an RSA algorithm named for an ECDSA signer key must be refused")
		}
	})

	t.Run("SignatureValidOnlyUnderIssuerAlgorithmIsRefused", func(t *testing.T) {
		// The CA signs the leaf with ECDSA-SHA384; the leaf signs SHA-384.
		// With no algorithm named, the signer key's default is SHA-256, so
		// the issuer's SHA-384 must not be borrowed to verify it.
		leaf, key := issueImageLeaf(t, imageCA.Certificate, imageCA.Key, x509.ECDSAWithSHA384)
		sig := signImageWith(t, leaf, key, imageCA.Certificate, crypto.SHA384, "")
		if err := verifier.VerifyImageSignature(ctx, sig); err == nil {
			t.Fatal("a signature valid only under the issuer's algorithm must be refused")
		}
		sig.SignatureAlgorithm = x509.ECDSAWithSHA384.String()
		if err := verifier.VerifyImageSignature(ctx, sig); err != nil {
			t.Fatalf("the same signature with its algorithm named must verify: %v", err)
		}
	})

	t.Run("ImageSignerMustBeACertificate", func(t *testing.T) {
		pub, err := x509.MarshalPKIXPublicKey(imageCA.Certificate.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		req := &PutEndorsementRequest{Name: "key", Kind: EndorsementImageSigner,
			PublicKeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})}
		if _, err := svc.PutEndorsement(ctx, req); err == nil {
			t.Fatal("an image-signer endorsement must be a CA certificate")
		}
	})

	t.Run("NeedsStore", func(t *testing.T) {
		if _, err := NewImageVerifier(nil); err != ErrImageVerifierNoStore {
			t.Fatalf("NewImageVerifier(nil) error = %v, want ErrImageVerifierNoStore", err)
		}
	})
}
