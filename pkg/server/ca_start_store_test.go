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

package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
	clustercasdk "github.com/jeremyhahn/go-xkms/sdk/go/clusterca"
)

// caStartStoreCA wraps the CA the server builds so a test can choose what
// Load reports and count how often Init runs.
type caStartStoreCA struct {
	xkmssdk.TrustedCA

	loadErr   error // when non-nil, Load returns it instead of the real result
	initCalls atomic.Int32
}

func (c *caStartStoreCA) Load(ctx context.Context) error {
	if c.loadErr != nil {
		return c.loadErr
	}
	return c.TrustedCA.Load(ctx)
}

func (c *caStartStoreCA) Init(ctx context.Context) error {
	c.initCalls.Add(1)
	return c.TrustedCA.Init(ctx)
}

// startCAWithLoadErr runs initializeCA on a fresh server whose CA Load
// returns loadErr (nil keeps the real Load) and returns the start-up error
// together with the wrapping CA.
func startCAWithLoadErr(t *testing.T, loadErr error) (error, *caStartStoreCA) {
	t.Helper()
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	var wrapped *caStartStoreCA
	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(p *xkmssdk.TrustedCAParams) (xkmssdk.TrustedCA, error) {
		inner, err := origFn(p)
		if err != nil {
			return nil, err
		}
		wrapped = &caStartStoreCA{TrustedCA: inner, loadErr: loadErr}
		return wrapped, nil
	}
	seamMu.Unlock()
	t.Cleanup(func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	})

	startErr := srv.initializeCA()
	require.NotNil(t, wrapped, "the CA constructor seam must be reached")
	return startErr, wrapped
}

// TestCAStart_RefusesStoreItCannotLoad: when Load reports anything other
// than an empty store, start-up refuses with ErrCAStoreUnloadable and never
// creates a new CA.
func TestCAStart_RefusesStoreItCannotLoad(t *testing.T) {
	cases := map[string]error{
		"read_failure": fmt.Errorf("failed to load root certificate: %w",
			errors.New("certificate store read failed")),
		"key_missing": fmt.Errorf("root key not found: %w", xkmsacme.CAErrKeyStoreRequired),
	}
	for name, loadErr := range cases {
		t.Run(name, func(t *testing.T) {
			startErr, ca := startCAWithLoadErr(t, loadErr)
			require.Error(t, startErr, "start-up must refuse a CA store it cannot load")
			assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
			assert.ErrorIs(t, startErr, loadErr, "the load failure is kept as the cause")
			assert.Equal(t, int32(0), ca.initCalls.Load(), "no new CA may be created")
		})
	}
}

// TestCAStart_InitialisesEmptyStore: an empty store (Load reports
// ErrCertificateNotFound) gets a new CA, created exactly once.
func TestCAStart_InitialisesEmptyStore(t *testing.T) {
	t.Run("real_empty_store", func(t *testing.T) {
		startErr, ca := startCAWithLoadErr(t, nil)
		require.NoError(t, startErr)
		assert.Equal(t, int32(1), ca.initCalls.Load())
	})
	t.Run("wrapped_not_found", func(t *testing.T) {
		notFound := fmt.Errorf("root certificate: %w", xkmsacme.CAErrCertificateNotFound)
		startErr, ca := startCAWithLoadErr(t, notFound)
		require.NoError(t, startErr)
		assert.Equal(t, int32(1), ca.initCalls.Load())
	})
}

// TestCAStartGuard_ConsumesXKMSThroughItsSDK: the start-up guard consumes
// go-xkms through its SDK only (docs/certificate-authority/architecture.md):
// it imports no go-xkms implementation package.
func TestCAStartGuard_ConsumesXKMSThroughItsSDK(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "ca_start_errors.go", nil, parser.ImportsOnly)
	require.NoError(t, err)
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		require.NoError(t, err)
		if strings.HasPrefix(path, "github.com/jeremyhahn/go-xkms/") {
			assert.True(t, strings.HasPrefix(path, "github.com/jeremyhahn/go-xkms/sdk/go"),
				"ca_start_errors.go imports the go-xkms implementation package %q", path)
		}
	}
}

