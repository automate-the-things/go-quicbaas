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

//go:build integration

package embedded

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"

	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// TestTrustedCA_Embedded issues, checks and revokes a client certificate with
// the in-process node's CA, and is refused a service-kind identity.
func TestTrustedCA_Embedded(t *testing.T) {
	client := newEmbeddedClient(t)
	defer client.Close()
	ca := client.Security().TrustedCA()
	ctx := transport.ContextWithTenant(context.Background(), quicbaas.SystemTenantID)

	bundle, err := ca.GetCABundle(ctx, &xkmstransport.GetCABundleRequest{})
	require.NoError(t, err)
	assert.NotEmpty(t, bundle.BundlePEM)

	issued, err := ca.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{
		CommonName: uniqueKey("embedded-ca"), Profile: "client", ValidityDays: 1,
	})
	require.NoError(t, err)
	require.NotEmpty(t, issued.SerialNumber)

	is, err := ca.IsRevoked(ctx, &xkmstransport.IsRevokedRequest{SerialNumber: issued.SerialNumber})
	require.NoError(t, err)
	assert.False(t, is.Revoked)
	_, err = ca.RevokeCertificate(ctx, &xkmstransport.RevokeCertificateRequest{SerialNumber: issued.SerialNumber, Reason: 1})
	require.NoError(t, err)
	is, err = ca.IsRevoked(ctx, &xkmstransport.IsRevokedRequest{SerialNumber: issued.SerialNumber})
	require.NoError(t, err)
	assert.True(t, is.Revoked)

	_, err = ca.IssueCertificate(ctx, &xkmstransport.IssueCertificateRequest{
		CommonName: uniqueKey("embedded-svc"), Profile: "server", ValidityDays: 1,
	})
	require.Error(t, err, "a service-kind identity is refused")
}

// TestTCGCA_EmbeddedRefusesABareKey: an EK or AK request carries no evidence
// that its key is in a TPM, so the in-process node refuses it too.
func TestTCGCA_EmbeddedRefusesABareKey(t *testing.T) {
	client := newEmbeddedClient(t)
	defer client.Close()
	tcg := client.Security().TCGCA()
	ctx := transport.ContextWithTenant(context.Background(), quicbaas.SystemTenantID)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	_, err = tcg.IssueEKCertificate(ctx, &xkmstransport.IssueEKCertificateRequest{CommonName: uniqueKey("ek"), EKPublicKey: pub})
	require.ErrorContains(t, err, "evidence")
	_, err = tcg.IssueAKCertificate(ctx, &xkmstransport.IssueAKCertificateRequest{CommonName: uniqueKey("ak"), PublicKey: pub})
	require.ErrorContains(t, err, "evidence")
}
