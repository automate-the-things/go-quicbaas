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
	"testing"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// trustDomainCAService is a CA client that stamps tenant SPIFFE IDs under
// trustDomain, as the node's CA adapter does, and counts the calls it gets.
type trustDomainCAService struct {
	*mockCAService
	trustDomain string
	signs       int
	issues      int
}

func (m *trustDomainCAService) SPIFFETrustDomain() string { return m.trustDomain }

func newTrustDomainCAService(trustDomain string) *trustDomainCAService {
	m := &trustDomainCAService{trustDomain: trustDomain}
	m.mockCAService = &mockCAService{
		signCSRFunc: func(_ context.Context, _ *xkmstransport.SignCSRRequest) (*xkmstransport.SignCSRResponse, error) {
			m.signs++
			return &xkmstransport.SignCSRResponse{SerialNumber: "01"}, nil
		},
		issueCertificateFunc: func(_ context.Context, _ *xkmstransport.IssueCertificateRequest) (*xkmstransport.IssueCertificateResponse, error) {
			m.issues++
			return &xkmstransport.IssueCertificateResponse{SerialNumber: "02"}, nil
		},
	}
	return m
}

const serviceKindTestCSR = "-----BEGIN CERTIFICATE REQUEST-----\ncsr\n-----END CERTIFICATE REQUEST-----"

// On a node with a SPIFFE trust domain, the certificate service a tenant
// reaches with certs:generate refuses a profile that would stamp a
// service-kind SPIFFE ID, as the trusted CA routes do, and the CA gets no
// call. The client profile still issues.
func TestCertificateService_RefusesServiceKindOnATrustDomainNode(t *testing.T) {
	ca := newTrustDomainCAService("example.test")
	svc := createTestService(t, func(b *serviceBuilder) { b.caService = ca })
	defer svc.Close()
	certs := svc.Certificate()
	require.NotNil(t, certs)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	for _, usage := range []string{"server", ""} {
		_, signErr := certs.SignCSR(ctx, &SignCSRRequest{CSRPEM: serviceKindTestCSR, Usage: usage})
		_, issueErr := certs.IssueCertificate(ctx, &IssueCertificateRequest{CommonName: "svc", Usage: usage})
		for _, err := range []error{signErr, issueErr} {
			var refused *ServiceKindRefusedError
			require.ErrorAs(t, err, &refused, "usage %q", usage)
			assert.Equal(t, errors.ErrForbidden, refused.ErrorCode())
			assert.Equal(t, "server", refused.Profile)
		}
	}
	assert.Zero(t, ca.signs, "the CA signed a refused CSR")
	assert.Zero(t, ca.issues, "the CA issued a refused certificate")

	_, err := certs.SignCSR(ctx, &SignCSRRequest{CSRPEM: serviceKindTestCSR, Usage: "client"})
	require.NoError(t, err)
	_, err = certs.IssueCertificate(ctx, &IssueCertificateRequest{CommonName: "alice", Usage: "client"})
	require.NoError(t, err)
	assert.Equal(t, 1, ca.signs)
	assert.Equal(t, 1, ca.issues)
}

// Without a trust domain the CA stamps no SPIFFE ID, so nothing is refused.
func TestCertificateService_NoTrustDomainRefusesNothing(t *testing.T) {
	ca := newTrustDomainCAService("")
	svc := createTestService(t, func(b *serviceBuilder) { b.caService = ca })
	defer svc.Close()
	certs := svc.Certificate()
	require.NotNil(t, certs)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err := certs.SignCSR(ctx, &SignCSRRequest{CSRPEM: serviceKindTestCSR, Usage: "server"})
	require.NoError(t, err)
	_, err = certs.IssueCertificate(ctx, &IssueCertificateRequest{CommonName: "svc", Usage: "server"})
	require.NoError(t, err)
	assert.Equal(t, 1, ca.signs)
	assert.Equal(t, 1, ca.issues)
}