// caStartSeam routes the server's CA constructor through the real one and
// keeps the constructor's params and the wrapping CA of the latest call, so a
// test can reach the stores start-up used and count Init calls.
type caStartSeam struct {
	params *xkmssdk.TrustedCAParams
	ca     *caStartStoreCA
}

// newCAStartServer returns a server with TLS enabled whose CA constructor
// is recorded by the returned seam.
func newCAStartServer(t *testing.T) (*Server, *caStartSeam) {
	t.Helper()
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	seam := &caStartSeam{}
	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(p *xkmssdk.TrustedCAParams) (xkmssdk.TrustedCA, error) {
		inner, err := origFn(p)
		if err != nil {
			return nil, err
		}
		seam.params = p
		seam.ca = &caStartStoreCA{TrustedCA: inner}
		return seam.ca, nil
	}
	seamMu.Unlock()
	t.Cleanup(func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	})
	return srv, seam
}

// TestInitializeCA_EmptyStoreInitializes: with nothing of the CA in either
// store, start-up creates the CA once, and a CA built over the same stores
// then loads it.
func TestInitializeCA_EmptyStoreInitializes(t *testing.T) {
	srv, seam := newCAStartServer(t)
	require.NoError(t, srv.initializeCA())
	assert.Equal(t, int32(1), seam.ca.initCalls.Load(), "an empty store gets a new CA")

	reloaded, err := xkmssdk.NewTrustedCA(seam.params)
	require.NoError(t, err)
	require.NoError(t, reloaded.Load(context.Background()), "the created CA loads from its store")
}

// TestInitializeCA_RootCertMissingRootKeyPresentRefused: the root key is in
// the key backend but the root certificate is not in the certificate store.
// Start-up refuses, names the root certificate, and creates neither a key
// nor a certificate.
func TestInitializeCA_RootCertMissingRootKeyPresentRefused(t *testing.T) {
	ctx := context.Background()
	srv, seam := newCAStartServer(t)
	require.NoError(t, srv.initializeCA())

	root, err := seam.ca.TrustedRoot()
	require.NoError(t, err)
	rootCN := root.Subject.CommonName
	keyAttrs, err := seam.ca.CAKeyAttributes("")
	require.NoError(t, err)
	keys, err := seam.params.BackendForStore(rootCN, keyAttrs.StoreType)
	require.NoError(t, err)
	keyBefore, err := keys.GetKey(ctx, keyAttrs)
	require.NoError(t, err)

	require.NoError(t, seam.params.CertStore.DeleteCertificate(rootCN))

	startErr := srv.initializeCA()
	require.Error(t, startErr, "start-up must refuse a store that holds the root key without its certificate")
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("certificate of %q", rootCN))
	assert.Equal(t, int32(0), seam.ca.initCalls.Load(), "no new CA may be created")

	keyAfter, err := keys.GetKey(ctx, keyAttrs)
	require.NoError(t, err)
	assert.Equal(t, keyBefore, keyAfter, "the root key is left as it was")
	_, err = seam.params.CertStore.GetCertificate(rootCN)
	assert.Error(t, err, "no root certificate is written")
}

// TestInitializeCA_RenamedRootRefused: the root's configured name changes
// between boots while the previous root certificate and key stay in the
// store. Lookups by the new name miss, but the store is not empty: start-up
// refuses, names the root it holds, and creates no new root.
func TestInitializeCA_RenamedRootRefused(t *testing.T) {
	srv, seam := newCAStartServer(t)
	require.NoError(t, srv.initializeCA())
	oldCN := srv.config.CA.RootCommonName
	oldRoot, err := seam.params.CertStore.GetCertificate(oldCN)
	require.NoError(t, err)

	srv.config.CA.RootCommonName = "QuicBaaS Renamed Root CA"
	startErr := srv.initializeCA()
	require.Error(t, startErr, "start-up must refuse a store that holds a root under its old name")
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("CA certificate under another name of %q", oldCN))
	assert.Equal(t, int32(0), seam.ca.initCalls.Load(), "no new root may be created")

	_, err = seam.params.CertStore.GetCertificate("QuicBaaS Renamed Root CA")
	assert.Error(t, err, "no certificate is written under the new name")
	kept, err := seam.params.CertStore.GetCertificate(oldCN)
	require.NoError(t, err)
	assert.Equal(t, oldRoot.Raw, kept.Raw, "the old root is left as it was")
}

