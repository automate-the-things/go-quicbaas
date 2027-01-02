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

// ca_service_adapter_extensions_test.go exercises the certificate-extension
// capability against a REAL go-xkms Certificate Authority backed by the
// in-memory software keystore — not a mock.
//
// This is deliberate. go-xkms/pkg/acme/challenges/enroll-01/ca_compliance.go
// documents a shipped bug in which a runtime type assertion against a
// locally-declared CA interface silently stopped matching after an upstream
// signature drifted, making TPM IDevID enrollment impossible on every
// deployment — while the package's own tests kept passing because they were
// written against a mock of the unsatisfiable declaration. A mock cannot
// detect that failure mode; a real CA can.

package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// =============================================================================
// Real xkms CA fixture
// =============================================================================

// newRealSoftwareCA builds and initializes a genuine go-xkms TrustedCA over
// in-memory PKCS#8 key storage and an in-memory certificate store. Nothing
// touches the host filesystem and no goroutines outlive the test.
func newRealSoftwareCA(t *testing.T) xkmssdk.TrustedCA {
	t.Helper()
	return xkmsca.New(t, "QuicBaaS Extensions Test Root CA")
}

// newRealAdapter wraps a real software CA in the adapter under test.
func newRealAdapter(t *testing.T) *caServiceAdapter {
	t.Helper()
	adapter, err := newCAServiceAdapter(newRealSoftwareCA(t))
	require.NoError(t, err)
	return adapter
}

// newForeignRootPEM produces a self-signed CA certificate that stands in for
// an external trust anchor to be cross-signed.
func newForeignRootPEM(t *testing.T, commonName string) ([]byte, *x509.Certificate) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(4242),
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{"Foreign Org"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * 365 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), cert
}

// newPKIXPublicKeyPEM returns a fresh RSA public key in PEM PKIX form. TCG EK
// and AK certificates admit RSA and ECC keys; RSA keeps the fixture aligned
// with the common TPM 2.0 endorsement key.
func newPKIXPublicKeyPEM(t *testing.T) []byte {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// =============================================================================
// Interface drift guards
// =============================================================================

// TestRealCASatisfiesTCGIssuer is the runtime half of the compile-time
// assertions in ca_service_adapter_extensions.go. The build already proves
// that any xkms TCGCA satisfies tcgIssuer; this proves that the CA the server
// actually constructs IS a TCGCA at runtime, which is precisely what the
// enroll-01 bug got wrong.
func TestRealCASatisfiesTCGIssuer(t *testing.T) {
	ca := newRealSoftwareCA(t)

	_, isTCGCA := ca.(xkmssdk.TCGCA)
	assert.True(t, isTCGCA, "the real xkms CA must satisfy xkmssdk.TCGCA")

	_, isIssuer := ca.(tcgIssuer)
	assert.True(t, isIssuer, "the real xkms CA must satisfy the locally-declared tcgIssuer")
}

// TestAdapterSatisfiesCertificateExtensionsCA proves the adapter resolves as
// the service-layer capability, which is the assertion
// certificateService.extensionsCA performs at runtime.
func TestAdapterSatisfiesCertificateExtensionsCA(t *testing.T) {
	adapter := newRealAdapter(t)

	_, ok := interface{}(adapter).(service.CertificateExtensionsCA)
	assert.True(t, ok, "adapter must satisfy service.CertificateExtensionsCA")
}

// =============================================================================
// CrossSignRoot
// =============================================================================

func TestCrossSignRoot_RealCA(t *testing.T) {
	adapter := newRealAdapter(t)
	foreignPEM, foreignRoot := newForeignRootPEM(t, "Foreign Root CA")

	crossSignedPEM, err := adapter.CrossSignRoot(context.Background(), foreignPEM)
	require.NoError(t, err)
	require.NotEmpty(t, crossSignedPEM)

	block, _ := pem.Decode(crossSignedPEM)
	require.NotNil(t, block, "cross-signed output must be PEM")
	crossSigned, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	// The cross-certificate keeps the foreign root's identity and key...
	assert.Equal(t, foreignRoot.Subject.CommonName, crossSigned.Subject.CommonName)
	assert.Equal(t, foreignRoot.RawSubjectPublicKeyInfo, crossSigned.RawSubjectPublicKeyInfo)

	// ...but is issued by, and verifiably signed by, the local CA.
	localCACert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)
	assert.Equal(t, localCACert.Subject.CommonName, crossSigned.Issuer.CommonName)
	require.NoError(t, crossSigned.CheckSignatureFrom(localCACert))

	// It is a CA certificate: that is what makes it a cross-certificate and
	// what justifies the ca:create authorization rather than certs:generate.
	assert.True(t, crossSigned.IsCA, "a cross-signed root must carry CA:TRUE")

	// It never outlives its issuer.
	assert.False(t, crossSigned.NotAfter.After(localCACert.NotAfter),
		"cross-certificate must not outlive the issuing CA")

	// Serials are unique per issuance.
	second, err := adapter.CrossSignRoot(context.Background(), foreignPEM)
	require.NoError(t, err)
	secondBlock, _ := pem.Decode(second)
	require.NotNil(t, secondBlock)
	secondCert, err := x509.ParseCertificate(secondBlock.Bytes)
	require.NoError(t, err)
	assert.NotEqual(t, crossSigned.SerialNumber.String(), secondCert.SerialNumber.String())
}

