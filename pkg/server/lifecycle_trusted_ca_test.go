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

package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmstransport "github.com/jeremyhahn/go-xkms/pkg/api/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The CA adapter the embedded, Unix and MCP transports serve does not depend
// on the rest build tag: this file carries no tag, so it runs in a build
// without REST too.
func TestTrustedCAService_ServesTheAdoptedCAWithoutTheRESTTag(t *testing.T) {
	assert.Nil(t, (&Server{}).trustedCAService(), "no CA adopted, no adapter")

	srv := &Server{xkmsCA: newFakeTrustedCA(t), config: &config.Config{}}
	ca := srv.trustedCAService()
	require.NotNil(t, ca)
	_, ok := ca.(xkmsca.Servicer)
	assert.True(t, ok, "the adapter is the shared go-xkms CA servicer, not a REST-only type")
	// The embedded transport's Security().TCGCA() type-asserts the same adapter.
	_, ok = ca.(xkmstransport.TCGCAService)
	assert.True(t, ok, "the wired adapter also serves go-xkms's TCGCAService")
}

// TestTrustedCAService_RefusesServiceKind: the adapter the gRPC, embedded and
// Unix transports serve refuses to mint a service-kind SPIFFE identity.
func TestTrustedCAService_RefusesServiceKind(t *testing.T) {
	cfg := &config.Config{}
	cfg.IAM.SPIFFETrustDomain = "example.test"
	ca := (&Server{xkmsCA: newRealSoftwareCA(t), config: cfg}).trustedCAService()
	require.NotNil(t, ca)
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, signErr := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{CSRPEM: newCSR(t, "svc"), Profile: "server"})
	_, issueErr := ca.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{CommonName: "svc", Profile: "server"})
	for _, err := range []error{signErr, issueErr} {
		var refused *xkmsca.XKMSCAServiceKindRefusedError
		require.ErrorAs(t, err, &refused)
	}
	_, err := ca.SignCSR(ctx, &xkmstransport.SignCSRRequest{CSRPEM: newCSR(t, "alice"), Profile: "client"})
	require.NoError(t, err)
}

// TestTrustedCAService_FollowsACARotation: an adapter handed out before the
// node adopts another CA serves the adopted one, not the retired one, whatever
// order the two happen in.
func TestTrustedCAService_FollowsACARotation(t *testing.T) {
	srv := &Server{config: &config.Config{}}
	srv.adoptCA(newRealSoftwareCA(t))
	held := srv.trustedCAService()
	require.NotNil(t, held)
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	before, err := held.GetCACertificate(ctx, &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)

	srv.adoptCA(newRealSoftwareCA(t))
	after, err := held.GetCACertificate(ctx, &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)
	want, err := srv.trustedCAService().GetCACertificate(ctx, &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)
	assert.NotEqual(t, before.CertificatePEM, after.CertificatePEM, "the retired CA still answers")
	assert.Equal(t, want.CertificatePEM, after.CertificatePEM)

	issued, err := held.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{CommonName: "alice", Profile: "client"})
	require.NoError(t, err)
	assert.Contains(t, string(issued.ChainPEM), string(after.CertificatePEM), "the leaf is issued by the adopted CA")
}
