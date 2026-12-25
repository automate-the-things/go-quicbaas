// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	stderrors "errors"
	"math/big"
	"testing"
	"time"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// newVerifyOutcomeService returns a certificate service over a real CA that
// answers each verb the issue and verify steps reach.
func newVerifyOutcomeService(t *testing.T, caCommonName string) CertificateService {
	t.Helper()
	ca := xkmsca.NewCAService(t, caCommonName)
	return NewCertificateService(&mockCAService{
		issueCertificateFunc: ca.IssueCertificate,
		getCACertificateFunc: ca.GetCACertificate,
		isRevokedFunc:        ca.IsRevoked,
	})
}

// TestCertificateService_VerifyCertificateAcceptsEachUsage pins that the
// extended key usage does not decide the answer: a client certificate of this
// CA is as valid as a server certificate, until it is revoked. The
// certificates come from SignCSR, where the CA honours the requested profile.
func TestCertificateService_VerifyCertificateAcceptsEachUsage(t *testing.T) {
	ctx := systemTenantCtx()
	ca := xkmsca.NewCAService(t, "QuicBaaS #1661 Usage Root CA")
	svc := NewCertificateService(&mockCAService{
		signCSRFunc:           ca.SignCSR,
		revokeCertificateFunc: ca.RevokeCertificate,
		getCACertificateFunc:  ca.GetCACertificate,
		isRevokedFunc:         ca.IsRevoked,
	})

	for _, usage := range []string{"server", "client"} {
		t.Run(usage, func(t *testing.T) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
				Subject: pkix.Name{CommonName: usage + ".example.com"},
			}, key)
			require.NoError(t, err)
			signed, err := svc.SignCSR(ctx, &SignCSRRequest{
				CSRPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})),
				Usage:  usage,
			})
			require.NoError(t, err)
			block, _ := pem.Decode([]byte(signed.CertificatePEM))
			require.NotNil(t, block, "signed certificate is not PEM")
			cert, err := x509.ParseCertificate(block.Bytes)
			require.NoError(t, err)

			if usage == "client" {
				require.Contains(t, cert.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
				require.NotContains(t, cert.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
			}

			resp, err := svc.VerifyCertificate(ctx, &VerifyCertificateRequest{CertificatePEM: signed.CertificatePEM})
			require.NoError(t, err)
			require.True(t, resp.Valid, "VerifyCertificate = invalid (%s), want valid", resp.ErrorMessage)

			if usage != "client" {
				return
			}
			revoked, err := svc.RevokeCertificate(ctx, &RevokeCertificateRequest{SerialNumber: cert.SerialNumber.Text(16)})
			require.NoError(t, err)
			require.True(t, revoked.Success)

			resp, err = svc.VerifyCertificate(ctx, &VerifyCertificateRequest{CertificatePEM: signed.CertificatePEM})
			require.NoError(t, err)
			assert.False(t, resp.Valid, "VerifyCertificate accepted a revoked client certificate")
			assert.Equal(t, "certificate is revoked", resp.ErrorMessage)
		})
	}
}

// TestCertificateService_VerifyCertificateRefusesAnotherIssuer pins that a
// certificate of another CA is refused as a certificate, not as an error.
func TestCertificateService_VerifyCertificateRefusesAnotherIssuer(t *testing.T) {
	ctx := systemTenantCtx()
	svc := newVerifyOutcomeService(t, "QuicBaaS #1661 Own Root CA")
	other := newVerifyOutcomeService(t, "QuicBaaS #1661 Other Root CA")

	issued, err := other.IssueCertificate(ctx, &IssueCertificateRequest{
		CommonName: "foreign.example.com",
		Usage:      "client",
	})
	require.NoError(t, err)

	resp, err := svc.VerifyCertificate(ctx, &VerifyCertificateRequest{CertificatePEM: issued.CertificatePEM})
	require.NoError(t, err)
	assert.False(t, resp.Valid, "VerifyCertificate accepted a certificate of another CA")
	assert.NotEmpty(t, resp.ErrorMessage)
}

// TestCertificateService_VerifyCertificateLookupFailureIsAnError pins that a CA
// that could not be asked is an error, never an invalid certificate.
func TestCertificateService_VerifyCertificateLookupFailureIsAnError(t *testing.T) {
	ctx := systemTenantCtx()
	errLookup := stderrors.New("CA did not answer")

	cases := []struct {
		name      string
		fault     func(m *mockCAService)
		wantCause error
	}{
		{
			name: "revocation lookup fails",
			fault: func(m *mockCAService) {
				m.isRevokedFunc = func(context.Context, *xkmstransport.IsRevokedRequest) (*xkmstransport.IsRevokedResponse, error) {
					return nil, errLookup
				}
			},
			wantCause: errLookup,
		},
		{
			name: "CA certificate lookup fails",
			fault: func(m *mockCAService) {
				m.getCACertificateFunc = func(context.Context, *xkmstransport.GetCACertificateRequest) (*xkmstransport.GetCACertificateResponse, error) {
					return nil, errLookup
				}
			},
			wantCause: errLookup,
		},
		{
			name: "CA certificate does not parse",
			fault: func(m *mockCAService) {
				m.getCACertificateFunc = func(context.Context, *xkmstransport.GetCACertificateRequest) (*xkmstransport.GetCACertificateResponse, error) {
					return &xkmstransport.GetCACertificateResponse{CertificatePEM: []byte("not a certificate")}, nil
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock, caKey, caCert := newTestMockCAService(t)
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			template := &x509.Certificate{
				SerialNumber: big.NewInt(123),
				Subject:      pkix.Name{CommonName: "test"},
				NotBefore:    time.Now().Add(-time.Minute),
				NotAfter:     time.Now().Add(24 * time.Hour),
			}
			certDER, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
			require.NoError(t, err)
			certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}))

			tc.fault(mock)
			resp, err := NewCertificateService(mock).VerifyCertificate(ctx, &VerifyCertificateRequest{CertificatePEM: certPEM})
			require.Error(t, err)
			assert.Nil(t, resp)
			var qbErr *errors.QBError
			require.True(t, stderrors.As(err, &qbErr), "want a *errors.QBError, got %T", err)
			assert.Equal(t, errors.ErrInternal, qbErr.Code)
			if tc.wantCause != nil {
				assert.True(t, stderrors.Is(err, tc.wantCause), "want cause %v, got %v", tc.wantCause, err)
			}
		})
	}
}