// TestInitializeCA_RootAlgorithmChangedRefused: the root certificate is lost
// and the configured root key algorithm changes from ECDSA to RSA while the
// common name stays. The lookup of the configured (RSA) key misses, but the
// old ECDSA root key under the same name is still in the store: start-up
// refuses, names that CA key, and creates no replacement trust anchor.
func TestInitializeCA_RootAlgorithmChangedRefused(t *testing.T) {
	ctx := context.Background()
	srv, seam := newCAStartServer(t)
	require.NotEqual(t, "RSA", srv.config.CA.RootKeyAlgorithm, "the first boot uses ECDSA")
	require.NoError(t, srv.initializeCA())
	rootCN := srv.config.CA.RootCommonName
	keyAttrs, err := seam.ca.CAKeyAttributes("")
	require.NoError(t, err)
	keys, err := seam.params.BackendForStore(rootCN, keyAttrs.StoreType)
	require.NoError(t, err)
	keyBefore, err := keys.GetKey(ctx, keyAttrs)
	require.NoError(t, err)
	require.NoError(t, seam.params.CertStore.DeleteCertificate(rootCN))

	srv.config.CA.RootKeyAlgorithm = "RSA"
	startErr := srv.initializeCA()
	require.Error(t, startErr, "start-up must refuse a store that holds the root key under another algorithm")
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("CA key of %q", rootCN))
	assert.Equal(t, int32(0), seam.ca.initCalls.Load(), "no replacement trust anchor may be created")

	keyAfter, err := keys.GetKey(ctx, keyAttrs)
	require.NoError(t, err)
	assert.Equal(t, keyBefore, keyAfter, "the old root key is left as it was")
	_, err = seam.params.CertStore.GetCertificate(rootCN)
	assert.Error(t, err, "no root certificate is written")
}

// caStartHierarchy is the cluster CA — a root and the cluster intermediate,
// as the server configures them — over stores in a test directory.
type caStartHierarchy struct {
	cfg     *xkmssdk.TrustedCAMultiIdentityConfig
	stores  clusterCAStores
	keys    xkmssdk.TrustedCABackendForStoreFunc
	store   caStore // the store start-up inspects, set by newCA
	rootCN  string
	interCN string
}

func newCAStartHierarchy(t *testing.T) *caStartHierarchy {
	t.Helper()
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	srv, err := NewServer(cfg)
	require.NoError(t, err)

	dir := t.TempDir()
	newStorage := func(name string) xkmssdk.StorageBackend {
		st, err := xkmssdk.NewFileStorageBackend(filepath.Join(dir, name))
		require.NoError(t, err)
		return st
	}
	certStorage := newStorage("certs")
	certAdapter := xkmssdk.NewStorageCertAdapter(certStorage)
	certs, err := xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{
		CertStorage: certAdapter,
	})
	require.NoError(t, err)
	pkcs8, err := xkmssdk.NewPKCS8Backend(&xkmssdk.PKCS8BackendConfig{
		KeyStorage:         newStorage("keys"),
		AllowPlaintextKeys: true,
	})
	require.NoError(t, err)
	backend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     pkcs8,
		CertStorage: certStorage,
	})
	require.NoError(t, err)

	caConfig := srv.buildClusterCAMultiIdentityConfig(xkmssdk.StoreSoftware)
	require.Len(t, caConfig.Identity, 2)
	require.Equal(t, 0, caConfig.SelectedCA, "the cluster CA issues from its root")
	return &caStartHierarchy{
		cfg: caConfig,
		stores: clusterCAStores{
			certs:       certs,
			certIDs:     certAdapter.ListCerts,
			keys:        backend,
			leafKeys:    backend,
			serials:     newStorage("serials"),
			revocations: newStorage("revocations"),
		},
		keys:    func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) { return backend, nil },
		rootCN:  caConfig.Identity[0].Subject.CommonName,
		interCN: caConfig.Identity[1].Subject.CommonName,
	}
}