func TestCrossSignRoot_Errors(t *testing.T) {
	adapter := newRealAdapter(t)
	ctx := context.Background()

	t.Run("empty input", func(t *testing.T) {
		_, err := adapter.CrossSignRoot(ctx, nil)
		assert.ErrorIs(t, err, ErrCAServiceAdapterInvalidPEM)
	})

	t.Run("not a certificate", func(t *testing.T) {
		_, err := adapter.CrossSignRoot(ctx, []byte("-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n"))
		assert.ErrorIs(t, err, ErrCAServiceAdapterInvalidPEM)
	})

	t.Run("garbage bytes", func(t *testing.T) {
		_, err := adapter.CrossSignRoot(ctx, []byte("not a certificate at all"))
		assert.ErrorIs(t, err, ErrCAServiceAdapterInvalidPEM)
	})

	t.Run("nil CA", func(t *testing.T) {
		empty := &caServiceAdapter{}
		_, err := empty.CrossSignRoot(ctx, []byte("x"))
		assert.ErrorIs(t, err, ErrCAServiceAdapterNilCA)
	})
}

// =============================================================================
// IssuerChainPEM
// =============================================================================

func TestIssuerChainPEM_RealCA(t *testing.T) {
	adapter := newRealAdapter(t)
	ctx := context.Background()

	// Issue a leaf from the real CA, then resolve its chain.
	leafResp, err := adapter.IssueCertificate(ctx, newLeafIssueRequest("chain-leaf.example.com"))
	require.NoError(t, err)
	require.NotEmpty(t, leafResp.CertificatePEM)

	chain, err := adapter.IssuerChainPEM(ctx, leafResp.CertificatePEM)
	require.NoError(t, err)
	require.Len(t, chain, 1, "a leaf under a single-tier root has exactly one issuer")

	block, _ := pem.Decode(chain[0])
	require.NotNil(t, block)
	issuer, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	caCert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)
	assert.Equal(t, caCert.Subject.CommonName, issuer.Subject.CommonName)
	assert.True(t, issuer.IsCA)

	leafBlock, _ := pem.Decode(leafResp.CertificatePEM)
	require.NotNil(t, leafBlock)
	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	require.NoError(t, err)
	require.NoError(t, leaf.CheckSignatureFrom(issuer))
}

func TestIssuerChainPEM_SelfSignedHasEmptyChain(t *testing.T) {
	adapter := newRealAdapter(t)

	caCert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw})

	chain, err := adapter.IssuerChainPEM(context.Background(), caPEM)
	require.NoError(t, err)
	assert.Empty(t, chain, "a self-signed root has no issuers above it")
}

