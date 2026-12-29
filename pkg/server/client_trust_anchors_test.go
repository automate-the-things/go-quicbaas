//go:build !integration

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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// testAnchorCA is a throwaway CA that stands in for an operator's
// security.tls_ca_file anchor, or for an unlisted CA, and issues client certs.
type testAnchorCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestAnchorCA(t *testing.T, name string) *testAnchorCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testAnchorCA{cert: cert, key: key}
}

// writePEM writes the CA certificate to a fresh temp file and returns its path.
func (ca *testAnchorCA) writePEM(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "operator-ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// issueClient issues a TLS client certificate with the given CommonName.
func (ca *testAnchorCA) issueClient(t *testing.T, commonName string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// issueServer issues a TLS server certificate for the loopback address, so a
// client can verify the server it dials.
func (ca *testAnchorCA) issueServer(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func newTrustAnchorTestServer(t *testing.T, tlsCAFile string) *Server {
	t.Helper()
	s := newTestServer(t)
	s.config = &config.Config{}
	s.config.Storage.DataDir = t.TempDir()
	s.config.Security.TLSCAFile = tlsCAFile
	return s
}

func TestLoadOperatorClientTrustAnchors_LoadsOperatorFile(t *testing.T) {
	ca := newTestAnchorCA(t, "operator CA")
	s := newTrustAnchorTestServer(t, ca.writePEM(t))

	require.NoError(t, s.loadOperatorClientTrustAnchors())

	pool := s.clientTrustAnchors.certPool()
	require.NotNil(t, pool)
	client := ca.issueClient(t, "agent")
	_, err := client.Leaf.Verify(x509.VerifyOptions{
		Roots:     pool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	require.NoError(t, err, "a client cert from the operator CA must verify against the shared pool")
}

// TestLoadOperatorClientTrustAnchors_TheQRDBNodeTrustsThem pins that the qrdb
// node's static pool, captured before the anchors load, trusts a client
// certificate of the operator CA and still refuses one of an unlisted CA.
func TestLoadOperatorClientTrustAnchors_TheQRDBNodeTrustsThem(t *testing.T) {
	ca := newTestAnchorCA(t, "operator CA")
	s := newTrustAnchorTestServer(t, ca.writePEM(t))
	pool := s.unifiedServerTLSConfig().ClientCAs
	opts := x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	workload := ca.issueClient(t, "workload")
	_, err := workload.Leaf.Verify(opts)
	require.Error(t, err, "no anchor is loaded yet")

	require.NoError(t, s.loadOperatorClientTrustAnchors())

	_, err = workload.Leaf.Verify(opts)
	require.NoError(t, err)
	stranger := newTestAnchorCA(t, "unlisted CA").issueClient(t, "workload")
	_, err = stranger.Leaf.Verify(opts)
	require.Error(t, err)
}

func TestLoadOperatorClientTrustAnchors_MissingFileIsBootError(t *testing.T) {
	s := newTrustAnchorTestServer(t, filepath.Join(t.TempDir(), "absent.pem"))

	err := s.loadOperatorClientTrustAnchors()

	var anchorsErr *ClientTrustAnchorsError
	require.ErrorAs(t, err, &anchorsErr)
	var readErr *CertPoolReadError
	require.ErrorAs(t, err, &readErr)
	require.Nil(t, s.clientTrustAnchors)
}

func TestLoadOperatorClientTrustAnchors_EmptyFileIsBootError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.pem")
	require.NoError(t, os.WriteFile(path, []byte("# no certificates\n"), 0o600))
	s := newTrustAnchorTestServer(t, path)

	err := s.loadOperatorClientTrustAnchors()

	var anchorsErr *ClientTrustAnchorsError
	require.ErrorAs(t, err, &anchorsErr)
	var emptyErr *CertPoolEmptyError
	require.ErrorAs(t, err, &emptyErr)
	require.Nil(t, s.clientTrustAnchors)
}

func TestLoadOperatorClientTrustAnchors_DefaultPathIsNotAnAnchorSet(t *testing.T) {
	s := newTrustAnchorTestServer(t, "")
	// The server's own chain from an earlier boot sits at the default path,
	// and initializeCA defaulted security.tls_ca_file to it.
	defaultPath := s.defaultTLSCAFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(defaultPath), 0o700))
	ca := newTestAnchorCA(t, "own CA")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
	require.NoError(t, os.WriteFile(defaultPath, data, 0o600))
	s.config.Security.TLSCAFile = defaultPath
	s.tlsCAFileDefaulted = true

	require.NoError(t, s.loadOperatorClientTrustAnchors())
	require.Nil(t, s.clientTrustAnchors, "the defaulted path must not load as operator anchors")
}

// TestLoadOperatorClientTrustAnchors_OperatorFileAtDefaultPathLoads pins that
// an operator who configures the data-dir chain path gets their anchors. BASE
// skipped this file because its path matched the default.
func TestLoadOperatorClientTrustAnchors_OperatorFileAtDefaultPathLoads(t *testing.T) {
	s := newTrustAnchorTestServer(t, "")
	ca := newTestAnchorCA(t, "operator CA")
	path := s.defaultTLSCAFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
	require.NoError(t, os.WriteFile(path, data, 0o600))
	s.config.Security.TLSCAFile = path

	require.NoError(t, s.loadOperatorClientTrustAnchors())

	pool := s.clientTrustAnchors.certPool()
	require.NotNil(t, pool, "an operator file at the default path must load")
	client := ca.issueClient(t, "agent")
	_, err := client.Leaf.Verify(x509.VerifyOptions{
		Roots:     pool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	require.NoError(t, err)
}

func TestLoadOperatorClientTrustAnchors_EmptyPathLeavesSetNil(t *testing.T) {
	s := newTrustAnchorTestServer(t, "")

	require.NoError(t, s.loadOperatorClientTrustAnchors())
	require.Nil(t, s.clientTrustAnchors.certPool())
}

func TestClientTrustAnchorsError_ErrorAndUnwrap(t *testing.T) {
	cause := &CertPoolEmptyError{Path: "ca.pem"}
	err := &ClientTrustAnchorsError{Path: "ca.pem", Cause: cause}

	require.Equal(t, "security.tls_ca_file ca.pem: "+cause.Error(), err.Error())
	require.True(t, errors.Is(err, cause))
}

// The RFC 8705 tls_client_auth authenticator trusts the shared pool: a client
// cert from the tls_ca_file CA authenticates, one from an unlisted CA does not.
func TestTLSClientAuth_TrustsTLSCAFile(t *testing.T) {
	operator := newTestAnchorCA(t, "operator CA")
	unlisted := newTestAnchorCA(t, "unlisted CA")
	s := newTrustAnchorTestServer(t, operator.writePEM(t))
	require.NoError(t, s.loadOperatorClientTrustAnchors())

	ctx := context.Background()
	storage := iam.NewMemoryStorage()
	accepted := operator.issueClient(t, "fleet-agent")
	app := &iam.Application{
		ClientID:                "app_fleet",
		TenantID:                "tenant1",
		GrantTypes:              []string{iam.GrantTypeClientCredentials},
		TokenEndpointAuthMethod: iam.AuthMethodTLSClientAuth,
		MTLSSubjectDN:           accepted.Leaf.Subject.String(),
	}
	require.NoError(t, storage.CreateApp(ctx, app))
	auth := iam.NewPKIClientAuth(s.clientTrustAnchors.certPool(), storage)

	got, err := auth.AuthenticateClient(ctx, accepted.Leaf, app.ClientID)
	require.NoError(t, err)
	require.Equal(t, app.ClientID, got.ClientID)

	refused := unlisted.issueClient(t, "fleet-agent")
	_, err = auth.AuthenticateClient(ctx, refused.Leaf, app.ClientID)
	var verifyErr *iam.MTLSCertVerificationError
	require.ErrorAs(t, err, &verifyErr, "a client cert from an unlisted CA must be refused")
}

// TestApplicationClientTrustPool_ComposesPlatformAndOperator proves the
// application authenticators share the handshake's full client trust set:
// a platform-issued client passes tls_client_auth even when the operator's
// tls_ca_file names another CA, an operator-issued client passes too, and a
// client from neither CA is refused.
func TestApplicationClientTrustPool_ComposesPlatformAndOperator(t *testing.T) {
	operator := newTestAnchorCA(t, "operator CA")
	platform := newTestAnchorCA(t, "platform CA")
	unlisted := newTestAnchorCA(t, "unlisted CA")
	s := newTrustAnchorTestServer(t, operator.writePEM(t))
	require.NoError(t, s.loadOperatorClientTrustAnchors())
	fake := newFakeTrustedCA(t)
	fake.bundlePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: platform.cert.Raw})
	s.xkmsCA = fake

	pool := s.applicationClientTrustPool()
	require.NotNil(t, pool)

	ctx := context.Background()
	storage := iam.NewMemoryStorage()
	auth := iam.NewPKIClientAuth(pool, storage)
	for i, ca := range []*testAnchorCA{platform, operator} {
		leaf := ca.issueClient(t, "fleet-agent").Leaf
		app := &iam.Application{
			ClientID:                fmt.Sprintf("app_%d", i),
			TenantID:                "tenant1",
			GrantTypes:              []string{iam.GrantTypeClientCredentials},
			TokenEndpointAuthMethod: iam.AuthMethodTLSClientAuth,
			MTLSSubjectDN:           leaf.Subject.String(),
		}
		require.NoError(t, storage.CreateApp(ctx, app))
		got, err := auth.AuthenticateClient(ctx, leaf, app.ClientID)
		require.NoError(t, err, "client from %s must be accepted", ca.cert.Subject.CommonName)
		require.Equal(t, app.ClientID, got.ClientID)
	}

	refused := unlisted.issueClient(t, "fleet-agent").Leaf
	_, err := auth.AuthenticateClient(ctx, refused, "app_0")
	var verifyErr *iam.MTLSCertVerificationError
	require.ErrorAs(t, err, &verifyErr)
}

// TestApplicationClientTrustPool_NilWithoutAnchors: no platform bundle and no
// operator file leaves the authenticators unwired.
func TestApplicationClientTrustPool_NilWithoutAnchors(t *testing.T) {
	s := newTrustAnchorTestServer(t, "")
	require.NoError(t, s.loadOperatorClientTrustAnchors())
	s.xkmsCA = nil
	require.Nil(t, s.applicationClientTrustPool())

	platform := newTestAnchorCA(t, "platform CA")
	fake := newFakeTrustedCA(t)
	fake.bundlePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: platform.cert.Raw})
	s.xkmsCA = fake
	require.NotNil(t, s.applicationClientTrustPool(), "the platform CA alone is a trust set")
}

