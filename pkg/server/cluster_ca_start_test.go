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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	clustercasdk "github.com/jeremyhahn/go-xkms/sdk/go/clusterca"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// newTestCertStore returns a certificate store over a new directory.
func newTestCertStore(t *testing.T, name string) xkmssdk.CertStore {
	t.Helper()
	storage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), name))
	require.NoError(t, err)
	return newCertStoreOver(t, storage)
}

// newCertStoreOver returns a certificate store kept in storage.
func newCertStoreOver(t *testing.T, storage xkmssdk.StorageBackend) xkmssdk.CertStore {
	t.Helper()
	daos, err := xkmssdk.NewBackendDAOFactory(storage)
	require.NoError(t, err)
	certs, err := xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{DAOs: daos})
	require.NoError(t, err)
	return certs
}

// TestInitializeCA_ClusterJoinerAdoptsEnrolledHierarchy: the first node
// loads the staged cluster CA. A second node, with the cluster's keys in the
// shared keystore and nothing in its own certificate store, adopts the
// hierarchy its enrollment delivered (the anchor and the chain's
// intermediate), checked against the root it enrolled against and the
// runtime signing keys, and loads the original root without any Init. No
// node writes the hierarchy to the cluster (#3737).
func TestInitializeCA_ClusterJoinerAdoptsEnrolledHierarchy(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	first := h.newCA(t)
	created, err := loadOrCreateCA(ctx, first, h.store)
	require.NoError(t, err)
	require.False(t, created)
	root, inter := h.stagedCerts(t)

	h.useFreshCertStore(t)
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter}, h.stores.certs, []*x509.Certificate{root}, h.verifySigners())
	require.NoError(t, err)
	require.True(t, imported, "the joiner adopts the enrolled hierarchy")

	joiner := h.newCA(t)
	created, err = loadOrCreateCA(ctx, joiner, h.store)
	require.NoError(t, err, "the joiner loads the established cluster CA")
	assert.False(t, created)
	assert.Equal(t, int32(0), joiner.initCalls.Load(), "the joiner creates no CA")
	joinerRoot, err := joiner.TrustedRoot()
	require.NoError(t, err)
	assert.Equal(t, root.Raw, joinerRoot.Raw, "the joiner serves the original root")

	again, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter}, h.stores.certs, []*x509.Certificate{root}, h.verifySigners())
	require.NoError(t, err)
	assert.False(t, again, "a store that holds the hierarchy adopts nothing")
}

// TestAdoptEnrolledClusterCAHierarchy_UnauthenticatedRefused: an enrolled
// hierarchy that does not hold the trust anchor the node enrolled against is
// refused, and nothing is written; an enrollment that lacks a certificate of
// the hierarchy adopts nothing and leaves the refusal to the store guard.
func TestAdoptEnrolledClusterCAHierarchy_UnauthenticatedRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)

	other, _ := newTestSelfSigned(t, "Another Root")
	local := newTestCertStore(t, "joiner")
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter}, local, []*x509.Certificate{other}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyNotAuthenticated)
	assert.False(t, imported)
	_, err = local.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(err), "nothing is adopted: %v", err)

	imported, err = adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root}, local, []*x509.Certificate{root}, h.verifySigners())
	require.NoError(t, err, "an incomplete enrollment leaves the refusal to the store guard")
	assert.False(t, imported)
	_, err = local.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(err), "nothing is adopted: %v", err)
}

// TestAdoptEnrolledClusterCAHierarchy_StaleIntermediateNotCommitted: the
// enrollment delivers an intermediate from an older rotation, which chains to
// the enrolled root but certifies a key the runtime keystore does not hold.
// It is refused before anything is written, so the retry with the corrected
// intermediate adopts the hierarchy (#3737).
func TestAdoptEnrolledClusterCAHierarchy_StaleIntermediateNotCommitted(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	stale := h.reissueIntermediate(t, root)

	h.useFreshCertStore(t)
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, stale}, h.stores.certs, []*x509.Certificate{root}, h.verifySigners())
	require.Error(t, err, "the stale intermediate does not certify the runtime signing key")
	assert.ErrorContains(t, err, fmt.Sprintf("signing key of %q does not match", h.interCN))
	assert.False(t, imported)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := h.stores.certs.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing of %q is written: %v", cn, getErr)
	}

	imported, err = adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter}, h.stores.certs, []*x509.Certificate{root}, h.verifySigners())
	require.NoError(t, err, "the corrected retry is not blocked")
	assert.True(t, imported)
}

// TestCheckClusterCAAnchors_RestoredForeignHierarchyRefused: a node whose
// store holds a whole, coherent hierarchy (restored from a backup) that does
// not hold the anchor the node enrolled against is refused on the
// already-present path; the cluster's own hierarchy, or a node that did not
// enroll, passes (#3737).
func TestCheckClusterCAAnchors_RestoredForeignHierarchyRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, _ := h.stagedCerts(t)
	other, _ := newTestSelfSigned(t, "Another Cluster Root")

	assert.ErrorIs(t, checkClusterCAAnchors(h.cfg.Identity, h.stores.certs, []*x509.Certificate{other}),
		errClusterCAHierarchyNotAuthenticated)
	assert.NoError(t, checkClusterCAAnchors(h.cfg.Identity, h.stores.certs, []*x509.Certificate{root}))
	assert.NoError(t, checkClusterCAAnchors(h.cfg.Identity, h.stores.certs, nil), "a node that did not enroll has no anchor")
	assert.NoError(t, checkClusterCAAnchors(h.cfg.Identity, newTestCertStore(t, "empty"), []*x509.Certificate{other}),
		"an empty store is left to the store guard")
}

