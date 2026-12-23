package service

import (
	"context"
	"crypto/x509"
	stderrors "errors"
	"fmt"
	"time"

	xkmsattestation "github.com/jeremyhahn/go-xkms/pkg/attestation"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// ErrImageVerifierNoStore is returned by NewImageVerifier without a store.
var ErrImageVerifierNoStore = stderrors.New("image verifier: an attestation store is required")

// imageVerifier is the Verifier's orchestration.ImageVerifier: it judges a
// container image signature against the tenant's image-signer
// endorsements with the go-xkms attestation verifier.
type imageVerifier struct {
	svc *attestationService
}

// NewImageVerifier returns the orchestration.ImageVerifier a measured
// launch checks image signatures with. The signer chain of a signature
// must terminate at an image-signer endorsement in store, and the leaf must
// have signed the image digest; there is no trust on first use.
func NewImageVerifier(store AttestationStore, opts ...AttestationOption) (orchestration.ImageVerifier, error) {
	if store == nil {
		return nil, ErrImageVerifierNoStore
	}
	svc := &attestationService{now: time.Now}
	for _, opt := range opts {
		opt(svc)
	}
	svc.store = store
	return &imageVerifier{svc: svc}, nil
}

// VerifyImageSignature implements orchestration.ImageVerifier.
func (v *imageVerifier) VerifyImageSignature(ctx context.Context, sig *orchestration.ImageSignature) error {
	if sig == nil {
		return stderrors.New("image signature is required")
	}
	if err := sig.Validate(); err != nil {
		return err
	}
	if err := v.svc.verifyImageSigner(ctx, sig.SignerChainPEM, sig.SignatureAlgorithm, sig.Signature, []byte(sig.Digest)); err != nil {
		return fmt.Errorf("signature over %s: %w", sig.Digest, err)
	}
	return nil
}

// verifyImageSigner checks that chainPEM (leaf first) terminates at one of
// the tenant's image-signer endorsements and that its leaf signed data,
// with the go-xkms attestation verifier. algName is the signature
// algorithm's name; empty takes SHA-256 with the leaf key's own algorithm
// (never the issuer's), and a named algorithm must match the leaf key type.
func (s *attestationService) verifyImageSigner(ctx context.Context, chainPEM [][]byte, algName string, signature, data []byte) error {
	return s.verifyEndorsedSigner(ctx, EndorsementImageSigner, chainPEM, algName, signature, data)
}

// verifyEndorsedSigner checks with the go-xkms attestation verifier that
// the signer chain chainPEM (leaf first) terminates at the tenant's
// endorsements of kind and that its leaf signed data.
func (s *attestationService) verifyEndorsedSigner(ctx context.Context, kind EndorsementKind, chainPEM [][]byte, algName string, signature, data []byte) error {
	signers, err := s.loadEndorsements(ctx, s.store, kind)
	if err != nil {
		return err
	}
	var roots []*x509.Certificate
	for _, signer := range signers {
		if len(signer.CertificatePEM) == 0 {
			continue
		}
		cert, err := parseCertificatePEM(signer.CertificatePEM)
		if err != nil {
			continue
		}
		roots = append(roots, cert)
	}
	if len(roots) == 0 {
		return fmt.Errorf("no %s endorsement is stored; signatures are never trusted on first use", kind)
	}

	chain, err := parseCertChainPEM(chainPEM, "ImageVerifier.verifyImageSigner")
	if err != nil {
		return err
	}
	leaf := chain[0]
	// The signature is made with the leaf's subject key, so its algorithm
	// comes from that key. leaf.SignatureAlgorithm is how the leaf's ISSUER
	// signed the certificate and never applies here.
	var sigAlg x509.SignatureAlgorithm
	if algName == "" || algName == algDSSE {
		sigAlg, err = dsseSignatureAlgorithm(leaf)
		if err != nil {
			return err
		}
	} else {
		parsed, ok := signatureAlgorithmByName[algName]
		if !ok {
			return fmt.Errorf("unsupported signature algorithm %q", algName)
		}
		if keyAlg := signatureKeyAlgorithm(parsed); keyAlg != leaf.PublicKeyAlgorithm {
			return fmt.Errorf("signature algorithm %s does not match the signer key %s", parsed, leaf.PublicKeyAlgorithm)
		}
		sigAlg = parsed
	}
	stmt := &xkmsattestation.AttestationStatement{
		Format:                "image-signature",
		AttestingKeyAlgorithm: leaf.PublicKeyAlgorithm,
		AttestingKeyPublic:    leaf.PublicKey,
		Signature:             signature,
		SignatureAlgorithm:    sigAlg,
		CertificateChain:      chain,
		AttestationData:       data,
	}
	verifier := xkmsattestation.NewVerifier(roots)
	opts := xkmsattestation.DefaultVerifyOptions()
	opts.TrustedRoots = roots
	if err := verifier.VerifyChainAnchored(stmt, opts); err != nil {
		return fmt.Errorf("signer chain: %w", err)
	}
	if err := verifier.VerifySignature(stmt, opts); err != nil {
		return err
	}
	return nil
}

// algDSSE names the DSSE signing contract for verifyEndorsedSigner: the
// signature is over SHA-256 of the envelope's PAE, made with the leaf's
// subject key (provenance.SignPayload). The algorithm comes from that key,
// not from how the leaf's issuer signed the certificate.
const algDSSE = "dsse-sha256"

// dsseSignatureAlgorithm returns the x509 algorithm a DSSE signature by
// leaf's subject key is checked with: SHA-256 with the key's ECDSA or RSA.
func dsseSignatureAlgorithm(leaf *x509.Certificate) (x509.SignatureAlgorithm, error) {
	switch leaf.PublicKeyAlgorithm {
	case x509.ECDSA:
		return x509.ECDSAWithSHA256, nil
	case x509.RSA:
		return x509.SHA256WithRSA, nil
	default:
		return x509.UnknownSignatureAlgorithm, fmt.Errorf("DSSE signer key algorithm %s is not supported", leaf.PublicKeyAlgorithm)
	}
}

// signatureKeyAlgorithm returns the public-key type a signature algorithm
// is made with, or x509.UnknownPublicKeyAlgorithm when it names none.
func signatureKeyAlgorithm(alg x509.SignatureAlgorithm) x509.PublicKeyAlgorithm {
	switch alg {
	case x509.MD5WithRSA, x509.SHA1WithRSA, x509.SHA256WithRSA, x509.SHA384WithRSA, x509.SHA512WithRSA,
		x509.SHA256WithRSAPSS, x509.SHA384WithRSAPSS, x509.SHA512WithRSAPSS:
		return x509.RSA
	case x509.ECDSAWithSHA1, x509.ECDSAWithSHA256, x509.ECDSAWithSHA384, x509.ECDSAWithSHA512:
		return x509.ECDSA
	case x509.PureEd25519:
		return x509.Ed25519
	default:
		return x509.UnknownPublicKeyAlgorithm
	}
}
