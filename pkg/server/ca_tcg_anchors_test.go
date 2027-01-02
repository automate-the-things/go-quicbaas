// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	xkmstransport "github.com/jeremyhahn/go-xkms/pkg/api/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// ekVerifier is the go-xkms CA call that checks a TCG CSR's EK certificate
// against the CA's trust anchors before it builds a challenge. It needs no TPM.
type ekVerifier interface {
	VerifyTCG_CSR_IDevIDBytes(packedCSR []byte, sigAlg x509.SignatureAlgorithm) ([]byte, []byte, []byte, error)
}

// ekManufacturer returns a manufacturer root and an EK certificate it signed.
func ekManufacturer(t *testing.T, name string) (root, ek *x509.Certificate) {
	t.Helper()
	sign := func(tmpl, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		if parent == nil {
			parent, signer = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert, key
	}
	root, rootKey := sign(&x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}, nil, nil)
	ek, _ = sign(&x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name + " EK"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:           x509.KeyUsageKeyEncipherment,
		UnknownExtKeyUsage: []asn1.ObjectIdentifier{{2, 23, 133, 8, 1}}, // tcg-kp-EKCertificate
	}, root, rootKey)
	return root, ek
}

// packedEKCSR returns a packed TCG CSR that carries ek and nothing else.
func packedEKCSR(t *testing.T, ek *x509.Certificate) []byte {
	t.Helper()
	csr := &xkmssdk.TCG_CSR_IDEVID{Signature: []byte("placeholder")}
	binary.BigEndian.PutUint32(csr.StructVer[:], 0x00000100)
	binary.BigEndian.PutUint32(csr.SigSz[:], uint32(len(csr.Signature)))
	binary.BigEndian.PutUint32(csr.CsrContents.StructVer[:], 0x00000100)
	binary.BigEndian.PutUint32(csr.CsrContents.HashAlgoId[:], 0x000B)
	binary.BigEndian.PutUint32(csr.CsrContents.HashSz[:], 32)
	binary.BigEndian.PutUint32(csr.CsrContents.EkCertSZ[:], uint32(len(ek.Raw)))
	csr.CsrContents.EkCert = ek.Raw
	packed, err := xkmssdk.PackIDevIDCSR(csr)
	require.NoError(t, err)
	return packed
}

// TestInitializeCA_SeedsTheEKTrustAnchors: the CA the node builds at startup
// accepts an EK certificate that chains to a configured anchor and refuses one
// that does not. The accepted one fails later, at the challenge, because the
// CSR carries no attestation key. A node with no anchors refuses both.
func TestInitializeCA_SeedsTheEKTrustAnchors(t *testing.T) {
	const untrusted = "not chained to a trusted tpm manufacturer root"
	root, ek := ekManufacturer(t, "Trusted TPM")
	_, foreignEK := ekManufacturer(t, "Other TPM")
	anchor := filepath.Join(t.TempDir(), "tpm-root.pem")
	require.NoError(t, os.WriteFile(anchor, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}), 0o600))

	verify := func(t *testing.T, anchors []string, ek *x509.Certificate) error {
		t.Helper()
		cfg := createTestConfig(t)
		t.Cleanup(func() { cleanupTestData(t, cfg) })
		cfg.Security.TLSEnabled = true
		cfg.CA.TCG.TrustAnchorPaths = anchors
		srv, err := NewServer(cfg)
		require.NoError(t, err)
		require.NoError(t, srv.initializeCA())
		ca, ok := srv.CA().(ekVerifier)
		require.True(t, ok, "the node CA is %T", srv.CA())
		_, _, _, err = ca.VerifyTCG_CSR_IDevIDBytes(packedEKCSR(t, ek), x509.UnknownSignatureAlgorithm)
		require.Error(t, err)
		return err
	}
	require.NotContains(t, verify(t, []string{anchor}, ek).Error(), untrusted)
	require.Contains(t, verify(t, []string{anchor}, foreignEK).Error(), untrusted)
	require.Contains(t, verify(t, nil, ek).Error(), untrusted)
}

// TestInitializeCA_RotatedCAKeepsTheEKTrustAnchors: when the node builds
// another CA, that CA has the configured anchors as well, and the adapter the
// transports hold since before the rotation serves it.
func TestInitializeCA_RotatedCAKeepsTheEKTrustAnchors(t *testing.T) {
	const untrusted = "not chained to a trusted tpm manufacturer root"
	root, ek := ekManufacturer(t, "Trusted TPM")
	_, foreignEK := ekManufacturer(t, "Other TPM")
	anchor := filepath.Join(t.TempDir(), "tpm-root.pem")
	require.NoError(t, os.WriteFile(anchor, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}), 0o600))

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true
	cfg.CA.TCG.TrustAnchorPaths = []string{anchor}
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initializeCA())
	first := srv.CA()
	held := srv.trustedCAService()
	require.NotNil(t, held)

	cfg.Storage.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.Security.TLSCertFile, cfg.Security.TLSKeyFile, cfg.Security.TLSCAFile = "", "", ""
	require.NoError(t, srv.initializeCA())
	require.NotSame(t, first, srv.CA(), "the node built no second CA")

	rotated, err := srv.CA().CACertificate()
	require.NoError(t, err)
	served, err := held.GetCACertificate(context.Background(), &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)
	block, _ := pem.Decode(served.CertificatePEM)
	require.NotNil(t, block)
	require.Equal(t, rotated.Raw, block.Bytes, "the adapter serves the replaced CA")

	ca, ok := srv.CA().(ekVerifier)
	require.True(t, ok, "the node CA is %T", srv.CA())
	verify := func(ek *x509.Certificate) error {
		_, _, _, err := ca.VerifyTCG_CSR_IDevIDBytes(packedEKCSR(t, ek), x509.UnknownSignatureAlgorithm)
		require.Error(t, err)
		return err
	}
	require.NotContains(t, verify(ek).Error(), untrusted)
	require.Contains(t, verify(foreignEK).Error(), untrusted)
}

// TestBuildClusterCAMultiIdentityConfig_CarriesTheEKTrustAnchors: the CA of a
// cluster node takes the same anchors.
func TestBuildClusterCAMultiIdentityConfig_CarriesTheEKTrustAnchors(t *testing.T) {
	build := func(anchors ...string) *xkmssdk.TrustedCAMultiIdentityConfig {
		return clusterACMEServer(func(c *config.Config) {
			c.Storage.DataDir = t.TempDir()
			c.CA.TCG.TrustAnchorPaths = anchors
		}).buildClusterCAMultiIdentityConfig("software")
	}
	require.Nil(t, build().TCGConfig)
	cfg := build("/etc/tpm/root.pem", "/etc/tpm/issuer.pem")
	require.NotNil(t, cfg.TCGConfig)
	require.NotNil(t, cfg.TCGConfig.TrustAnchors)
	require.Equal(t, []string{"/etc/tpm/root.pem", "/etc/tpm/issuer.pem"}, cfg.TCGConfig.TrustAnchors.ExternalRootPaths)
}