// stagedCerts returns the staged root and intermediate certificates.
func (h *caStartHierarchy) stagedCerts(t *testing.T) (*x509.Certificate, *x509.Certificate) {
	t.Helper()
	root, err := h.stores.certs.GetCertificate(h.rootCN)
	require.NoError(t, err)
	inter, err := h.stores.certs.GetCertificate(h.interCN)
	require.NoError(t, err)
	return root, inter
}

// useFreshCertStore gives the hierarchy an empty certificate store, as a
// node that joins with the cluster's keys and none of its certificates.
func (h *caStartHierarchy) useFreshCertStore(t *testing.T) {
	t.Helper()
	storage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "joiner-certs"))
	require.NoError(t, err)
	h.stores.certs = newCertStoreOver(t, storage)
	h.stores.certIDs = certStoreIDs(h.stores.certs)
}

// verifySigners checks candidate certificates against the hierarchy's
// runtime signing keys, as initializeCA does before it stores them.
func (h *caStartHierarchy) verifySigners() func(map[string]*x509.Certificate) error {
	signers := caStore{identities: h.cfg.Identity, keys: h.keys}
	return func(certs map[string]*x509.Certificate) error {
		return signers.verifySigners(context.Background(), certs)
	}
}

// reissueIntermediate returns an intermediate certificate under the
// configured intermediate name, signed by the root's key, over a key the
// runtime keystore does not hold: an older rotation's intermediate.
func (h *caStartHierarchy) reissueIntermediate(t *testing.T, root *x509.Certificate) *x509.Certificate {
	t.Helper()
	ctx := context.Background()
	backend, err := h.keys(h.rootCN, xkmssdk.StoreSoftware)
	require.NoError(t, err)
	rootSigner, err := backend.Signer(ctx, h.identityKeyAttrs(t, h.rootCN))
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: h.interCN},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, root, &key.PublicKey, rootSigner)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// newTestSelfSigned returns a self-signed CA certificate and its key in PEM.
func newTestSelfSigned(t *testing.T, cn string) (*x509.Certificate, tls.Certificate) {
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
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv6loopback, net.ParseIP(config.DefaultSealedBindHost)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	require.NoError(t, err)
	return cert, pair
}

// useBarrierClusterCA configures the server's cluster CA as cluster ACME
// enrollment does: the hierarchy and the barrier key custody strategy.
func useBarrierClusterCA(t *testing.T, srv *Server) {
	t.Helper()
	srv.config.Raft.RaftEnrollment.CAKeyProtection = string(clustercasdk.KeyProtectNone)
	srv.clusterCAConfig = srv.buildClusterCAMultiIdentityConfig(xkmssdk.StoreSoftware)
	strategy, err := clustercasdk.NewClusterCAKeyStrategy("barrier")
	require.NoError(t, err)
	srv.clusterCAKeyStrategy = strategy
}

// TestInitializeCA_ClusterStagedBootServesTLS drives a staged cluster boot
// through initializeCA on a running node with a server-managed TLS
// certificate: the first node pre-staged the hierarchy into the cluster
// keystore and its staged certificate set. Start-up adopts it, issues the
// serving key in the node-local keystore and exports it from there, and
// publishes the hierarchy for the nodes that join later.
func TestInitializeCA_ClusterStagedBootServesTLS(t *testing.T) {
	ctx := context.Background()
	srv := withTempServer(t)
	srv.config.Security.TLSEnabled = true
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	useBarrierClusterCA(t, srv)

	// The first node's pre-stage: the whole hierarchy in the cluster
	// keystore, and its certificates in the staged certificate set.
	clusterKeys, err := srv.resolveClusterCARuntimeBackend()
	require.NoError(t, err)
	staging := newTestCertStore(t, "staging")
	stagingStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "staging-state"))
	require.NoError(t, err)
	stager, err := xkmsca.NewHierarchicalCA(&xkmssdk.TrustedCAMultiIdentityParams{
		Config:          srv.clusterCAConfig,
		KeyStore:        clusterKeys,
		CertStore:       staging,
		SerialGen:       xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(stagingStorage)),
		BackendForStore: func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) { return clusterKeys, nil },
		RevocationStore: stagingStorage,
	})
	require.NoError(t, err)
	require.NoError(t, stager.Init(ctx))
	var staged []byte
	for _, id := range srv.clusterCAConfig.Identity {
		cert, getErr := staging.GetCertificate(id.Subject.CommonName)
		require.NoError(t, getErr)
		staged = append(staged, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
	}
	stagedPath := clustercasdk.StagedCACertsPath(srv.clusterCACacheDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(stagedPath), 0o700))
	require.NoError(t, os.WriteFile(stagedPath, staged, 0o600))
	rootCN := srv.clusterCAConfig.Identity[0].Subject.CommonName
	stagedRoot, err := staging.GetCertificate(rootCN)
	require.NoError(t, err)

	require.NoError(t, srv.initializeCA(), "a staged cluster boot reaches TLS")
	require.NotNil(t, srv.xkmsCA)
	root, err := srv.xkmsCA.TrustedRoot()
	require.NoError(t, err)
	assert.Equal(t, stagedRoot.Raw, root.Raw, "the node adopts the staged root")
	require.NotNil(t, srv.tlsConfig)
	pair, err := tls.LoadX509KeyPair(srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile)
	require.NoError(t, err, "the exported serving key matches the serving certificate")
	assert.NotEmpty(t, pair.Certificate)
}

