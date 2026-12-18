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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAdoptStagedClusterCACerts_EnrolledConflictStoresNothing: the staged
// set and the hierarchy the enrollment delivered name different
// intermediates. The conflict refuses start-up before anything staged is
// stored.
func TestAdoptStagedClusterCACerts_EnrolledConflictStoresNothing(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	other := h.reissueIntermediate(t, root)

	srv := writeStagedCerts(t, h, root, inter)
	_, pair := newTestSelfSigned(t, "Cluster Node")
	pair.Certificate = append(pair.Certificate, other.Raw)
	var err error
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(root), nil, nil, &pair)
	require.NoError(t, err)

	local := newTestCertStore(t, "node")
	err = srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing staged is stored for %q: %v", cn, getErr)
	}
}

// TestAdoptEnrolledClusterCAHierarchy_SameNameDifferentCertificatesRefused:
// two candidates with the same common name that differ are a conflict;
// neither is chosen and nothing is stored.
func TestAdoptEnrolledClusterCAHierarchy_SameNameDifferentCertificatesRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	other := h.reissueIntermediate(t, root)

	local := newTestCertStore(t, "joiner")
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter, other}, local, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	assert.False(t, imported)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing is stored for %q: %v", cn, getErr)
	}
}

// TestSealedListener_DamagedGeneratedAPIKeyRefused: a restarted node whose
// generated API key cannot be loaded refuses to start with an error naming
// the key file, and never serves its enrollment certificate instead.
func TestSealedListener_DamagedGeneratedAPIKeyRefused(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, keyFile string){
		"corrupt": func(t *testing.T, keyFile string) {
			require.NoError(t, os.WriteFile(keyFile, []byte("not a key"), 0o600))
		},
		"missing": func(t *testing.T, keyFile string) {
			require.NoError(t, os.Remove(keyFile))
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newSealedListenerTestServer(t)
			require.NotNil(t, srv.clusterEnrollment, "the node holds an enrollment certificate")
			srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile = "", ""
			apiCert, apiPair := newTestSelfSigned(t, "Generated API")
			certFile, keyFile := srv.generatedAPICertificatePaths()
			require.NoError(t, os.MkdirAll(filepath.Dir(certFile), 0o700))
			writeTestPair(t, filepath.Dir(certFile), "server", apiCert, apiPair)
			damage(t, keyFile)

			err := srv.deferClusterCAUntilUnseal()
			require.Error(t, err, "a damaged generated key pair refuses start-up")
			assert.Contains(t, err.Error(), keyFile, "the error names the key file")
			assert.Nil(t, srv.sealedTLSConfig, "nothing is served")
		})
	}
}

// newTestNamedSelfSigned returns a self-signed CA certificate for the given
// DNS names only, and its key pair.
func newTestNamedSelfSigned(t *testing.T, cn string, names ...string) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		DNSNames:              names,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
}

// TestSealedListener_ClientVerifiesUnsealAddress: on a first sealed boot the
// sealed listeners serve the enrollment certificate only when a client that
// trusts the cluster anchors verifies it for the unseal address; otherwise
// start-up is refused with an error naming the settings.
func TestSealedListener_ClientVerifiesUnsealAddress(t *testing.T) {
	uncovered, _ := newSealedListenerTestServer(t)
	anchor, pair := newTestNamedSelfSigned(t, "Cluster Enrollment Anchor", "node.cluster.test")
	var err error
	uncovered.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(anchor), nil, nil, &pair)
	require.NoError(t, err)
	err = uncovered.deferClusterCAUntilUnseal()
	require.ErrorIs(t, err, errSealedListenerCertificateUnverifiable)
	assert.Contains(t, err.Error(), "server.sealed_bind_host")
	assert.Contains(t, err.Error(), "security.tls_cert_file")
	assert.Nil(t, uncovered.sealedTLSConfig, "nothing is served")

	srv, _ := newSealedListenerTestServer(t)
	require.NoError(t, srv.deferClusterCAUntilUnseal())
	host := srv.config.Server.ResolveSealedBindHost()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	serverErr := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			serverErr <- acceptErr
			return
		}
		defer func() { _ = conn.Close() }()
		serverErr <- tls.Server(conn, srv.sealedTLSConfig).Handshake()
	}()
	roots := x509.NewCertPool()
	for _, a := range srv.clusterEnrollment.anchors {
		roots.AddCert(a)
	}
	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS13})
	require.NoError(t, err, "a client verifying against the unseal address reaches the sealed listener")
	_ = conn.Close()
	select {
	case err := <-serverErr:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the TLS handshake did not finish")
	}
}

// TestSealedListener_AutoProvisionedCAFileNotYetWritten: with no operator
// API certificate, the configured CA file is where the CA writes its chain
// once provisioned. A sealed first boot comes up before that file exists,
// with the cluster trust anchors as its client CAs.
func TestSealedListener_AutoProvisionedCAFileNotYetWritten(t *testing.T) {
	srv, _ := newSealedListenerTestServer(t)
	srv.config.Security.TLSCAFile = filepath.Join(srv.config.Storage.DataDir, "certs", "ca-chain.crt")
	_, statErr := os.Stat(srv.config.Security.TLSCAFile)
	require.True(t, os.IsNotExist(statErr), "the CA file is not written yet")

	require.NoError(t, srv.deferClusterCAUntilUnseal(), "the sealed listener comes up")
	require.NotNil(t, srv.sealedTLSConfig)
	assert.Len(t, srv.sealedTLSConfig.Certificates, 1)
}