// With an external CA, the server TLS config, pre-issued or issued, trusts the
// operator's client trust anchors and asks for a client certificate, so a
// client cert from the tls_ca_file CA verifies in the handshake.
func TestExternalCATLS_RequestsOperatorClientCert(t *testing.T) {
	tests := []struct {
		name       string
		issued     bool
		fullMTLS   bool
		clientAuth tls.ClientAuthType
	}{
		{name: "pre-issued", clientAuth: tls.VerifyClientCertIfGiven},
		{name: "issued", issued: true, clientAuth: tls.VerifyClientCertIfGiven},
		{name: "full mTLS", fullMTLS: true, clientAuth: tls.RequireAndVerifyClientCert},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			operator := newTestAnchorCA(t, "operator CA")
			s := newTrustAnchorTestServer(t, operator.writePEM(t))
			require.NoError(t, s.loadOperatorClientTrustAnchors())
			serverCA := newTestAnchorCA(t, "server CA")
			serverCert := serverCA.issueServer(t)
			serverRoots := x509.NewCertPool()
			serverRoots.AddCert(serverCA.cert)
			s.config.Security.TLSClientAuth = tt.fullMTLS
			if tt.issued {
				s.config.Server.Host = "127.0.0.1"
				s.xkmsCA = &externalCAMock{serverCfg: &tls.Config{Certificates: []tls.Certificate{serverCert}}}
			} else {
				s.opts.tlsCertificate = &serverCert
			}

			require.NoError(t, s.issueTLSCertFromExternalCA())
			require.Equal(t, tt.clientAuth, s.tlsConfig.ClientAuth)

			ln, err := tls.Listen("tcp", "127.0.0.1:0", s.tlsConfig.Clone())
			require.NoError(t, err)
			defer func() { _ = ln.Close() }()

			type result struct {
				chains int
				err    error
			}
			done := make(chan result, 1)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					done <- result{err: err}
					return
				}
				defer func() { _ = conn.Close() }()
				tlsConn := conn.(*tls.Conn)
				if err := tlsConn.Handshake(); err != nil {
					done <- result{err: err}
					return
				}
				done <- result{chains: len(tlsConn.ConnectionState().VerifiedChains)}
			}()

			client, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
				MinVersion:   tls.VersionTLS13,
				Certificates: []tls.Certificate{operator.issueClient(t, "operator-admin")},
				RootCAs:      serverRoots,
				ServerName:   "127.0.0.1",
			})
			require.NoError(t, err)
			require.NoError(t, client.Handshake())
			defer func() { _ = client.Close() }()

			got := <-done
			require.NoError(t, got.err)
			require.GreaterOrEqual(t, got.chains, 1, "the server must verify the operator client certificate")
		})
	}
}