// TestInitializeCA_SealedClusterNodeDefersCA: a passphrase-sealed cluster
// node without auto-unseal material has no client to reach the replicated
// CA shard. Start-up serves the unseal listeners with the enrollment
// credentials and defers the cluster CA to the unseal instead of exiting.
func TestInitializeCA_SealedClusterNodeDefersCA(t *testing.T) {
	cfg := config.Default()
	cfg.Server.Embedded = false
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Server.Host = "127.0.0.1"
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Storage.DataDir = t.TempDir()
	// A passphrase seal with no auto-unseal material: the node boots sealed.
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	cfg.Logging.Level = "error"
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	require.True(t, srv.qrdbNode.IsSealed(), "the node boots sealed")
	srv.config.Security.TLSEnabled = true
	useBarrierClusterCA(t, srv)

	require.ErrorIs(t, srv.initializeCA(), errClusterCASealedNoListenerCredentials,
		"a sealed node without enrollment credentials cannot serve the unseal listeners")

	anchor, pair := newTestSelfSigned(t, "Cluster Enrollment Anchor")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: anchor.Raw})
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM, nil, nil, &pair)
	require.NoError(t, err)

	require.NoError(t, srv.initializeCA(), "a sealed cluster node reaches the unseal phase")
	assert.True(t, srv.clusterCADeferred, "the cluster CA waits for the unseal")
	assert.Nil(t, srv.xkmsCA, "no CA is adopted while sealed")
	require.NotNil(t, srv.sealedTLSConfig)
	require.Len(t, srv.sealedTLSConfig.Certificates, 1)
	assert.Equal(t, anchor.Raw, srv.sealedTLSConfig.Certificates[0].Certificate[0], "the unseal listeners serve the enrollment certificate")
	assert.Equal(t, uint16(tls.VersionTLS13), srv.sealedTLSConfig.MinVersion)
	// The full listeners the unseal starts read the runtime configuration,
	// never the sealed one: they refuse handshakes until the CA is checked.
	assert.Nil(t, srv.serverTLSConfigRef(), "the sealed credentials are not the runtime TLS configuration")
	_, unifiedErr := srv.unifiedServerTLSConfig().GetConfigForClient(&tls.ClientHelloInfo{})
	var notReady *UnifiedTLSNotReadyError
	assert.ErrorAs(t, unifiedErr, &notReady, "the full API refuses handshakes while the CA is deferred")

	assert.ErrorIs(t, srv.initializeDeferredClusterCA(), errClusterCANoQRDBNode,
		"the deferred CA opens only once the node is unsealed")
	assert.True(t, srv.clusterCADeferred)
}

// TestNewClusterEnrollmentMaterial_NoAnchorRefused: enrollment material with
// no trust anchor is refused; nothing could authenticate the hierarchy.
func TestNewClusterEnrollmentMaterial_NoAnchorRefused(t *testing.T) {
	_, pair := newTestSelfSigned(t, "No Anchor")
	_, err := newClusterEnrollmentMaterial(nil, nil, nil, &pair)
	assert.ErrorIs(t, err, errClusterEnrollmentNoAnchor)
}

// certPEM encodes a certificate as PEM.
func certPEM(cert *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

// writeTestPair writes a certificate and its key as PEM files under dir and
// returns their paths.
func writeTestPair(t *testing.T, dir, name string, cert *x509.Certificate, pair tls.Certificate) (string, string) {
	t.Helper()
	keyDER, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	require.NoError(t, os.WriteFile(certPath, certPEM(cert), 0o600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
	return certPath, keyPath
}

// newSealedListenerTestServer returns a server with cluster enrollment
// credentials and no operator TLS files, as a sealed cluster node has them
// before deferClusterCAUntilUnseal.
func newSealedListenerTestServer(t *testing.T) (*Server, tls.Certificate) {
	t.Helper()
	cfg := config.Default()
	cfg.Storage.DataDir = t.TempDir()
	cfg.Logging.Level = "error"
	cfg.Server.Unix.Socket = ""
	cfg.Security.TLSCertFile = ""
	cfg.Security.TLSKeyFile = ""
	cfg.Security.TLSCAFile = ""
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	anchor, pair := newTestSelfSigned(t, "Cluster Enrollment Anchor")
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(anchor), nil, nil, &pair)
	require.NoError(t, err)
	return srv, pair
}

// sealedHandshake runs a TLS handshake against a listener serving serverCfg,
// with the given client certificate (none when nil), verifying the server
// against serverCA, and returns the
// server's handshake error.
func sealedHandshake(t *testing.T, serverCfg *tls.Config, serverCA *x509.Certificate, client *tls.Certificate) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
		serverErr <- tls.Server(conn, serverCfg).Handshake()
	}()
	// The client verifies the server against the test's own CA.
	roots := x509.NewCertPool()
	roots.AddCert(serverCA)
	clientCfg := &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS13}
	if client != nil {
		clientCfg.Certificates = []tls.Certificate{*client}
	}
	conn, dialErr := tls.Dial("tcp", ln.Addr().String(), clientCfg)
	if dialErr == nil {
		defer func() { _ = conn.Close() }()
	}
	select {
	case err := <-serverErr:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("the TLS handshake did not finish")
		return nil
	}
}