// newCA builds the cluster CA through the server's constructor over the
// hierarchy's stores, keeps the store start-up inspects, and wraps the CA
// to count Init.
func (h *caStartHierarchy) newCA(t *testing.T) *caStartStoreCA {
	t.Helper()
	inner, store, err := newClusterCA(h.cfg, h.stores)
	require.NoError(t, err)
	h.store = store
	return &caStartStoreCA{TrustedCA: inner}
}

// stage creates the whole hierarchy in the stores, root and intermediate,
// as the cluster's first node pre-stages it before the runtime CA loads.
func (h *caStartHierarchy) stage(t *testing.T) {
	t.Helper()
	staging, err := xkmsca.NewHierarchicalCA(&xkmssdk.TrustedCAMultiIdentityParams{
		Config:          h.cfg,
		KeyStore:        h.stores.keys,
		CertStore:       h.stores.certs,
		SerialGen:       xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(h.stores.serials)),
		BackendForStore: h.keys,
		RevocationStore: h.stores.revocations,
	})
	require.NoError(t, err)
	require.NoError(t, staging.Init(context.Background()))
	_, err = h.stores.certs.GetCertificate(h.interCN)
	require.NoError(t, err, "the staged hierarchy holds the intermediate")
}

// TestInitializeCA_RootPresentIntermediateMissingRefused: the cluster CA,
// built by the server's constructor over its store wiring, issues from its
// root, so it loads with the root alone. With the root certificate and key
// present and the intermediate certificate removed, start-up refuses before
// the CA is adopted, names the intermediate, and leaves the root certificate
// as it was.
func TestInitializeCA_RootPresentIntermediateMissingRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)

	h.stage(t)

	first := h.newCA(t)
	created, err := loadOrCreateCA(ctx, first, h.store)
	require.NoError(t, err)
	require.False(t, created, "the staged CA loads")
	rootBefore, err := h.store.certs.GetCertificate(h.rootCN)
	require.NoError(t, err)
	require.NoError(t, h.store.certs.DeleteCertificate(h.interCN))

	again := h.newCA(t)
	created, startErr := loadOrCreateCA(ctx, again, h.store)
	require.Error(t, startErr, "start-up must refuse a store that holds the root without its intermediate")
	assert.False(t, created)
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("certificate of %q", h.interCN))
	assert.Equal(t, int32(0), again.initCalls.Load(), "no new CA may be created")

	rootAfter, err := h.store.certs.GetCertificate(h.rootCN)
	require.NoError(t, err)
	assert.Equal(t, rootBefore.Raw, rootAfter.Raw, "the root certificate is left as it was")
}

// TestInitializeCA_ClusterJoinerWithSharedKeyRefused: a joining node has
// nothing staged, nothing published to import, and an empty certificate
// store, while the cluster's root key already exists in the shared runtime
// keystore. Start-up refuses with
// ErrCAStoreUnloadable naming the shared key, and never runs Init, which
// would fork the cluster's trust anchor.
func TestInitializeCA_ClusterJoinerWithSharedKeyRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)

	joinerStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "joiner-certs"))
	require.NoError(t, err)
	joinerAdapter := xkmssdk.NewStorageCertAdapter(joinerStorage)
	h.stores.certs, err = xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{CertStorage: joinerAdapter})
	require.NoError(t, err)
	h.stores.certIDs = joinerAdapter.ListCerts

	joiner := h.newCA(t)
	created, startErr := loadOrCreateCA(ctx, joiner, h.store)
	require.Error(t, startErr, "a joiner must not create a CA over the cluster's shared key")
	assert.False(t, created)
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("key of %q", h.rootCN))
	assert.Equal(t, int32(0), joiner.initCalls.Load(), "no new CA may be created")
	_, err = h.stores.certs.GetCertificate(h.rootCN)
	assert.Error(t, err, "no root certificate is written on the joiner")
}

