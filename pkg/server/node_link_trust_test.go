//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"crypto/tls"
	"crypto/x509"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// nodeLinkLeaf returns the certificate cfg presents on the node link.
func nodeLinkLeaf(t *testing.T, cfg *tls.Config) *x509.Certificate {
	t.Helper()
	var cert *tls.Certificate
	switch {
	case len(cfg.Certificates) > 0:
		cert = &cfg.Certificates[0]
	case cfg.GetClientCertificate != nil:
		var err error
		cert, err = cfg.GetClientCertificate(&tls.CertificateRequestInfo{})
		require.NoError(t, err)
	}
	require.NotNil(t, cert, "the node link presents no certificate")
	require.NotEmpty(t, cert.Certificate)
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)
	return leaf
}

// The certificate the server really dials the node link with is a client
// certificate, and the node link trusts the node certificates the platform
// issues, verified by the node's identity.
func TestNodeLink_ServerCertificateAndIssuedNodeCertificate(t *testing.T) {
	t.Parallel()
	srv := newClientCATestServer(t, true, "")
	cfg := srv.nodeLinkClientTLS()
	require.NotNil(t, cfg)

	leaf := nodeLinkLeaf(t, cfg)
	require.True(t, slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageClientAuth),
		"the server's certificate carries %v, want clientAuth", leaf.ExtKeyUsage)

	issuer, err := service.NewXKMSFleetNodeCertIssuer(srv.xkmsCA)
	require.NoError(t, err)
	issued, err := issuer.IssueFleetNodeCertificate(context.Background(), &service.FleetNodeCertificateRequest{
		TenantID: "tenant-a",
		Hostname: "192.0.2.30",
	})
	require.NoError(t, err)
	defer issued.PrivateKey.Destroy()
	_, err = issued.ParsedCert.Verify(x509.VerifyOptions{
		Roots:     cfg.RootCAs,
		DNSName:   issued.ParsedCert.Subject.CommonName,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	require.NoError(t, err, "an issued node certificate must verify on the node link")
}

// A certificate from a CA the listener accepts client certificates from, but
// that does not sign fleet nodes (the PIV login CA, the operator
// tls_client_auth CA), is refused as a node.
func TestNodeLink_ListenerOnlyClientCAIsRefusedAsANode(t *testing.T) {
	t.Parallel()
	srv := newClientCATestServer(t, true, "")
	foreign := buildSelfSignedTLSCert(t)
	foreignLeaf, err := x509.ParseCertificate(foreign.Certificate[0])
	require.NoError(t, err)
	srv.tlsConfig.ClientCAs.AddCert(foreignLeaf)

	cfg := srv.nodeLinkClientTLS()
	require.NotNil(t, cfg)
	_, err = foreignLeaf.Verify(x509.VerifyOptions{
		Roots:     cfg.RootCAs,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	})
	require.Error(t, err, "a listener-only client CA must not sign a node on the node link")
}