func TestIssuerChainPEM_Errors(t *testing.T) {
	adapter := newRealAdapter(t)
	ctx := context.Background()

	t.Run("empty input", func(t *testing.T) {
		_, err := adapter.IssuerChainPEM(ctx, nil)
		assert.ErrorIs(t, err, ErrCAServiceAdapterInvalidPEM)
	})

	t.Run("malformed PEM", func(t *testing.T) {
		_, err := adapter.IssuerChainPEM(ctx, []byte("still not a certificate"))
		assert.ErrorIs(t, err, ErrCAServiceAdapterInvalidPEM)
	})

	t.Run("unknown issuer", func(t *testing.T) {
		// A foreign root's child references an issuer the local store has
		// never seen and whose AIA extension is absent, so resolution must
		// fail rather than return a truncated chain.
		foreign := newForeignSignedLeafPEM(t)
		_, err := adapter.IssuerChainPEM(ctx, foreign)
		assert.ErrorIs(t, err, ErrCAChainIssuerNotFound)
	})

	t.Run("nil CA", func(t *testing.T) {
		empty := &caServiceAdapter{}
		_, err := empty.IssuerChainPEM(ctx, []byte("x"))
		assert.ErrorIs(t, err, ErrCAServiceAdapterNilCA)
	})
}

// TestIssuerChainPEM_ReplacedCAOfTheSameName resolves a leaf against a CA that
// has the name of the leaf's issuer and another key: the state after a CA was
// replaced by one of the same name.
func TestIssuerChainPEM_ReplacedCAOfTheSameName(t *testing.T) {
	ctx := context.Background()
	oldCA := newRealAdapter(t)
	newCA := newRealAdapter(t)

	leafResp, err := oldCA.IssueCertificate(ctx, newLeafIssueRequest("replaced-ca-leaf.example.com"))
	require.NoError(t, err)

	chain, err := newCA.IssuerChainPEM(ctx, leafResp.CertificatePEM)
	require.ErrorIs(t, err, ErrCAChainIssuerNotFound)
	assert.Nil(t, chain, "no part of a chain may be returned")

	chain, err = oldCA.IssuerChainPEM(ctx, leafResp.CertificatePEM)
	require.NoError(t, err)
	oldCACert, err := oldCA.getCA().CACertificate()
	require.NoError(t, err)
	requireVerifiedChain(t, leafResp.CertificatePEM, chain, oldCACert)
}

// TestIssuerChainPEM_IssuerSharesTheSubjectCommonName proves that a
// certificate is not taken for self-signed because of its names.
func TestIssuerChainPEM_IssuerSharesTheSubjectCommonName(t *testing.T) {
	const commonName = "shared-name.example.com"

	for _, tc := range []struct {
		name    string
		leafOrg string
	}{
		{name: "different organizations", leafOrg: "Leaf Org"},
		{name: "equal full subjects", leafOrg: "CA Org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := newRealAdapter(t)
			root := newChainCert(t, pkix.Name{CommonName: commonName, Organization: []string{"CA Org"}}, true, nil)
			leaf := newChainCert(t, pkix.Name{CommonName: commonName, Organization: []string{tc.leafOrg}}, false, root)
			require.NoError(t, adapter.getCA().CertStore().StoreCertificate(root.cert))

			chain, err := adapter.IssuerChainPEM(context.Background(), leaf.pem())
			require.NoError(t, err)
			requireVerifiedChain(t, leaf.pem(), chain, root.cert)
		})
	}
}

func TestIssuerChainPEM_EveryLinkVerifies(t *testing.T) {
	adapter := newRealAdapter(t)
	root := newChainCert(t, pkix.Name{CommonName: "Chain Root CA"}, true, nil)
	intermediate := newChainCert(t, pkix.Name{CommonName: "Chain Intermediate CA"}, true, root)
	leaf := newChainCert(t, pkix.Name{CommonName: "two-tier-leaf.example.com"}, false, intermediate)

	store := adapter.getCA().CertStore()
	require.NoError(t, store.StoreCertificate(root.cert))
	require.NoError(t, store.StoreCertificate(intermediate.cert))

	chain, err := adapter.IssuerChainPEM(context.Background(), leaf.pem())
	require.NoError(t, err)
	requireVerifiedChain(t, leaf.pem(), chain, intermediate.cert, root.cert)
}

// TestIssuerChainPEM_StoreEntryIsNotTheIssuer proves that another certificate
// under the CA's common name does not hide the CA's own certificate.
func TestIssuerChainPEM_StoreEntryIsNotTheIssuer(t *testing.T) {
	ctx := context.Background()
	adapter := newRealAdapter(t)
	caCert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)

	leafResp, err := adapter.IssueCertificate(ctx, newLeafIssueRequest("hidden-ca-leaf.example.com"))
	require.NoError(t, err)

	other := newChainCert(t, caCert.Subject, true, nil)
	store := adapter.getCA().CertStore()
	require.NoError(t, store.StoreCertificate(other.cert))
	held, err := store.GetCertificate(caCert.Subject.CommonName)
	require.NoError(t, err)
	require.Equal(t, other.cert.Raw, held.Raw, "the store must hold the other certificate")

	chain, err := adapter.IssuerChainPEM(ctx, leafResp.CertificatePEM)
	require.NoError(t, err)
	requireVerifiedChain(t, leafResp.CertificatePEM, chain, caCert)
}