// TestInitializeCA_ClusterStoresFromRunningNode drives the cluster CA through
// initializeCA as a real boot reaches it: the qrdb node is running but
// startService has not built the sharded client yet. The cluster CA stores
// are reached through the running node, so start-up gets to the store check
// instead of dereferencing the missing client; with nothing staged the
// production cluster constructor's empty store is refused, not initialized
// with the root alone.
func TestInitializeCA_ClusterStoresFromRunningNode(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Security.TLSEnabled = true
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	require.Nil(t, srv.qrdbClient, "the sharded client is built by startService, after initializeCA")

	srv.config.Raft.RaftEnrollment.CAKeyProtection = string(clustercasdk.KeyProtectNone)
	srv.clusterCAConfig = srv.buildClusterCAMultiIdentityConfig(xkmssdk.StoreSoftware)
	strategy, err := clustercasdk.NewClusterCAKeyStrategy("barrier")
	require.NoError(t, err)
	srv.clusterCAKeyStrategy = strategy

	var startErr error
	require.NotPanics(t, func() { startErr = srv.initializeCA() })
	require.Error(t, startErr, "an unstaged cluster CA is refused")
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable, "the documented refusal")
	assert.ErrorIs(t, startErr, errCAHierarchyNotStaged)
	assert.NotErrorIs(t, startErr, errClusterCANoQRDBNode)
	assert.Nil(t, srv.xkmsCA, "no CA is adopted")
}

// TestClusterCAShardStorage_NoNodeRefused: with neither the sharded client
// nor the qrdb node, the cluster CA stores are refused with an error, not a
// nil dereference.
func TestClusterCAShardStorage_NoNodeRefused(t *testing.T) {
	srv := withTempServer(t)
	_, err := srv.clusterCAShardStorage()
	assert.ErrorIs(t, err, errClusterCANoQRDBNode)
	_, err = srv.clusterCASerialStore()
	assert.ErrorIs(t, err, errClusterCANoQRDBNode)
	_, err = srv.clusterCARevocationStore()
	assert.ErrorIs(t, err, errClusterCANoQRDBNode)
}

// TestInitializeCA_ClusterEmptyStoreNotInitialized: the cluster CA built by
// the production constructor over empty stores is refused with
// ErrCAStoreUnloadable, for the hierarchy not staged. Its Init would write the root alone, a CA the next
// boot refuses for the missing intermediate, so it never runs.
func TestInitializeCA_ClusterEmptyStoreNotInitialized(t *testing.T) {
	h := newCAStartHierarchy(t)
	ca := h.newCA(t)
	created, err := loadOrCreateCA(context.Background(), ca, h.store)
	require.Error(t, err)
	assert.False(t, created)
	assert.ErrorIs(t, err, ErrCAStoreUnloadable, "the documented refusal")
	assert.ErrorIs(t, err, errCAHierarchyNotStaged)
	assert.Equal(t, int32(0), ca.initCalls.Load(), "no root-only CA may be created")
	_, certErr := h.stores.certs.GetCertificate(h.rootCN)
	assert.True(t, isCertNotFound(certErr), "no root certificate is written: %v", certErr)
}

// identityKeyAttrs returns the key attributes of the hierarchy's identity cn.
func (h *caStartHierarchy) identityKeyAttrs(t *testing.T, cn string) *xkmssdk.KeyAttributes {
	t.Helper()
	for i := range h.cfg.Identity {
		if h.cfg.Identity[i].Subject.CommonName == cn {
			attrs, err := h.cfg.Identity[i].ToKeyAttributes()
			require.NoError(t, err)
			return attrs
		}
	}
	t.Fatalf("no identity %q", cn)
	return nil
}