// TestSealedListener_MandatoryMTLSRefusesCertlessClient: with mutual TLS
// made mandatory by security.require_mtls or security.tls_client_auth, the
// sealed-window listeners refuse a client without a certificate. The sealed
// REST listener clones, and the sealed gRPC listener wraps, the one shared
// server TLS configuration, so the test drives that configuration.
func TestSealedListener_MandatoryMTLSRefusesCertlessClient(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*config.Config)
	}{
		{name: "require_mtls", set: func(c *config.Config) { c.Security.RequireMTLS = true }},
		{name: "tls_client_auth", set: func(c *config.Config) { c.Security.TLSClientAuth = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, enrolled := newSealedListenerTestServer(t)
			anchor, err := x509.ParseCertificate(enrolled.Certificate[0])
			require.NoError(t, err)
			tc.set(srv.config)
			require.NoError(t, srv.deferClusterCAUntilUnseal())
			require.NotNil(t, srv.sealedTLSConfig)
			assert.Equal(t, tls.RequireAndVerifyClientCert, srv.sealedTLSConfig.ClientAuth)
			assert.Error(t, sealedHandshake(t, srv.sealedTLSConfig, anchor, nil),
				"a client without a certificate does not reach the sealed allowlist")
			assert.NoError(t, sealedHandshake(t, srv.sealedTLSConfig, anchor, &enrolled),
				"a client with an enrolled certificate is served")
		})
	}

	srv, enrolled := newSealedListenerTestServer(t)
	anchor, err := x509.ParseCertificate(enrolled.Certificate[0])
	require.NoError(t, err)
	require.NoError(t, srv.deferClusterCAUntilUnseal())
	assert.NoError(t, sealedHandshake(t, srv.sealedTLSConfig, anchor, nil),
		"without mandatory mutual TLS a client certificate stays optional")
}

// TestSealedListener_UsesConfiguredAPICertificate: when the operator
// configures the API certificate, key and client CA, the sealed window serves
// that certificate and trusts that client CA instead of the enrollment
// credentials; a configured certificate that cannot be loaded is refused.
func TestSealedListener_UsesConfiguredAPICertificate(t *testing.T) {
	srv, _ := newSealedListenerTestServer(t)
	dir := t.TempDir()
	apiCert, apiPair := newTestSelfSigned(t, "Operator API")
	clientCA, clientPair := newTestSelfSigned(t, "Operator Client CA")
	srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile = writeTestPair(t, dir, "api", apiCert, apiPair)
	srv.config.Security.TLSCAFile = filepath.Join(dir, "client-ca.crt")
	require.NoError(t, os.WriteFile(srv.config.Security.TLSCAFile, certPEM(clientCA), 0o600))
	srv.config.Security.RequireMTLS = true

	require.NoError(t, srv.deferClusterCAUntilUnseal())
	require.NotNil(t, srv.sealedTLSConfig)
	require.Len(t, srv.sealedTLSConfig.Certificates, 1)
	assert.Equal(t, apiCert.Raw, srv.sealedTLSConfig.Certificates[0].Certificate[0],
		"the sealed window serves the operator's API certificate")
	assert.NoError(t, sealedHandshake(t, srv.sealedTLSConfig, apiCert, &clientPair),
		"a client of the configured client CA is served")
	assert.Error(t, sealedHandshake(t, srv.sealedTLSConfig, apiCert, nil))

	missing, _ := newSealedListenerTestServer(t)
	missing.config.Security.TLSCertFile = filepath.Join(dir, "absent.crt")
	missing.config.Security.TLSKeyFile = filepath.Join(dir, "absent.key")
	assert.Error(t, missing.deferClusterCAUntilUnseal(),
		"a configured API certificate that cannot be loaded is refused")
}

// TestSealedListener_RestartKeepsGeneratedAPICertificate: with no TLS paths
// configured, a restarted sealed node serves the API certificate its CA
// issued on an earlier boot, not the Raft enrollment certificate, so the
// API keeps its name while sealed (#3740).
func TestSealedListener_RestartKeepsGeneratedAPICertificate(t *testing.T) {
	srv, _ := newSealedListenerTestServer(t)
	require.NotNil(t, srv.clusterEnrollment, "the node holds an enrollment certificate")
	srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile = "", ""
	apiCert, apiPair := newTestSelfSigned(t, "Generated API")
	certFile, keyFile := srv.generatedAPICertificatePaths()
	require.NoError(t, os.MkdirAll(filepath.Dir(certFile), 0o700))
	writtenCert, writtenKey := writeTestPair(t, filepath.Dir(certFile), "server", apiCert, apiPair)
	require.Equal(t, certFile, writtenCert)
	require.Equal(t, keyFile, writtenKey)

	require.NoError(t, srv.deferClusterCAUntilUnseal())
	require.Len(t, srv.sealedTLSConfig.Certificates, 1)
	assert.Equal(t, apiCert.Raw, srv.sealedTLSConfig.Certificates[0].Certificate[0],
		"the sealed window keeps the generated API certificate")
}

// newTestEnrollmentPair returns a self-signed enrollment certificate with
// the given extended key usages and names.
func newTestEnrollmentPair(t *testing.T, usages []x509.ExtKeyUsage, dns []string, ips []net.IP) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "Cluster Enrollment"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           usages,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}
}

