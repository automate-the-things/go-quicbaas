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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// foreignCA is a CA outside this cluster that the node is configured to
// trust, as an operator or PIV CA is.
type foreignCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newForeignCA(t *testing.T) foreignCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7001),
		Subject:               pkix.Name{CommonName: "foreign operator CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return foreignCA{cert: cert, key: key}
}

// issue signs a client certificate for CN admin, naming tenant by SPIFFE SAN
// (and first OU, as go-qrdb's rule requires) when tenant is not empty.
func (ca foreignCA) issue(t *testing.T, tenant string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "admin"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if tenant != "" {
		tmpl.Subject.OrganizationalUnit = []string{tenant}
		tmpl.URIs = []*url.URL{{Scheme: "spiffe", Host: tenant, Path: "/user/admin"}}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// newForeignCATrustingNode is newOperatorTLSIntegrationNode with ca trusted as
// a client CA beside the operator's own, and as the PIV login CA.
func newForeignCATrustingNode(t *testing.T, ca foreignCA) (*Server, *x509.Certificate) {
	t.Helper()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
	caFile := filepath.Join(t.TempDir(), "foreign-ca.pem")
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))
	srv, _, root := newOperatorTLSIntegrationNode(t, func(s *Server) {
		operatorPEM, err := os.ReadFile(s.config.Security.TLSCAFile)
		require.NoError(t, err)
		bundle := filepath.Join(t.TempDir(), "client-cas.pem")
		require.NoError(t, os.WriteFile(bundle, append(operatorPEM, caPEM...), 0o600))
		s.config.Security.TLSCAFile = bundle
		s.config.IAM.PIVLogin.CAFile = caFile
	})
	return srv, root
}

// serverHandshake completes one TLS handshake against cfg presenting
// clientCert and returns the server side's verdict.
func serverHandshake(t *testing.T, cfg *tls.Config, root *x509.Certificate, clientCert tls.Certificate) error {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	verdict := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			verdict <- acceptErr
			return
		}
		defer conn.Close()
		verdict <- conn.(*tls.Conn).HandshakeContext(context.Background())
	}()

	roots := x509.NewCertPool()
	roots.AddCert(root)
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	client, dialErr := tls.DialWithDialer(dialer, "tcp", ln.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{clientCert},
		RootCAs:      roots,
		ServerName:   "localhost",
		MinVersion:   tls.VersionTLS13,
	})
	if dialErr == nil {
		// TLS 1.3 reports the server's refusal of the client certificate on
		// the first read, after the client's own handshake has returned.
		_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = client.Read(make([]byte, 1))
		_ = client.Close()
	}
	select {
	case err := <-verdict:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("server handshake did not finish")
		return nil
	}
}

// loginOverTLS serves router behind cfg and posts a login to path with
// clientCert over a real handshake. It returns the transport error, if any.
func loginOverTLS(t *testing.T, cfg *tls.Config, router http.Handler, root *x509.Certificate, path string, clientCert tls.Certificate) error {
	t.Helper()
	ts := httptest.NewUnstartedServer(router)
	ts.TLS = cfg
	ts.StartTLS()
	t.Cleanup(ts.Close)

	roots := x509.NewCertPool()
	roots.AddCert(root)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates: []tls.Certificate{clientCert},
			RootCAs:      roots,
			ServerName:   "localhost",
			MinVersion:   tls.VersionTLS13,
		}},
	}
	t.Cleanup(client.CloseIdleConnections)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+path, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// TestTenantSAN_ForeignCACertNamingTenantIsRefused presents a certificate
// from a CA the node trusts but that is not this cluster's CA, naming tenant
// acme by SPIFFE SAN. Only this cluster's CA may name a tenant that way, so
// every transport that reads the SAN refuses it at the handshake: gRPC, QUIC,
// MCP and the Unix socket share the unified server's handshake, and both
// REST certificate logins are checked over it too.
func TestTenantSAN_ForeignCACertNamingTenantIsRefused(t *testing.T) {
	ca := newForeignCA(t)
	srv, root := newForeignCATrustingNode(t, ca)
	cert := ca.issue(t, "acme")

	t.Run("unified handshake (gRPC, QUIC, MCP, Unix)", func(t *testing.T) {
		err := serverHandshake(t, srv.unifiedServerTLSConfig(), root, cert)
		require.Error(t, err)
		var refused *foreignTenantSANError
		assert.ErrorAs(t, err, &refused)
	})
	t.Run("REST listener handshake", func(t *testing.T) {
		// buildRESTServer hands its own listener a copy of s.tlsConfig with
		// this check installed; the check clones what it is given.
		err := serverHandshake(t, srv.withTenantSANIssuerCheck(srv.tlsConfig), root, cert)
		var refused *foreignTenantSANError
		assert.ErrorAs(t, err, &refused)
	})
	t.Run("xkms PIV login", func(t *testing.T) {
		err := loginOverTLS(t, srv.unifiedServerTLSConfig(), xkmsPIVLoginRouter(t, srv), root, xkmsPIVLoginPath, cert)
		assert.Error(t, err, "the foreign-CA certificate naming a tenant must not reach the login")
	})
	t.Run("IAM PIV login", func(t *testing.T) {
		router := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Error("the foreign-CA certificate naming a tenant reached the IAM PIV login")
			w.WriteHeader(http.StatusOK)
		})
		err := loginOverTLS(t, srv.unifiedServerTLSConfig(), router, root, iamPIVLoginPath, cert)
		assert.Error(t, err)
	})
}

// TestTenantSAN_ForeignCACertNamingNoTenantPasses is the other half: an
// operator or PIV certificate that names no tenant still completes the
// handshake and logs in by the thumbprint bound to it.
func TestTenantSAN_ForeignCACertNamingNoTenantPasses(t *testing.T) {
	ca := newForeignCA(t)
	srv, root := newForeignCATrustingNode(t, ca)

	require.NoError(t, serverHandshake(t, srv.unifiedServerTLSConfig(), root, ca.issue(t, "")))
}

// TestTenantSAN_ClusterCACertNamingTenantPasses: a certificate this cluster's
// CA issued names its tenant by SAN, as cert-mode tenant admins do.
func TestTenantSAN_ClusterCACertNamingTenantPasses(t *testing.T) {
	srv, components, root := newOperatorTLSIntegrationNode(t)
	adminCert := provisionCertModeTenant(t, components, "acme")

	require.NoError(t, serverHandshake(t, srv.unifiedServerTLSConfig(), root, adminCert))
}