// TestInitializeCA_ClusterIntermediateKeyMissingRefused: with every
// certificate and the root key present, a staged cluster CA whose
// intermediate signing key is gone loads, but start-up refuses it and names
// the intermediate key: enrollment could not sign.
func TestInitializeCA_ClusterIntermediateKeyMissingRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	require.NoError(t, h.stores.keys.DeleteKey(ctx, h.identityKeyAttrs(t, h.interCN)))

	ca := h.newCA(t)
	created, err := loadOrCreateCA(ctx, ca, h.store)
	require.Error(t, err)
	assert.False(t, created)
	assert.ErrorIs(t, err, ErrCAStoreUnloadable)
	assert.ErrorContains(t, err, fmt.Sprintf("key of %q", h.interCN))
	assert.Equal(t, int32(0), ca.initCalls.Load())
}


// TestInitializeCA_BackendChangeStillSeesLocalCAKey: the CA certificates are
// lost and the configured signing backend changes (software to hardware), so
// the configured identities name a backend that holds nothing. The old root
// key is still in the node-local CA keystore start-up opened: the store is
// occupied, start-up refuses, and no new trust anchor is created (#3737).
func TestInitializeCA_BackendChangeStillSeesLocalCAKey(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	require.NoError(t, h.stores.certs.DeleteCertificate(h.interCN))
	require.NoError(t, h.stores.certs.DeleteCertificate(h.rootCN))

	dir := t.TempDir()
	keyStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(dir, "keys"))
	require.NoError(t, err)
	certStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(dir, "certs"))
	require.NoError(t, err)
	pkcs8, err := xkmssdk.NewPKCS8Backend(&xkmssdk.PKCS8BackendConfig{KeyStorage: keyStorage, AllowPlaintextKeys: true})
	require.NoError(t, err)
	hardware, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{Backend: pkcs8, CertStorage: certStorage})
	require.NoError(t, err)

	ca := h.newCA(t)
	store := h.store
	store.staged = false
	store.keys = func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) { return hardware, nil }
	store.localKeys = h.stores.keys

	created, err := loadOrCreateCA(ctx, ca, store)
	require.Error(t, err, "the old root key in the node-local keystore occupies the store")
	assert.False(t, created)
	assert.ErrorIs(t, err, ErrCAStoreUnloadable)
	assert.ErrorContains(t, err, fmt.Sprintf("CA key of %q", h.rootCN))
	assert.Equal(t, int32(0), ca.initCalls.Load(), "no replacement trust anchor may be created")
	listed, err := hardware.ListKeys(ctx)
	require.NoError(t, err)
	assert.Empty(t, listed, "nothing is created in the new backend")
}

// TestInitializeCA_ClusterIntermediateKeyReplacedRefused: the intermediate
// signing key is replaced, under the same key id, by another key (a restore
// from a different backup). Every certificate and key is found and the
// certificates chain, but the intermediate key is not the one its
// certificate certifies: start-up refuses before adoption, names it, and
// creates nothing.
func TestInitializeCA_ClusterIntermediateKeyReplacedRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	interAttrs := h.identityKeyAttrs(t, h.interCN)
	_, err := h.stores.keys.RotateKey(ctx, interAttrs)
	require.NoError(t, err, "replace the intermediate key under its key id")

	ca := h.newCA(t)
	created, startErr := loadOrCreateCA(ctx, ca, h.store)
	require.Error(t, startErr, "a CA whose intermediate key does not match its certificate is not adopted")
	assert.False(t, created)
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("signing key of %q does not match its certificate", h.interCN))
	assert.Equal(t, int32(0), ca.initCalls.Load(), "no new CA may be created")
}