// TestSealedListener_EnrollmentCertificateMustServeUnsealClients: the
// enrollment certificate is served on the sealed listeners only when an
// unseal client can verify it as a server: a certificate restricted to
// client authentication is refused, and with every bind host unspecified a
// certificate that names no DNS name or IP is refused (#3754).
func TestSealedListener_EnrollmentCertificateMustServeUnsealClients(t *testing.T) {
	loopback := []net.IP{net.ParseIP(config.DefaultSealedBindHost)}
	for _, tc := range []struct {
		name        string
		usages      []x509.ExtKeyUsage
		dns         []string
		ips         []net.IP
		unspecified bool
		wantErr     bool
	}{
		{name: "client auth only", usages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, ips: loopback, wantErr: true},
		{name: "server auth", usages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, ips: loopback},
		{name: "unspecified hosts, no names", usages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, unspecified: true, wantErr: true},
		{name: "unspecified hosts, a DNS name", usages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, dns: []string{"node-1.cluster"}, unspecified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newSealedListenerTestServer(t)
			cert, pair := newTestEnrollmentPair(t, tc.usages, tc.dns, tc.ips)
			var err error
			srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(cert), nil, nil, &pair)
			require.NoError(t, err)
			if tc.unspecified {
				srv.config.Server.SealedBindHost = "0.0.0.0"
				srv.config.Server.Host = "::"
			}
			err = srv.deferClusterCAUntilUnseal()
			if tc.wantErr {
				assert.ErrorIs(t, err, errSealedListenerCertificateUnverifiable)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// TestSealedListener_GeneratedCAFileIsNotAClientTrustSource: with no
// operator API certificate the CA file is an output initializeCA writes, so
// a chain left in it from another cluster does not let the sealed listener
// accept that cluster's client certificates; the enrollment anchors do
// (#3754).
func TestSealedListener_GeneratedCAFileIsNotAClientTrustSource(t *testing.T) {
	srv, enrolled := newSealedListenerTestServer(t)
	anchor, err := x509.ParseCertificate(enrolled.Certificate[0])
	require.NoError(t, err)
	foreignCA, foreignPair := newTestSelfSigned(t, "Other Cluster CA")
	srv.config.Security.TLSCAFile = filepath.Join(t.TempDir(), "ca-chain.crt")
	require.NoError(t, os.WriteFile(srv.config.Security.TLSCAFile, certPEM(foreignCA), 0o600))
	srv.config.Security.RequireMTLS = true

	require.NoError(t, srv.deferClusterCAUntilUnseal())
	assert.Error(t, sealedHandshake(t, srv.sealedTLSConfig, anchor, &foreignPair),
		"a client of the chain left in the generated CA file is refused")
	assert.NoError(t, sealedHandshake(t, srv.sealedTLSConfig, anchor, &enrolled),
		"a client of the enrollment anchors is served")
}

// newSealedClusterTestServer returns a server over a passphrase-sealed qrdb
// node with the barrier cluster CA, enrollment credentials, and the sealed
// gRPC listener on a drawn port.
func newSealedClusterTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Embedded = false
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Server.Host = "127.0.0.1"
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Storage.DataDir = t.TempDir()
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	cfg.Logging.Level = "error"
	cfg.Security.TLSCertFile = ""
	cfg.Security.TLSKeyFile = ""
	cfg.Security.TLSCAFile = ""
	ports := getFreePorts(t, 2)
	cfg.Server.REST.Enabled = false
	cfg.Server.REST.Port = ports[0]
	cfg.Server.GRPC.Enabled = true
	cfg.Server.GRPC.Port = ports[1]
	cfg.Server.MCP.Enabled = false
	// TCP only: config.Default() names the user's quicbaas.sock, which the
	// sealed gRPC listener would unlink before binding (#3737).
	cfg.Server.Unix.Socket = ""
	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	require.True(t, srv.qrdbNode.IsSealed(), "the node boots sealed")
	srv.config.Security.TLSEnabled = true
	useBarrierClusterCA(t, srv)
	anchor, pair := newTestSelfSigned(t, "Cluster Enrollment Anchor")
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(anchor), nil, nil, &pair)
	require.NoError(t, err)
	return srv
}

// unsealTestNode initializes the sealed node's barrier, which unseals it, and
// completes the node boot, as runSealedWindow does after an operator unseal.
func unsealTestNode(t *testing.T, srv *Server) {
	t.Helper()
	ctx := context.Background()
	node := srv.getQRDBNode()
	require.NoError(t, node.Services().Barrier.BarrierInitialize(ctx, []byte("sealed-cluster-passphrase")))
	require.NoError(t, node.Unseal(ctx, qrdbsdk.Credentials{}))
	require.False(t, node.IsSealed())
}

// TestDeferredClusterCA_KeepsCAUnsettledUntilBound: a sealed cluster node's
// deferred start does not release the XKMS module, which would cache a
// keystore with no CA; it is released once the deferred start has bound the
// CA after the unseal.
func TestDeferredClusterCA_KeepsCAUnsettledUntilBound(t *testing.T) {
	srv := newSealedClusterTestServer(t)
	require.NoError(t, srv.initializeCA())
	require.True(t, srv.clusterCADeferred)
	assert.False(t, srv.caSettled.Load(), "the deferred start leaves the CA unsettled")
	assert.Nil(t, srv.xkmsServiceForModule(), "the XKMS module stays unavailable while the CA is deferred")

	unsealTestNode(t, srv)
	orig := initializeCAFn
	t.Cleanup(func() { initializeCAFn = orig })
	settledInside := true
	initializeCAFn = func(s *Server) error {
		settledInside = s.caSettled.Load()
		return nil
	}
	require.NoError(t, srv.initializeDeferredClusterCA())
	assert.False(t, settledInside, "the CA stays unsettled while the deferred start runs")
	assert.True(t, srv.caSettled.Load(), "the CA is settled once the deferred start has bound it")
}

// TestDeferredClusterCA_RefusedCAPublishesNoRuntimeTLS: when the deferred
// cluster CA fails its start-up checks after the unseal, the full listeners
// never get a TLS configuration: they keep refusing handshakes, and the
// sealed credentials never become the runtime configuration (#3737).
func TestDeferredClusterCA_RefusedCAPublishesNoRuntimeTLS(t *testing.T) {
	srv := newSealedClusterTestServer(t)
	require.NoError(t, srv.initializeCA())
	require.True(t, srv.clusterCADeferred)
	require.NotNil(t, srv.sealedTLSConfig)

	unsealTestNode(t, srv)
	orig := initializeCAFn
	t.Cleanup(func() { initializeCAFn = orig })
	initializeCAFn = func(*Server) error { return ErrCAStoreUnloadable }
	require.ErrorIs(t, srv.initializeDeferredClusterCA(), ErrCAStoreUnloadable)
	assert.Nil(t, srv.serverTLSConfigRef(), "a refused CA publishes no runtime TLS configuration")
	_, err := srv.unifiedServerTLSConfig().GetConfigForClient(&tls.ClientHelloInfo{})
	var notReady *UnifiedTLSNotReadyError
	assert.ErrorAs(t, err, &notReady)
}

// TestSealedClusterStart_CredentialBackedPasswordDefersResolution: a sealed
// cluster node whose root key password is a credential reference reaches the
// sealed window: the password, and the node-backed credential resolver it
// needs, wait for the unseal.
func TestSealedClusterStart_CredentialBackedPasswordDefersResolution(t *testing.T) {
	srv := newSealedClusterTestServer(t)
	srv.config.CA.RootKeyPassword = "credential://cluster-ca-root-key-password"
	require.NoError(t, srv.initializeCA(), "the sealed node reaches the unseal listeners")
	assert.True(t, srv.clusterCADeferred)
	assert.Nil(t, srv.secretRegistry,
		"the credential resolver is built after the unseal, when the node's barrier registry exists")
}

// TestSealedClusterStart_SecretRegistryBuiltAfterUnsealOnEveryPath: a sealed
// cluster node defers its secret registry to the unseal whatever CA it runs.
// With an external CA, or with TLS off, initializeCA returns before the
// cluster CA is deferred, and the registry is still built once the node is
// unsealed, so the facade gets its credential:// and kms:// resolvers (#3737).
func TestSealedClusterStart_SecretRegistryBuiltAfterUnsealOnEveryPath(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, srv *Server)
	}{
		{"external CA", func(t *testing.T, srv *Server) {
			srv.config.Security.TLSEnabled = false
			srv.opts.externalCA = newFakeTrustedCA(t)
		}},
		{"TLS off", func(t *testing.T, srv *Server) {
			srv.config.Security.TLSEnabled = false
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newSealedClusterTestServer(t)
			tc.setup(t, srv)
			require.NoError(t, srv.initializeCA())
			assert.False(t, srv.clusterCADeferred, "this path does not defer the cluster CA")
			assert.Nil(t, srv.secretRegistry, "the registry waits for the node's barrier registry")
			assert.True(t, srv.secretRegistryDeferred)

			srv.initializeDeferredSecretRegistry()
			assert.Nil(t, srv.secretRegistry, "a sealed node still has no registry")

			unsealTestNode(t, srv)
			srv.initializeDeferredSecretRegistry()
			assert.NotNil(t, srv.secretRegistry, "the registry is built once the node is unsealed")
			assert.False(t, srv.secretRegistryDeferred)
		})
	}
}