func TestIssuerChainPEM_SelfSignedNonCAHasEmptyChain(t *testing.T) {
	adapter := newRealAdapter(t)
	selfSigned := newChainCert(t, pkix.Name{CommonName: "self-signed-leaf.example.com"}, false, nil)

	chain, err := adapter.IssuerChainPEM(context.Background(), selfSigned.pem())
	require.NoError(t, err)
	assert.Empty(t, chain, "a self-signed certificate has no issuers above it")
}

// chainCert is a certificate made with crypto/x509, with its key.
type chainCert struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// pem returns the certificate in PEM form.
func (c *chainCert) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.cert.Raw})
}

// newChainCert makes a certificate for subject, signed by issuer, or
// self-signed when issuer is nil.
func newChainCert(t *testing.T, subject pkix.Name, isCA bool, issuer *chainCert) *chainCert {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	if isCA {
		template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	}

	parent, signer := template, key
	if issuer != nil {
		parent, signer = issuer.cert, issuer.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &chainCert{cert: cert, key: key}
}

// requireVerifiedChain requires chain to be exactly want, issuer first, and
// each certificate, from the leaf up, to be signed by the next one.
func requireVerifiedChain(t *testing.T, leafPEM []byte, chain [][]byte, want ...*x509.Certificate) {
	t.Helper()

	require.Len(t, chain, len(want))
	current, err := parseCertificatePEM(leafPEM)
	require.NoError(t, err)
	for i := range want {
		issuer, err := parseCertificatePEM(chain[i])
		require.NoError(t, err)
		require.Equal(t, want[i].Raw, issuer.Raw, "chain entry %d", i)
		require.NoError(t, current.CheckSignatureFrom(issuer), "chain link %d", i)
		current = issuer
	}
}

// newForeignSignedLeafPEM builds a leaf signed by a throwaway CA that the
// adapter's certificate store does not contain.
func newForeignSignedLeafPEM(t *testing.T) []byte {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Nowhere CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "orphan-leaf.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
}

// =============================================================================
// IssueDeviceIdentityCert
// =============================================================================

func TestIssueDeviceIdentityCert_EK_RealCA(t *testing.T) {
	adapter := newRealAdapter(t)

	issued, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeEK,
		DeviceID: "device-ek-0001",
		EKPub:    newPKIXPublicKeyPEM(t),
	})
	require.NoError(t, err)
	require.NotNil(t, issued)
	require.NotEmpty(t, issued.CertificatePEM)
	assert.NotEmpty(t, issued.SerialNumber)

	block, _ := pem.Decode(issued.CertificatePEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	caCert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)
	require.NoError(t, cert.CheckSignatureFrom(caCert),
		"the EK certificate must be signed by the real CA")
	assert.False(t, issued.NotAfter.IsZero())
}

