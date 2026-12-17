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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	certs, err := xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{CertStorage: xkmssdk.NewStorageCertAdapter(storage)})
	require.NoError(t, err)
	return certs
}

// TestInitializeCA_ClusterJoinerImportsPublishedHierarchy: the first node
// loads the staged cluster CA and publishes its hierarchy; a second node,
// with the cluster's keys in the shared keystore and nothing in its own
// certificate store, imports the published hierarchy authenticated by the
// root it enrolled against, and loads the original root without any Init.
func TestInitializeCA_ClusterJoinerImportsPublishedHierarchy(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	first := h.newCA(t)
	created, err := loadOrCreateCA(ctx, first, h.store)
	require.NoError(t, err)
	require.False(t, created)
	root, err := h.stores.certs.GetCertificate(h.rootCN)
	require.NoError(t, err)

	published := newTestCertStore(t, "published")
	require.NoError(t, publishClusterCAHierarchy(h.cfg.Identity, h.stores.certs, published))

	joinerStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "joiner-certs"))
	require.NoError(t, err)
	joinerAdapter := xkmssdk.NewStorageCertAdapter(joinerStorage)
	h.stores.certs, err = xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{CertStorage: joinerAdapter})
	require.NoError(t, err)
	h.stores.certIDs = joinerAdapter.ListCerts

	imported, err := importClusterCAHierarchy(h.cfg.Identity, published, h.stores.certs, []*x509.Certificate{root})
	require.NoError(t, err)
	require.True(t, imported, "the joiner imports the published hierarchy")

	joiner := h.newCA(t)
	created, err = loadOrCreateCA(ctx, joiner, h.store)
	require.NoError(t, err, "the joiner loads the established cluster CA")
	assert.False(t, created)
	assert.Equal(t, int32(0), joiner.initCalls.Load(), "the joiner creates no CA")
	joinerRoot, err := joiner.TrustedRoot()
	require.NoError(t, err)
	assert.Equal(t, root.Raw, joinerRoot.Raw, "the joiner serves the original root")

	again, err := importClusterCAHierarchy(h.cfg.Identity, published, h.stores.certs, []*x509.Certificate{root})
	require.NoError(t, err)
	assert.False(t, again, "a store that holds the hierarchy imports nothing")
}

// TestImportClusterCAHierarchy_UnauthenticatedRefused: a published hierarchy
// that does not hold the trust anchor the node enrolled against is refused,
// and nothing is written to the node's certificate store.
func TestImportClusterCAHierarchy_UnauthenticatedRefused(t *testing.T) {
	h := newCAStartHierarchy(t)
	h.stage(t)
	published := newTestCertStore(t, "published")
	require.NoError(t, publishClusterCAHierarchy(h.cfg.Identity, h.stores.certs, published))

	other, _ := newTestSelfSigned(t, "Another Root")
	local := newTestCertStore(t, "joiner")
	imported, err := importClusterCAHierarchy(h.cfg.Identity, published, local, []*x509.Certificate{other})
	require.ErrorIs(t, err, errClusterCAHierarchyNotAuthenticated)
	assert.False(t, imported)
	_, err = local.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(err), "nothing is imported: %v", err)

	nothing := newTestCertStore(t, "nothing-published")
	imported, err = importClusterCAHierarchy(h.cfg.Identity, nothing, local, nil)
	require.NoError(t, err, "nothing published leaves the refusal to the store guard")
	assert.False(t, imported)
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

	hierarchy, err := srv.clusterCAHierarchyStore()
	require.NoError(t, err)
	for _, id := range srv.clusterCAConfig.Identity {
		_, err := hierarchy.GetCertificate(id.Subject.CommonName)
		assert.NoError(t, err, "the hierarchy is published: %s", id.Subject.CommonName)
	}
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
	require.NotNil(t, srv.tlsConfig)
	require.Len(t, srv.tlsConfig.Certificates, 1)
	assert.Equal(t, anchor.Raw, srv.tlsConfig.Certificates[0].Certificate[0], "the unseal listeners serve the enrollment certificate")
	assert.Equal(t, uint16(tls.VersionTLS13), srv.tlsConfig.MinVersion)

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