// TestAdoptEnrolledClusterCAHierarchy_RefusesConflictingChain: an enrolled
// hierarchy whose certificates differ from those the node already holds is
// refused, and the held certificates are left as they were.
func TestAdoptEnrolledClusterCAHierarchy_RefusesConflictingChain(t *testing.T) {
	ours := newCAStartHierarchy(t)
	ours.stage(t)
	theirs := newCAStartHierarchy(t)
	theirs.stage(t)
	require.Equal(t, ours.rootCN, theirs.rootCN)
	theirRoot, theirInter := theirs.stagedCerts(t)
	ourRoot, _ := ours.stagedCerts(t)
	require.NotEqual(t, ourRoot.Raw, theirRoot.Raw)

	partial := newTestCertStore(t, "partial")
	require.NoError(t, partial.StoreCertificate(ourRoot))
	imported, err := adoptEnrolledClusterCAHierarchy(ours.cfg.Identity, []*x509.Certificate{theirRoot, theirInter}, partial, []*x509.Certificate{theirRoot}, theirs.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	assert.False(t, imported)
	held, err := partial.GetCertificate(ours.rootCN)
	require.NoError(t, err)
	assert.Equal(t, ourRoot.Raw, held.Raw, "the held root is kept")
	_, err = partial.GetCertificate(ours.interCN)
	assert.True(t, isCertNotFound(err), "nothing is adopted past a conflict: %v", err)
}

// TestAdoptStagedClusterCACerts_UnrelatedAnchorRefused: a staged certificate
// set that does not hold the anchor the node enrolled against is refused
// before any certificate is written (#3737).
func TestAdoptStagedClusterCACerts_UnrelatedAnchorRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	other, _ := newTestSelfSigned(t, "Another Cluster Root")
	srv := withTempServer(t)
	srv.clusterCAConfig = h.cfg
	stagedPath := clustercasdk.StagedCACertsPath(srv.clusterCACacheDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(stagedPath), 0o700))
	require.NoError(t, os.WriteFile(stagedPath, append(certPEM(root), certPEM(inter)...), 0o600))

	local := newTestCertStore(t, "node")
	err := srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{other}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyNotAuthenticated)
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing of %q is written: %v", cn, getErr)
	}
}