// TestCertificateService_IssueDeviceIdentity_SystemTenantRealCA drives a
// system-tenant device identity from the service facade through the
// production adapter onto a real go-xkms CA (Codex 7420 P1 4, #1893). The
// pinned XKMS TCG issuers stamp the request's tenant into the certificate and
// refuse none, so the facade must name the literal system tenant, not the
// services' "" platform scope, and the adapter must forward it to the CA.
//
// An EK or AK request carries a bare public key, which is no evidence that
// the key is held by a TPM: the facade refuses it, the system tenant
// included, and nothing reaches the CA. An IDevID still issues.
func TestCertificateService_IssueDeviceIdentity_SystemTenantRealCA(t *testing.T) {
	refused := []struct {
		name string
		req  *service.IssueDeviceIdentityRequest
	}{
		{"EK", &service.IssueDeviceIdentityRequest{
			Type:     service.DeviceIdentityTypeEK,
			DeviceID: "device-ek-system",
			EKPub:    newPKIXPublicKeyPEM(t),
		}},
		{"AK", &service.IssueDeviceIdentityRequest{
			Type:     service.DeviceIdentityTypeAK,
			DeviceID: "device-ak-system",
			AKPub:    newPKIXPublicKeyPEM(t),
		}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			realCA := newRealSoftwareCA(t)
			recorder := &tenantRecordingCA{TrustedCA: realCA, tcg: realCA.(tcgIssuer)}
			adapter, err := newCAServiceAdapter(recorder)
			require.NoError(t, err)
			certs := service.NewCertificateService(adapter)

			resp, err := certs.IssueDeviceIdentity(tenantctx.WithSystem(context.Background()), tc.req)
			var evidence *service.DeviceIdentityEvidenceRequiredError
			require.True(t, errors.As(err, &evidence), "err = %v, want *service.DeviceIdentityEvidenceRequiredError", err)
			assert.Nil(t, resp)
			assert.Empty(t, recorder.tenants, "a refused request must not reach the CA")
		})
	}

	for _, tc := range []struct {
		name string
		req  func(t *testing.T) *service.IssueDeviceIdentityRequest
	}{
		{"IDevID", func(t *testing.T) *service.IssueDeviceIdentityRequest {
			csr, err := xkmssdk.PackIDevIDCSR(&xkmssdk.TCG_CSR_IDEVID{})
			require.NoError(t, err)
			return &service.IssueDeviceIdentityRequest{
				Type:     service.DeviceIdentityTypeIDevID,
				DeviceID: "device-idevid-system",
				CSRPEM:   csr,
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			realCA := newRealSoftwareCA(t)
			recorder := &idevidTenantRecordingCA{iakIssuingCA: &iakIssuingCA{TrustedCA: realCA, tcg: realCA.(tcgIssuer)}}
			adapter, err := newCAServiceAdapter(recorder)
			require.NoError(t, err)
			certs := service.NewCertificateService(adapter)

			resp, err := certs.IssueDeviceIdentity(tenantctx.WithSystem(context.Background()), tc.req(t))
			require.NoError(t, err)

			block, _ := pem.Decode(resp.CertificatePEM)
			require.NotNil(t, block)
			cert, err := x509.ParseCertificate(block.Bytes)
			require.NoError(t, err)
			caCert, err := realCA.CACertificate()
			require.NoError(t, err)
			require.NoError(t, cert.CheckSignatureFrom(caCert),
				"the device certificate must be signed by the real CA")

			require.Len(t, recorder.tenants, 1, "exactly one TCG issuance must reach the CA")
			assert.Equal(t, qrdbsdk.SystemTenantID, recorder.tenants[0],
				"the CA must be asked to issue in the literal system tenant")
		})
	}
}

// idevidTenantRecordingCA is an iakIssuingCA that records the tenant of every
// IDevID signing request it is handed.
type idevidTenantRecordingCA struct {
	*iakIssuingCA
	tenants []string
}

func (r *idevidTenantRecordingCA) SignTCGCSRIDevID(ctx context.Context, csr *xkmssdk.TCG_CSR_IDEVID, req *xkmssdk.TrustedCACertificateRequest) ([]byte, []byte, error) {
	r.tenants = append(r.tenants, req.TenantID)
	return r.iakIssuingCA.SignTCGCSRIDevID(ctx, csr, req)
}

// tenantRecordingCA is a real CA that records the tenant of every TCG
// issuance request it is handed, so a test can see what the CA stamps.
type tenantRecordingCA struct {
	xkmssdk.TrustedCA
	tcg     tcgIssuer
	tenants []string
}

func (r *tenantRecordingCA) IssueEKCertificate(ctx context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	r.tenants = append(r.tenants, req.TenantID)
	return r.tcg.IssueEKCertificate(ctx, req, pub)
}

func (r *tenantRecordingCA) IssueAKCertificate(ctx context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	r.tenants = append(r.tenants, req.TenantID)
	return r.tcg.IssueAKCertificate(ctx, req, pub)
}

func (r *tenantRecordingCA) SignTCGCSRIDevID(ctx context.Context, csr *xkmssdk.TCG_CSR_IDEVID, req *xkmssdk.TrustedCACertificateRequest) ([]byte, []byte, error) {
	r.tenants = append(r.tenants, req.TenantID)
	return r.tcg.SignTCGCSRIDevID(ctx, csr, req)
}

