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

package xkmsca

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// fakeTCGCA answers the TCG verbs; every other TCGCA method is the nil
// embedded interface and is never called by these tests.
type fakeTCGCA struct {
	xkmssdk.TCGCA
	cert       *x509.Certificate
	gotReq     *xkmssdk.TrustedCACertificateRequest
	gotPub     crypto.PublicKey
	gotPacked  []byte
	enrollment *xkmssdk.TCGEnrollmentResult
}

func (f *fakeTCGCA) IssueEKCertificate(_ context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	f.gotReq, f.gotPub = req, pub
	return f.cert, nil
}

func (f *fakeTCGCA) IssueAKCertificate(_ context.Context, req *xkmssdk.TrustedCACertificateRequest, pub crypto.PublicKey) (*x509.Certificate, error) {
	f.gotReq, f.gotPub = req, pub
	return f.cert, nil
}

func (f *fakeTCGCA) EnrollDevice(_ context.Context, packed []byte, req *xkmssdk.TrustedCACertificateRequest) (*xkmssdk.TCGEnrollmentResult, error) {
	f.gotReq, f.gotPacked = req, packed
	return f.enrollment, nil
}

// plainCA is a TrustedCA that is not a TCGCA.
type plainCA struct{ xkmssdk.TrustedCA }

func tcgTestKeyAndCert(t *testing.T) ([]byte, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(0x2a), Subject: pkix.Name{CommonName: "ek"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return pubDER, cert
}

// TestXKMSTCGCAServicer_DelegatesToTheTCGCA pins #1330's TCGCAService: each
// verb parses its wire input and delegates to the wired TCGCA.
func TestXKMSTCGCAServicer_DelegatesToTheTCGCA(t *testing.T) {
	ca := &fakeTCGCA{enrollment: &xkmssdk.TCGEnrollmentResult{IAKCertDER: []byte("IAK"), CredentialBlob: []byte("BLOB")}}
	svc := NewTCG(ca, "")
	require.NotNil(t, svc)
	ctx := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)

	enrolled, err := svc.EnrollDevice(ctx, &xkmstransport.EnrollDeviceRequest{CommonName: "dev-1", PackedCSR: []byte("PACKED")})
	require.NoError(t, err)
	assert.Equal(t, []byte("PACKED"), ca.gotPacked)
	assert.Equal(t, "dev-1", ca.gotReq.Subject.CommonName)
	assert.Equal(t, []byte("IAK"), enrolled.IAKCertDER)
	assert.Equal(t, []byte("BLOB"), enrolled.CredentialBlob)
}

// TestXKMSTCGCAServicer_Refusals covers the input checks and a CA that is
// not a TCGCA.
func TestXKMSTCGCAServicer_Refusals(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)
	svc := NewTCG(&fakeTCGCA{}, "")

	_, err := svc.IssueEKCertificate(ctx, nil)
	assert.ErrorIs(t, err, ErrXKMSCANilRequest)
	_, err = svc.IssueEKCertificate(ctx, &xkmstransport.IssueEKCertificateRequest{EKPublicKey: []byte{1}})
	assert.ErrorIs(t, err, ErrXKMSCAMissingCommonName)
	_, err = svc.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{CommonName: "ak"})
	assert.ErrorIs(t, err, ErrXKMSCAMissingPublicKey)
	_, err = svc.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{CommonName: "ak", PublicKey: []byte("not der")})
	var opErr *XKMSCAOperationError
	assert.ErrorAs(t, err, &opErr)
	_, err = svc.SignTCGCSR(ctx, &xkmstransport.SignTCGCSRRequest{CommonName: "d"})
	assert.ErrorIs(t, err, ErrXKMSCAMissingTCGCSR)
	_, err = svc.SignTCGCSR(ctx, &xkmstransport.SignTCGCSRRequest{CommonName: "d", TCGCSR: []byte{0}})
	assert.ErrorAs(t, err, &opErr)
	_, err = svc.EnrollDevice(ctx, &xkmstransport.EnrollDeviceRequest{CommonName: "d"})
	assert.ErrorIs(t, err, ErrXKMSCAMissingTCGCSR)

	_, err = NewTCG(&plainCA{}, "").EnrollDevice(ctx, &xkmstransport.EnrollDeviceRequest{CommonName: "d", PackedCSR: []byte{1}})
	assert.ErrorIs(t, err, ErrXKMSCATCGNotSupported)
	assert.Nil(t, NewTCG(nil, ""))
}