// writeStagedCerts writes certs as the staged cluster CA certificate set of
// a new server over h's configuration, and returns the server.
func writeStagedCerts(t *testing.T, h *caStartHierarchy, certs ...*x509.Certificate) *Server {
	t.Helper()
	srv := withTempServer(t)
	srv.clusterCAConfig = h.cfg
	stagedPath := clustercasdk.StagedCACertsPath(srv.clusterCACacheDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(stagedPath), 0o700))
	var data []byte
	for _, cert := range certs {
		data = append(data, certPEM(cert)...)
	}
	require.NoError(t, os.WriteFile(stagedPath, data, 0o600))
	return srv
}

// TestAdoptStagedClusterCACerts_StaleIntermediateNotWritten: a staged set
// with the cluster's root and an intermediate that does not certify the
// runtime signing key is refused before its first certificate is written,
// so removing the bad staging file leaves the store empty; a staged set that
// lacks a configured certificate is refused the same way (#3740).
func TestAdoptStagedClusterCACerts_StaleIntermediateNotWritten(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	stale := h.reissueIntermediate(t, root)

	srv := writeStagedCerts(t, h, root, stale)
	local := newTestCertStore(t, "node")
	err := srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.Error(t, err)
	assert.ErrorContains(t, err, fmt.Sprintf("signing key of %q does not match", h.interCN))
	for _, cn := range []string{h.rootCN, h.interCN} {
		_, getErr := local.GetCertificate(cn)
		assert.True(t, isCertNotFound(getErr), "nothing of %q is written: %v", cn, getErr)
	}

	srv = writeStagedCerts(t, h, root)
	err = srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAStagedIncomplete)
	_, getErr := local.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(getErr), "nothing is written: %v", getErr)

	srv = writeStagedCerts(t, h, root, inter)
	require.NoError(t, srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners()))
	held, getErr := local.GetCertificate(h.interCN)
	require.NoError(t, getErr)
	assert.Equal(t, inter.Raw, held.Raw, "the corrected staged set is adopted")
}

// TestAdoptStagedClusterCACerts_ConflictWithHeldRefused: a staged
// intermediate that differs from the one the store holds is refused and the
// held certificate is kept (#3740).
func TestAdoptStagedClusterCACerts_ConflictWithHeldRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	stale := h.reissueIntermediate(t, root)

	local := newTestCertStore(t, "node")
	require.NoError(t, local.StoreCertificate(inter))
	srv := writeStagedCerts(t, h, root, stale)
	err := srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	held, getErr := local.GetCertificate(h.interCN)
	require.NoError(t, getErr)
	assert.Equal(t, inter.Raw, held.Raw, "the held intermediate is kept")
	_, getErr = local.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(getErr), "nothing is written past a conflict: %v", getErr)
}

// failingStoreCertStore is a certificate store whose writes fail.
type failingStoreCertStore struct {
	xkmssdk.CertStore
}

func (failingStoreCertStore) StoreCertificate(*x509.Certificate) error {
	return errors.New("disk full")
}

// TestAdoptStagedClusterCACerts_StorageFailurePropagated: a certificate the
// store cannot write fails the adoption; it is not taken for a duplicate
// (#3740).
func TestAdoptStagedClusterCACerts_StorageFailurePropagated(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	srv := writeStagedCerts(t, h, root, inter)
	local := failingStoreCertStore{CertStore: newTestCertStore(t, "node")}
	err := srv.adoptStagedClusterCACerts(local, h.cfg.Identity, []*x509.Certificate{root}, h.verifySigners())
	require.Error(t, err)
	assert.ErrorContains(t, err, "disk full")
}

// TestAdoptEnrolledClusterCAHierarchy_CompleteStoreConflictRefused: a node
// whose store already holds the whole hierarchy, with an older intermediate
// than the one its enrollment delivered, is refused: the conflict is
// checked before the no-write return of a complete store (#3740).
func TestAdoptEnrolledClusterCAHierarchy_CompleteStoreConflictRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	root, inter := h.stagedCerts(t)
	renewed := h.reissueIntermediate(t, root)

	local := newTestCertStore(t, "node")
	require.NoError(t, local.StoreCertificate(root))
	require.NoError(t, local.StoreCertificate(inter))
	imported, err := adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, renewed}, local, []*x509.Certificate{root}, h.verifySigners())
	require.ErrorIs(t, err, errClusterCAHierarchyConflict)
	assert.False(t, imported)
	held, err := local.GetCertificate(h.interCN)
	require.NoError(t, err)
	assert.Equal(t, inter.Raw, held.Raw, "the held intermediate is kept")

	imported, err = adoptEnrolledClusterCAHierarchy(h.cfg.Identity, []*x509.Certificate{root, inter}, local, []*x509.Certificate{root}, h.verifySigners())
	require.NoError(t, err, "the matching enrollment passes")
	assert.False(t, imported)
}