// bundleFailingTCGCA pairs the fakeTrustedCA double, whose CABundle read
// fails, with a real TCG issuer so device identity issuance reaches the
// bundle read.
type bundleFailingTCGCA struct {
	*fakeTrustedCA
	tcgIssuer
}

func TestIssueDeviceIdentityCert_BundleError(t *testing.T) {
	tcg, ok := newRealSoftwareCA(t).(tcgIssuer)
	require.True(t, ok, "the real CA must implement the TCG surface")
	fake := newFakeTrustedCA(t)
	cause := errors.New("bundle unreadable")
	fake.bundleErr = cause
	adapter, err := newCAServiceAdapter(&bundleFailingTCGCA{fakeTrustedCA: fake, tcgIssuer: tcg})
	require.NoError(t, err)

	issued, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeEK,
		DeviceID: "device-ek-bundle-error",
		EKPub:    newPKIXPublicKeyPEM(t),
	})
	assert.Nil(t, issued, "no certificate may be returned when the CA bundle cannot be read")
	requireBundleError(t, err, cause)
}

func TestIssueDeviceIdentityCert_AK_RealCA(t *testing.T) {
	adapter := newRealAdapter(t)

	issued, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeAK,
		DeviceID: "device-ak-0001",
		AKPub:    newPKIXPublicKeyPEM(t),
	})
	require.NoError(t, err)
	require.NotEmpty(t, issued.CertificatePEM)

	block, _ := pem.Decode(issued.CertificatePEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	caCert, err := adapter.getCA().CACertificate()
	require.NoError(t, err)
	require.NoError(t, cert.CheckSignatureFrom(caCert))
}

func TestIssueDeviceIdentityCert_IDevIDRejectsUnverifiableCSR(t *testing.T) {
	adapter := newRealAdapter(t)

	// A TCG-CSR-IDEVID that does not unmarshal must be rejected before any
	// signing occurs. The CA never signs an unverified device CSR.
	_, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeIDevID,
		DeviceID: "device-idevid-0001",
		CSR:      []byte("this is not a packed TCG-CSR-IDEVID"),
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrCAInvalidTCGCSR)
}

// iakIssuingCA is a real CA whose SignTCGCSRIDevID issues two genuine
// certificates from the wrapped CA, CN "iak" and CN "idevid", so a test can
// see which one lands in which field of the issued device identity.
type iakIssuingCA struct {
	xkmssdk.TrustedCA
	tcg tcgIssuer
}

func (c *iakIssuingCA) IssueEKCertificate(ctx context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	return c.tcg.IssueEKCertificate(ctx, req, pub)
}

func (c *iakIssuingCA) IssueAKCertificate(ctx context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	return c.tcg.IssueAKCertificate(ctx, req, pub)
}

func (c *iakIssuingCA) SignTCGCSRIDevID(ctx context.Context, _ *xkmssdk.TCG_CSR_IDEVID, _ *xkmssdk.TrustedCACertificateRequest) ([]byte, []byte, error) {
	issue := func(cn string) ([]byte, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		cert, err := c.tcg.IssueAKCertificate(ctx, &xkmssdk.TrustedCACertificateRequest{
			Subject: xkmssdk.TrustedCASubject{CommonName: cn},
			Valid:   1,
		}, key.Public())
		if err != nil {
			return nil, err
		}
		return cert.Raw, nil
	}
	iakDER, err := issue("iak")
	if err != nil {
		return nil, nil, err
	}
	idevidDER, err := issue("idevid")
	if err != nil {
		return nil, nil, err
	}
	return iakDER, idevidDER, nil
}

func TestIssueDeviceIdentityCert_IDevIDReturnsTheIAK(t *testing.T) {
	realCA := newRealSoftwareCA(t)
	adapter, err := newCAServiceAdapter(&iakIssuingCA{TrustedCA: realCA, tcg: realCA.(tcgIssuer)})
	require.NoError(t, err)

	csr, err := xkmssdk.PackIDevIDCSR(&xkmssdk.TCG_CSR_IDEVID{})
	require.NoError(t, err)

	issued, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeIDevID,
		DeviceID: "device-idevid-0001",
		CSR:      csr,
	})
	require.NoError(t, err)

	iak, err := parseCertificatePEM(issued.IAKCertificatePEM)
	require.NoError(t, err, "IssueDeviceIdentityCert must return the IAK certificate")
	assert.Equal(t, "iak", iak.Subject.CommonName)

	idevid, err := parseCertificatePEM(issued.CertificatePEM)
	require.NoError(t, err)
	assert.Equal(t, "idevid", idevid.Subject.CommonName)
}