// TestInitializeCA_RenamedHierarchyWithOnlyKeysRefused: the certificate
// store is lost and both identities are renamed, so no configured
// certificate or key is found; the old root key survives. Start-up names the
// CA key under its old name and creates no replacement trust anchor.
func TestInitializeCA_RenamedHierarchyWithOnlyKeysRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)
	oldRoot := h.rootCN

	emptyStorage, err := xkmssdk.NewFileStorageBackend(filepath.Join(t.TempDir(), "lost-certs"))
	require.NoError(t, err)
	emptyAdapter := xkmssdk.NewStorageCertAdapter(emptyStorage)
	h.stores.certs, err = xkmssdk.NewCertStore(&xkmssdk.CertStoreConfig{CertStorage: emptyAdapter})
	require.NoError(t, err)
	h.stores.certIDs = emptyAdapter.ListCerts

	renamed := *h.cfg
	renamed.Identity = append([]xkmssdk.TrustedCAIdentity(nil), h.cfg.Identity...)
	renamed.Identity[0].Subject.CommonName = "Renamed Root CA"
	renamed.Identity[1].Subject.CommonName = "Renamed Cluster CA"
	if renamed.Identity[1].ParentCA != "" {
		renamed.Identity[1].ParentCA = "Renamed Root CA"
	}
	h.cfg = &renamed

	ca := h.newCA(t)
	created, startErr := loadOrCreateCA(ctx, ca, h.store)
	require.Error(t, startErr, "a surviving CA key under its old name refuses the start")
	assert.False(t, created)
	assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
	assert.ErrorContains(t, startErr, fmt.Sprintf("CA key under another name of %q", oldRoot))
	assert.Equal(t, int32(0), ca.initCalls.Load(), "no replacement trust anchor may be created")
}

// caStartLeafNamed returns a self-signed leaf (not a CA) certificate with
// the common name cn.
func caStartLeafNamed(t *testing.T, cn string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// TestInitializeCA_IntermediateNotFromItsRootRefused: a certificate stored
// under the intermediate's name that is a leaf, or an intermediate of
// another hierarchy, does not pass: the CA loads from its root, but start-up
// refuses to adopt a hierarchy that cannot issue a valid chain.
func TestInitializeCA_IntermediateNotFromItsRootRefused(t *testing.T) {
	cases := map[string]struct {
		replacement func(t *testing.T, h *caStartHierarchy) *x509.Certificate
		reason      string
	}{
		"leaf_under_the_name": {
			replacement: func(t *testing.T, h *caStartHierarchy) *x509.Certificate {
				return caStartLeafNamed(t, h.interCN)
			},
			reason: "is not a CA certificate",
		},
		"intermediate_of_another_root": {
			replacement: func(t *testing.T, h *caStartHierarchy) *x509.Certificate {
				other := newCAStartHierarchy(t)
				other.stage(t)
				cert, err := other.stores.certs.GetCertificate(h.interCN)
				require.NoError(t, err)
				return cert
			},
			reason: "is not signed by",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := newCAStartHierarchy(t)
			h.stage(t)
			replacement := tc.replacement(t, h)
			require.Equal(t, h.interCN, replacement.Subject.CommonName)
			require.NoError(t, h.stores.certs.DeleteCertificate(h.interCN))
			require.NoError(t, h.stores.certs.StoreCertificate(replacement))

			ca := h.newCA(t)
			created, err := loadOrCreateCA(ctx, ca, h.store)
			require.Error(t, err)
			assert.False(t, created)
			assert.ErrorIs(t, err, ErrCAStoreUnloadable)
			assert.ErrorContains(t, err, fmt.Sprintf("the certificate of %q %s", h.interCN, tc.reason))
			assert.Equal(t, int32(0), ca.initCalls.Load())
		})
	}
}

// caStartDamagedLeafCerts is a certificate store that also lists a damaged
// issued certificate, whose read fails.
type caStartDamagedLeafCerts struct {
	xkmssdk.CertStore
	name string
	err  error
}

func (c caStartDamagedLeafCerts) GetCertificate(cn string) (*x509.Certificate, error) {
	if cn == c.name {
		return nil, c.err
	}
	return c.CertStore.GetCertificate(cn)
}

