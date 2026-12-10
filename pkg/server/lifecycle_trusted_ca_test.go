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
	"encoding/pem"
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
	assert.True(t, ok, "the adapter is the shared xkmsca servicer, not a REST-only type")
	// The embedded transport's Security().TCGCA() type-asserts the same adapter.
	_, ok = ca.(xkmstransport.TCGCAService)
	assert.True(t, ok, "the wired adapter also serves go-xkms's TCGCAService")
}

// The facade CA (gRPC, Unix and embedded) refuses a tenant-bound
// service-kind issuance as the MCP CA tools do, before the CA is reached.
func TestTrustedCAService_RefusesServiceKindIssuance(t *testing.T) {
	cfg := &config.Config{}
	cfg.IAM.SPIFFETrustDomain = "example.test"
	srv := &Server{xkmsCA: newFakeTrustedCA(t), config: cfg}
	ca := srv.trustedCAService()
	require.NotNil(t, ca)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	_, err := ca.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{
		CommonName:   "leaf.example.test",
		Profile:      "server",
		ValidityDays: 1,
	})
	var refused *xkmsca.XKMSCAServiceKindRefusedError
	require.ErrorAs(t, err, &refused, "a service-kind profile is refused on the facade CA")
}

// The facade CA resolves the CA per call, so it serves the CA UpdateCA
// rotated in rather than the one adopted at start.
func TestTrustedCAService_FollowsCARotation(t *testing.T) {
	adopted := newFakeTrustedCA(t)
	rotated := newFakeTrustedCA(t)
	srv := &Server{xkmsCA: adopted, config: &config.Config{}}
	ca := srv.trustedCAService()
	require.NotNil(t, ca)

	resp, err := ca.GetCACertificate(context.Background(), &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)
	assert.Equal(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: adopted.caCert.Raw}), resp.CertificatePEM)

	srv.caAdapter = &caServiceAdapter{ca: rotated}
	resp, err = ca.GetCACertificate(context.Background(), &xkmstransport.GetCACertificateRequest{})
	require.NoError(t, err)
	assert.Equal(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rotated.caCert.Raw}), resp.CertificatePEM,
		"the facade CA serves the rotated CA")
}
