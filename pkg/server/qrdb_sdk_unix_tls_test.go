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

// It lives in the external test package because sdk/go imports pkg/server.
package server_test

import (
	"crypto/tls"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	quicbaassdk "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// TestServer_SDKQRDBDataOverTLSUnixSocket proves sdk/go's QRDBData() reaches
// the one node over a Unix socket served with TLS: a value written through
// the socket is read by the in-process client and back through the socket.
// gRPC verifies a unix:// target's certificate against "localhost", which
// the server's certificate names (server_cert_sans.go), as the test's does.
func TestServer_SDKQRDBDataOverTLSUnixSocket(t *testing.T) {
	ctx, emb, sock, clientTLS := server.QRDBUnixTLSDataNode(t)

	c, err := quicbaassdk.NewClient(sock,
		quicbaassdk.WithUnix(sock),
		quicbaassdk.WithTLSConfig(clientTLS),
		quicbaassdk.WithTimeout(5*time.Second))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	require.NoError(t, err, "QRDBData over the TLS Unix socket")

	require.NoError(t, data.KV().Put(ctx, "row1652/unix-tls", []byte("v")))
	got, err := emb.KV().Get(ctx, "row1652/unix-tls")
	require.NoError(t, err)
	require.Equal(t, "v", string(got))
	got, err = data.KV().Get(ctx, "row1652/unix-tls")
	require.NoError(t, err)
	require.Equal(t, "v", string(got))
}

// TestServer_SDKQRDBDataOverTLSUnixSocket_OperatorCertificateName proves a
// client reaches a Unix socket whose certificate does not name localhost,
// as an operator certificate may not, by setting tls.Config.ServerName to a
// name the certificate carries; without it, gRPC verifies against
// localhost and the call fails.
func TestServer_SDKQRDBDataOverTLSUnixSocket_OperatorCertificateName(t *testing.T) {
	const name = "qrdb.operator.example"
	ctx, emb, sock, clientTLS := server.QRDBUnixTLSDataNodeNamed(t, name)
	require.NoError(t, emb.KV().Put(ctx, "row1652/unix-tls-named", []byte("v")))

	dial := func(t *testing.T, cfg *tls.Config) quicbaassdk.QRDBDataService {
		t.Helper()
		c, err := quicbaassdk.NewClient(sock,
			quicbaassdk.WithUnix(sock),
			quicbaassdk.WithTLSConfig(cfg),
			quicbaassdk.WithTimeout(2*time.Second))
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		data, err := c.QRDBData()
		require.NoError(t, err, "QRDBData over the TLS Unix socket")
		return data
	}

	_, err := dial(t, clientTLS.Clone()).KV().Get(ctx, "row1652/unix-tls-named")
	require.Error(t, err, "a certificate that does not name localhost fails the default verification")

	named := clientTLS.Clone()
	named.ServerName = name
	got, err := dial(t, named).KV().Get(ctx, "row1652/unix-tls-named")
	require.NoError(t, err, "ServerName set to a name on the certificate")
	require.Equal(t, "v", string(got))
}