// TestInitializeCA_DamagedLeafDoesNotBlockLoadedCA: a CA that loads with its
// whole hierarchy and keys healthy is adopted even when the store also holds
// an issued certificate that cannot be read. The store-wide search is kept for
// the decision to create a new trust anchor.
func TestInitializeCA_DamagedLeafDoesNotBlockLoadedCA(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)
	h.stage(t)

	const leaf = "agent-7.example"
	damaged := errors.New("asn1: structure error: damaged certificate")
	h.stores.certs = caStartDamagedLeafCerts{CertStore: h.stores.certs, name: leaf, err: damaged}
	listAll := h.stores.certIDs
	h.stores.certIDs = func(ctx context.Context) ([]string, error) {
		ids, err := listAll(ctx)
		return append(ids, leaf), err
	}

	ca := h.newCA(t)
	created, err := loadOrCreateCA(ctx, ca, h.store)
	require.NoError(t, err, "a damaged issued certificate does not block a healthy CA")
	assert.False(t, created)

	// The same damaged certificate still refuses the creation of a new CA:
	// start-up cannot tell whether it is a CA.
	empty := newCAStartHierarchy(t)
	empty.stores.certs = caStartDamagedLeafCerts{CertStore: empty.stores.certs, name: leaf, err: damaged}
	empty.stores.certIDs = func(context.Context) ([]string, error) { return []string{leaf}, nil }
	fresh := empty.newCA(t)
	created, err = loadOrCreateCA(ctx, fresh, empty.store)
	require.Error(t, err)
	assert.False(t, created)
	assert.ErrorIs(t, err, ErrCAStoreUnloadable)
	assert.ErrorIs(t, err, damaged)
	assert.Equal(t, int32(0), fresh.initCalls.Load())
}

// caStartFailingCerts is a certificate store whose GetCertificate fails.
type caStartFailingCerts struct {
	xkmssdk.CertStore
	err error
}

func (c caStartFailingCerts) GetCertificate(string) (*x509.Certificate, error) { return nil, c.err }

// caStartFailingKeys is a key backend whose GetKey fails.
type caStartFailingKeys struct {
	xkmssdk.ServiceBackend
	err error
}

func (k caStartFailingKeys) GetKey(context.Context, *xkmssdk.KeyAttributes) (crypto.PrivateKey, error) {
	return nil, k.err
}

// TestInitializeCA_StoreLookupFailureRefused: Load reports the CA's
// certificate not found, so start-up looks in the stores to decide whether
// to create a CA. A certificate or key lookup that fails other than with
// not-found refuses the start: it is never taken for a missing item, and no
// CA is created.
func TestInitializeCA_StoreLookupFailureRefused(t *testing.T) {
	notFound := fmt.Errorf("root certificate: %w", xkmsacme.CAErrCertificateNotFound)
	cases := map[string]func(h *caStartHierarchy, lookupErr error) caStore{
		"certificate_lookup": func(h *caStartHierarchy, lookupErr error) caStore {
			st := h.store
			st.certs = caStartFailingCerts{CertStore: st.certs, err: lookupErr}
			return st
		},
		"key_lookup": func(h *caStartHierarchy, lookupErr error) caStore {
			st := h.store
			keys := h.keys
			st.keys = func(cn string, storeType xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) {
				backend, err := keys(cn, storeType)
				if err != nil {
					return nil, err
				}
				return caStartFailingKeys{ServiceBackend: backend, err: lookupErr}, nil
			}
			return st
		},
	}
	for name, failing := range cases {
		t.Run(name, func(t *testing.T) {
			h := newCAStartHierarchy(t)
			lookupErr := errors.New("store read failed: input/output error")
			ca := h.newCA(t)
			ca.loadErr = notFound

			created, startErr := loadOrCreateCA(context.Background(), ca, failing(h, lookupErr))
			require.Error(t, startErr, "a failed store lookup must refuse the start")
			assert.False(t, created)
			assert.ErrorIs(t, startErr, ErrCAStoreUnloadable)
			assert.ErrorIs(t, startErr, lookupErr, "the lookup failure is kept as the cause")
			assert.Equal(t, int32(0), ca.initCalls.Load(), "no new CA may be created")
		})
	}
}
