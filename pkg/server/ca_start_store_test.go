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
	"crypto/x509"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"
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

// caStartHierarchy is a CA with a root and one intermediate over stores in
// a test directory.
type caStartHierarchy struct {
	params  *xkmssdk.TrustedCAMultiIdentityParams
	store   caStore
	rootCN  string
	interCN string
}

func newCAStartHierarchy(t *testing.T) *caStartHierarchy {
	t.Helper()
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
	keys := func(string, xkmssdk.StoreType) (xkmssdk.ServiceBackend, error) { return backend, nil }

	keyConfig := func() *xkmssdk.KeyConfig {
		return &xkmssdk.KeyConfig{
			KeyAlgorithm:       xkmssdk.AlgorithmECDSA,
			KeyType:            xkmssdk.KeyTypeStringCA,
			Hash:               xkmssdk.HashSHA256,
			SignatureAlgorithm: xkmssdk.SigECDSAWithSHA256,
			StoreType:          xkmssdk.StoreSoftware,
			ECCConfig:          &xkmssdk.KeyECCConfig{Curve: xkmssdk.CurveP256},
		}
	}
	rootCN, interCN := "Start Test Root CA", "Start Test Intermediate CA"
	cfg := &xkmssdk.TrustedCAMultiIdentityConfig{
		Identity: []xkmssdk.TrustedCAIdentity{
			{
				Subject: xkmssdk.TrustedCASubject{CommonName: rootCN},
				Valid:   10,
				Keys:    []*xkmssdk.KeyConfig{keyConfig()},
				IsRoot:  true,
			},
			{
				Subject:  xkmssdk.TrustedCASubject{CommonName: interCN},
				Valid:    5,
				Keys:     []*xkmssdk.KeyConfig{keyConfig()},
				ParentCA: rootCN,
			},
		},
		DefaultValidityDays: 30,
		HomeDir:             dir,
	}
	return &caStartHierarchy{
		params: &xkmssdk.TrustedCAMultiIdentityParams{
			Config:          cfg,
			KeyStore:        backend,
			CertStore:       certs,
			SerialGen:       xkmssdk.NewSerialGenerator(xkmssdk.NewBackendStorage(newStorage("serials"))),
			BackendForStore: keys,
			RevocationStore: newStorage("revocations"),
		},
		store:   caStore{identities: cfg.Identity, certs: certs, keys: keys, certIDs: certAdapter.ListCerts},
		rootCN:  rootCN,
		interCN: interCN,
	}
}

// newCA builds a CA that keeps the whole hierarchy over the hierarchy's
// stores, so Init creates and Load reads every intermediate, and wraps it to
// count Init.
func (h *caStartHierarchy) newCA(t *testing.T) *caStartStoreCA {
	t.Helper()
	inner, err := xkmsca.NewHierarchicalCA(h.params)
	require.NoError(t, err)
	return &caStartStoreCA{TrustedCA: inner}
}

// TestInitializeCA_RootPresentIntermediateMissingRefused: the root
// certificate and key are present and the intermediate certificate is not.
// Start-up refuses, names the intermediate, and leaves the root certificate
// as it was.
func TestInitializeCA_RootPresentIntermediateMissingRefused(t *testing.T) {
	ctx := context.Background()
	h := newCAStartHierarchy(t)

	first := h.newCA(t)
	created, err := loadOrCreateCA(ctx, first, h.store)
	require.NoError(t, err)
	require.True(t, created, "an empty store gets a new CA")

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
			keys := st.keys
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