func TestIssueDeviceIdentityCert_Errors(t *testing.T) {
	adapter := newRealAdapter(t)
	ctx := context.Background()

	t.Run("nil request", func(t *testing.T) {
		_, err := adapter.IssueDeviceIdentityCert(ctx, nil)
		assert.ErrorIs(t, err, ErrCAServiceAdapterNilRequest)
	})

	t.Run("nil CA", func(t *testing.T) {
		empty := &caServiceAdapter{}
		_, err := empty.IssueDeviceIdentityCert(ctx, &service.DeviceIdentityIssuance{
			Type: service.DeviceIdentityTypeEK, DeviceID: "d",
		})
		assert.ErrorIs(t, err, ErrCAServiceAdapterNilCA)
	})

	t.Run("unknown identity type", func(t *testing.T) {
		_, err := adapter.IssueDeviceIdentityCert(ctx, &service.DeviceIdentityIssuance{
			Type: "tpm-quote", DeviceID: "d",
		})
		assert.ErrorIs(t, err, service.ErrCertExtUnknownIdentityType)
	})

	t.Run("malformed EK public key", func(t *testing.T) {
		_, err := adapter.IssueDeviceIdentityCert(ctx, &service.DeviceIdentityIssuance{
			Type: service.DeviceIdentityTypeEK, DeviceID: "d", EKPub: []byte("nope"),
		})
		assert.ErrorIs(t, err, ErrCAInvalidPublicKey)
	})

	t.Run("missing AK public key", func(t *testing.T) {
		_, err := adapter.IssueDeviceIdentityCert(ctx, &service.DeviceIdentityIssuance{
			Type: service.DeviceIdentityTypeAK, DeviceID: "d",
		})
		assert.ErrorIs(t, err, ErrCAInvalidPublicKey)
	})
}

// TestIssueDeviceIdentityCert_NonTCGCAFailsClosed proves the drift path: a CA
// that satisfies TrustedCA but NOT the TCG surface must be refused, not
// silently treated as capable.
func TestIssueDeviceIdentityCert_NonTCGCAFailsClosed(t *testing.T) {
	adapter := &caServiceAdapter{ca: &nonTCGTrustedCA{TrustedCA: newRealSoftwareCA(t)}}

	_, err := adapter.IssueDeviceIdentityCert(context.Background(), &service.DeviceIdentityIssuance{
		Type:     service.DeviceIdentityTypeEK,
		DeviceID: "device-ek-0002",
		EKPub:    newPKIXPublicKeyPEM(t),
	})
	assert.ErrorIs(t, err, ErrCADeviceIdentityUnsupported)
}

// nonTCGTrustedCA wraps a real CA and shadows the three TCG methods with
// signatures that deliberately do NOT match tcgIssuer, modelling exactly the
// signature drift that broke enroll-01 upstream. The wrapper therefore
// satisfies xkmssdk.TrustedCA but not tcgIssuer.
type nonTCGTrustedCA struct {
	xkmssdk.TrustedCA
}

func (c *nonTCGTrustedCA) IssueEKCertificate() error   { return nil }
func (c *nonTCGTrustedCA) IssueAKCertificate() error   { return nil }
func (c *nonTCGTrustedCA) SignTCGCSRIDevID() error     { return nil }
func (c *nonTCGTrustedCA) VerifyTCGCSRIDevID() error   { return nil }
func (c *nonTCGTrustedCA) unusedDriftGuardMarker() int { return 0 }

// =============================================================================
// Helpers
// =============================================================================

// newLeafIssueRequest builds a minimal leaf issuance request for the adapter's
// existing IssueCertificate path, used to obtain a real CA-signed leaf.
func newLeafIssueRequest(commonName string) *xkmstransport.IssueCertificateRequest {
	return &xkmstransport.IssueCertificateRequest{
		CommonName:   commonName,
		Organization: "Automate The Things",
		ValidityDays: 30,
		Algorithm:    "ecdsa-p256",
	}
}