// TestXKMSTCGCAServicer_RefusesNonSystemTenants pins the safeguard
// CertificateService.IssueDeviceIdentity already applies: the pinned go-xkms
// records no issuing tenant on TCG certificates, so a tenant could never
// revoke one it was issued. Every TCG verb refuses a non-system tenant (and an
// unbound caller) before the CA is reached.
func TestXKMSTCGCAServicer_RefusesNonSystemTenants(t *testing.T) {
	pubDER, cert := tcgTestKeyAndCert(t)
	for name, ctx := range map[string]context.Context{
		"tenant":  tenantctx.WithTenant(context.Background(), "tenant-a"),
		"unbound": context.Background(),
		"named":   tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID),
	} {
		t.Run(name, func(t *testing.T) {
			ca := &fakeTCGCA{cert: cert, enrollment: &xkmssdk.TCGEnrollmentResult{}}
			svc := NewTCG(ca, "")
			tenant := ""
			if name == "named" {
				tenant = "tenant-a" // the system tenant asks for another tenant's certificate
			}
			_, err := svc.IssueEKCertificate(ctx, &xkmstransport.IssueEKCertificateRequest{CommonName: "d", EKPublicKey: pubDER, TenantID: tenant})
			require.Error(t, err)
			_, err = svc.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{CommonName: "d", PublicKey: pubDER, TenantID: tenant})
			require.Error(t, err)
			_, err = svc.SignTCGCSR(ctx, &xkmstransport.SignTCGCSRRequest{CommonName: "d", TCGCSR: []byte{1}, TenantID: tenant})
			require.Error(t, err)
			_, err = svc.EnrollDevice(ctx, &xkmstransport.EnrollDeviceRequest{CommonName: "d", PackedCSR: []byte{1}, TenantID: tenant})
			require.Error(t, err)
			if name != "named" {
				assert.ErrorIs(t, err, ErrXKMSCATCGTenantUnsupported)
			}
			assert.Nil(t, ca.gotReq, "the CA was reached for a refused tenant")
			assert.Nil(t, ca.gotPacked, "the CA was reached for a refused tenant")
		})
	}
}

// TestXKMSTCGCAServicer_BareKeyIsRefused: an EK or AK request carries only a
// public key, no evidence that the key is in a TPM. Even the system tenant is
// refused, and the CA signs nothing.
func TestXKMSTCGCAServicer_BareKeyIsRefused(t *testing.T) {
	pubDER, cert := tcgTestKeyAndCert(t)
	ca := &fakeTCGCA{cert: cert}
	svc := NewTCG(ca, "")
	ctx := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)

	ek, ekErr := svc.IssueEKCertificate(ctx, &xkmstransport.IssueEKCertificateRequest{CommonName: "dev-1", EKPublicKey: pubDER})
	assert.Nil(t, ek)
	ak, akErr := svc.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{CommonName: "ak-1", PublicKey: pubDER})
	assert.Nil(t, ak)
	for _, err := range []error{ekErr, akErr} {
		var evidence *XKMSCATCGEvidenceRequiredError
		require.ErrorAs(t, err, &evidence)
		assert.Equal(t, qberrors.ErrUnimplemented, evidence.ErrorCode())
	}
	assert.Nil(t, ca.gotReq, "the CA was reached without evidence")
	assert.Nil(t, ca.gotPub, "the CA was reached without evidence")
}


// TestTCGRefusalHelpers: the pre-checks return the servicer's own refusals,
// tenant and evidence, and nil for everything the servicer answers otherwise.
func TestTCGRefusalHelpers(t *testing.T) {
	pubDER, _ := tcgTestKeyAndCert(t)
	system := tenantctx.WithTenant(context.Background(), tenantctx.SystemTenantID)
	tenant := tenantctx.WithTenant(context.Background(), "tenant-a")

	assert.NoError(t, TCGTenantRefusal(system, "enroll device", "", ""))
	assert.ErrorIs(t, TCGTenantRefusal(tenant, "enroll device", "", ""), ErrXKMSCATCGTenantUnsupported)
	assert.ErrorIs(t, TCGTenantRefusal(tenant, "enroll device", "example.test", "tenant-a"), ErrXKMSCATCGTenantUnsupported)
	// A tenant the caller may not act for, and an unbound caller, are
	// answered by the servicer's tenant refusal: no pre-check refusal.
	assert.NoError(t, TCGTenantRefusal(tenant, "enroll device", "", "tenant-b"))
	assert.NoError(t, TCGTenantRefusal(context.Background(), "enroll device", "", ""))

	var evidence *XKMSCATCGEvidenceRequiredError
	assert.ErrorAs(t, BareKeyRefusal(system, "issue ek certificate", "", "", pubDER), &evidence)
	assert.Equal(t, qberrors.ErrUnimplemented, evidence.ErrorCode())
	assert.ErrorIs(t, BareKeyRefusal(tenant, "issue ek certificate", "", "", pubDER), ErrXKMSCATCGTenantUnsupported)
	assert.NoError(t, BareKeyRefusal(tenant, "issue ek certificate", "", "tenant-b", pubDER))
	assert.NoError(t, BareKeyRefusal(system, "issue ak certificate", "", "", nil))
	assert.NoError(t, BareKeyRefusal(system, "issue ak certificate", "", "", []byte("not der")))
}