// TestNewClusterEnrollmentMaterial_KeepsChainCAs: the enrollment material
// keeps the CA certificates of the enrollment certificate's chain, which a
// joiner adopts with the anchors.
func TestNewClusterEnrollmentMaterial_KeepsChainCAs(t *testing.T) {
	anchor, pair := newTestSelfSigned(t, "Cluster Enrollment Anchor")
	pair.Certificate = append(pair.Certificate, anchor.Raw)
	m, err := newClusterEnrollmentMaterial(certPEM(anchor), nil, nil, &pair)
	require.NoError(t, err)
	got := m.caCertificates()
	require.Len(t, got, 2, "the anchor and the chain's CA")
	assert.Equal(t, anchor.Raw, got[1].Raw)
}

// dialSealedListener dials the sealed listener at addr until it serves TLS
// under a certificate that verifies against serverCA, and returns that
// certificate.
func dialSealedListener(addr string, wait time.Duration, serverCA *x509.Certificate) ([]byte, error) {
	deadline := time.Now().Add(wait)
	roots := x509.NewCertPool()
	roots.AddCert(serverCA)
	for {
		// The client verifies the served certificate against the expected CA.
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr,
			&tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"}})
		if err == nil {
			raw := conn.ConnectionState().PeerCertificates[0].Raw
			_ = conn.Close()
			return raw, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSealedClusterStart_UnsealAdoptsOriginalCA drives a sealed cluster node
// whose first boot pre-staged the cluster CA through the sealed window and
// the unseal: the sealed window serves the configured API certificate, and
// after the unseal the node adopts the staged root, binds the ceremony CA to
// it, and serves the configured API certificate.
func TestSealedClusterStart_UnsealAdoptsOriginalCA(t *testing.T) {
	ctx := context.Background()
	srv := newSealedClusterTestServer(t)
	require.Empty(t, srv.config.Server.Unix.Socket, "a TCP-only test never binds, nor unlinks, the user's Unix socket")
	dir := t.TempDir()
	apiCert, apiPair := newTestSelfSigned(t, "Operator API")
	srv.config.Security.TLSCertFile, srv.config.Security.TLSKeyFile = writeTestPair(t, dir, "api", apiCert, apiPair)

	// The first boot's pre-stage, before the datastore exists: the hierarchy
	// in the strategy's node-local bootstrap keystore and its certificates in
	// the staged certificate set.
	deps, err := srv.clusterStrategyDeps(nil, nil)
	require.NoError(t, err)
	resolve, err := srv.clusterCAKeyStrategy.BootstrapBackends(ctx, deps)
	require.NoError(t, err)
	bootKeys, err := resolve(string(xkmssdk.StoreSoftware))
	require.NoError(t, err)
	staging := newTestCertStore(t, "staging")
	stagingStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "staging-state"))
	require.NoError(t, err)
	stager, err := xkmsca.NewHierarchicalCA(&xkmssdk.TrustedCAMultiIdentityParams{
		Config:          srv.clusterCAConfig,
		KeyStore:        bootKeys,
		CertStore:       staging,
		SerialGen:       xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(stagingStorage)),
		BackendForStore: func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) { return bootKeys, nil },
		RevocationStore: stagingStorage,
	})
	require.NoError(t, err)
	require.NoError(t, stager.Init(ctx))
	var staged []byte
	for _, id := range srv.clusterCAConfig.Identity {
		cert, getErr := staging.GetCertificate(id.Subject.CommonName)
		require.NoError(t, getErr)
		staged = append(staged, certPEM(cert)...)
	}
	stagedPath := clustercasdk.StagedCACertsPath(srv.clusterCACacheDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(stagedPath), 0o700))
	require.NoError(t, os.WriteFile(stagedPath, staged, 0o600))
	stagedRoot, err := staging.GetCertificate(srv.clusterCAConfig.Identity[0].Subject.CommonName)
	require.NoError(t, err)
	// The node enrolled against the cluster root it staged.
	enrolled := srv.clusterEnrollment.certificate
	srv.clusterEnrollment, err = newClusterEnrollmentMaterial(certPEM(stagedRoot), nil, nil, &enrolled)
	require.NoError(t, err)

	// The operator: reach the sealed gRPC listener, then unseal.
	addr := sealedListenAddress(srv.config, srv.config.Server.GRPC.Port)
	served := make(chan []byte, 1)
	unsealed := make(chan error, 1)
	go func() {
		raw, dialErr := dialSealedListener(addr, 60*time.Second, apiCert)
		served <- raw
		if dialErr != nil {
			srv.TriggerShutdown()
			unsealed <- dialErr
			return
		}
		unsealed <- srv.getQRDBNode().Services().Barrier.BarrierInitialize(context.Background(), []byte("sealed-cluster-passphrase"))
	}()

	require.NoError(t, srv.startCAAcrossSeal(), "the sealed cluster node completes its CA start after the unseal")
	require.NoError(t, <-unsealed)
	assert.Equal(t, apiCert.Raw, <-served, "the sealed window serves the configured API certificate")

	assert.False(t, srv.clusterCADeferred)
	require.NotNil(t, srv.xkmsCA, "the cluster CA opens after the unseal")
	root, err := srv.xkmsCA.TrustedRoot()
	require.NoError(t, err)
	assert.Equal(t, stagedRoot.Raw, root.Raw, "the node adopts the original root")
	assert.NotNil(t, srv.ceremonyCA.resolve(), "the ceremony CA is bound to the cluster CA")
	assert.True(t, srv.caSettled.Load())
	require.NotNil(t, srv.tlsConfig)
	require.NotEmpty(t, srv.tlsConfig.Certificates)
	assert.Equal(t, apiCert.Raw, srv.tlsConfig.Certificates[0].Certificate[0],
		"after the unseal the node serves the configured API certificate")
}
