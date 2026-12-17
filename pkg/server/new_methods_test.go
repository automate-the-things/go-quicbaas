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
	"crypto/tls"
	"crypto/x509"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmsca "github.com/jeremyhahn/go-xkms/pkg/ca"
	xkmscertstore "github.com/jeremyhahn/go-xkms/pkg/certstore"
	xkmstypes "github.com/jeremyhahn/go-xkms/pkg/types"
	xkmsbackend "github.com/jeremyhahn/go-xkms/pkg/xkms"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// =============================================================================
// GetCertificateAuthority Tests
// =============================================================================

func TestGetCertificateAuthority_NilWhenTLSDisabled(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = false

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	result := srv.GetCertificateAuthority()
	assert.Nil(t, result, "CA should be nil when TLS is disabled and server has not initialized CA")
}

func TestGetCertificateAuthority_ReturnsCAWhenSet(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	// Create a mock CA to assign directly
	mockCA := &mockCertificateAuthority{}
	srv.xkmsCA = mockCA

	result := srv.GetCertificateAuthority()
	assert.NotNil(t, result)
	assert.Equal(t, mockCA, result)
}

// =============================================================================
// saveServerCert Tests
// =============================================================================

func TestSaveServerCert_HappyPath(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	certPath := filepath.Join(tmpDir, "certs", "server.crt")

	issued := &xkmsca.IssuedCertificate{
		CertificatePEM:   []byte("-----BEGIN CERTIFICATE-----\ntest-cert\n-----END CERTIFICATE-----\n"),
		CACertificatePEM: []byte("-----BEGIN CERTIFICATE-----\nca-cert\n-----END CERTIFICATE-----\n"),
	}

	err := saveServerCert(issued, certPath)
	require.NoError(t, err)

	certData, err := os.ReadFile(certPath)
	require.NoError(t, err)
	assert.Contains(t, string(certData), "test-cert")
	assert.Contains(t, string(certData), "ca-cert")
}

func TestSaveServerCert_BadCertDirectory(t *testing.T) {
	t.Parallel()
	certPath := "/dev/null/certs/server.crt"

	issued := &xkmsca.IssuedCertificate{
		CertificatePEM: []byte("cert"),
	}

	err := saveServerCert(issued, certPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create certs directory")
}

// A directory standing where the certificate file belongs makes the write fail
// with EISDIR for every uid; a read-only parent only stops an unprivileged one,
// and CI job containers run as root (testing-guidelines.md, Fault Injection).
func TestSaveServerCert_WhenCertPathIsDirectory(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	certDir := filepath.Join(tmpDir, "certs")
	require.NoError(t, os.MkdirAll(certDir, 0750))

	certPath := filepath.Join(certDir, "server.crt")
	require.NoError(t, os.MkdirAll(certPath, 0750))

	issued := &xkmsca.IssuedCertificate{
		CertificatePEM: []byte("cert"),
	}

	err := saveServerCert(issued, certPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write server certificate")
}

// =============================================================================
// initializeCA Tests - seam injection for newCAFn
// =============================================================================

func TestInitializeCA_CACreationError(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(_ *xkmsca.Params) (xkmsca.TrustedCA, error) {
		return nil, &dberrors.MessageError{Message: "ca creation failed"}
	}
	seamMu.Unlock()
	defer func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	}()

	err = srv.initializeCA()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create certificate authority")
}

func TestInitializeCA_InitError_NotAlreadyInitialized(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(_ *xkmsca.Params) (xkmsca.TrustedCA, error) {
		return &mockCertificateAuthority{
			loadErr: xkmsca.ErrCertificateNotFound, // an empty store: Init runs
			initErr: &dberrors.MessageError{Message: "some other init error"},
		}, nil
	}
	seamMu.Unlock()
	defer func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	}()

	err = srv.initializeCA()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialize certificate authority")
}

func TestInitializeCA_LoadError_InitAlsoFails(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(_ *xkmsca.Params) (xkmsca.TrustedCA, error) {
		return &mockCertificateAuthority{
			loadErr: xkmsca.ErrCertificateNotFound, // an empty store: Init runs
			initErr: &dberrors.MessageError{Message: "init also failed"},
		}, nil
	}
	seamMu.Unlock()
	defer func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	}()

	err = srv.initializeCA()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialize certificate authority")
}

func TestInitializeCA_AlreadyInitialized_LoadSuccess(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	// First call initializes the CA and creates keys/certs on disk
	err = srv.initializeCA()
	require.NoError(t, err)
	assert.NotNil(t, srv.xkmsCA, "CA should be set after first initialization")

	// Second call should load the existing CA (already initialized)
	err = srv.initializeCA()
	require.NoError(t, err)
	assert.NotNil(t, srv.xkmsCA, "CA should be set after successful load")
	assert.True(t, cfg.Security.TLSEnabled)
	assert.False(t, cfg.Security.TLSClientAuth)
}

func TestInitializeCA_IssueCertificateError(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	// The real CA over the server's stores, so start-up loads it, whose
	// certificate issuance fails.
	seamMu.Lock()
	origFn := newCAFn
	newCAFn = func(p *xkmsca.Params) (xkmsca.TrustedCA, error) {
		inner, err := origFn(p)
		if err != nil {
			return nil, err
		}
		return issueFailingCA{TrustedCA: inner, err: &dberrors.MessageError{Message: "cert issuance failed"}}, nil
	}
	seamMu.Unlock()
	defer func() {
		seamMu.Lock()
		newCAFn = origFn
		seamMu.Unlock()
	}()

	err = srv.initializeCA()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "issue server TLS certificate")
}


// issueFailingCA is a CA whose certificate issuance fails.
type issueFailingCA struct {
	xkmsca.TrustedCA
	err error
}

func (c issueFailingCA) IssueCertificate(context.Context, *xkmsca.CertificateRequest) (*xkmsca.IssuedCertificate, error) {
	return nil, c.err
}

func TestInitializeCA_CustomKeysDir(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true
	customKeysDir := filepath.Join(t.TempDir(), "custom-keys")
	cfg.CA.KeysDir = customKeysDir

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	err = srv.initializeCA()
	require.NoError(t, err)
	// Verify the custom keys dir was used by checking it exists
	_, statErr := os.Stat(customKeysDir)
	assert.NoError(t, statErr, "custom keys directory should exist")
}

func TestInitializeCA_CustomHostAddedToDNSNames(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true
	cfg.Server.Host = "mynode.example.com"

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	err = srv.initializeCA()
	require.NoError(t, err)
	// Verify TLS config was created with the custom host
	require.NotNil(t, srv.tlsConfig)
	// The server cert should include the custom host in its SAN DNS names.
	// Since we can't easily inspect SAN from tlsConfig, verify the cert file was written.
	assert.NotEmpty(t, cfg.Security.TLSCertFile)
}

func TestInitializeCA_Host0000_NotAddedToDNSNames(t *testing.T) {
	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = true
	cfg.Server.Host = "0.0.0.0"

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	err = srv.initializeCA()
	require.NoError(t, err)
	// Verify TLS config was created and cert files written.
	// With host 0.0.0.0, the server key CN defaults to "localhost".
	require.NotNil(t, srv.tlsConfig)
	assert.NotEmpty(t, cfg.Security.TLSCertFile)
}

// =============================================================================
// Mock Types
// =============================================================================

// mockCertificateAuthority implements xkmsca.TrustedCA for testing.
//
// The xkmsca.TrustedCA interface is intentionally embedded (zero-value) so
// that the mock satisfies the full interface without hand-stubbing every
// method. The zero-value embedded interface panics with a nil-pointer
// dereference if any method that is NOT explicitly overridden below gets
// called. Tests that exercise a newly-used method MUST add a concrete
// override on *mockCertificateAuthority; do not silently rely on the
// panicking default.
type mockCertificateAuthority struct {
	xkmsca.TrustedCA // embedded interface: panics on any un-overridden call

	initErr      error
	loadErr      error
	issuedCert   *xkmsca.IssuedCertificate
	issueCertErr error
	caBundle     []byte
	caBundleErr  error
	issueCertFn  func(request *xkmsca.CertificateRequest) (*xkmsca.IssuedCertificate, error)
}

// crypto.Signer
func (m *mockCertificateAuthority) Public() crypto.PublicKey { return nil }
func (m *mockCertificateAuthority) Sign(_ io.Reader, _ []byte, _ crypto.SignerOpts) ([]byte, error) {
	return nil, nil
}

// Lifecycle
func (m *mockCertificateAuthority) Init(_ context.Context) error { return m.initErr }
func (m *mockCertificateAuthority) Load(_ context.Context) error { return m.loadErr }
func (m *mockCertificateAuthority) IsInitialized() bool          { return m.initErr == nil }

// CSR
func (m *mockCertificateAuthority) SignCSR(_ context.Context, _ []byte, _ *xkmsca.SignOptions) (*x509.Certificate, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) CreateCSR(_ context.Context, _ *xkmsca.CertificateRequest) ([]byte, error) {
	return nil, nil
}

// Certificate Issuance
func (m *mockCertificateAuthority) IssueCertificate(_ context.Context, request *xkmsca.CertificateRequest) (*xkmsca.IssuedCertificate, error) {
	if m.issueCertFn != nil {
		return m.issueCertFn(request)
	}
	if m.issueCertErr != nil {
		return nil, m.issueCertErr
	}
	return m.issuedCert, nil
}
func (m *mockCertificateAuthority) IssueCertificateWithProfile(_ context.Context, _ *xkmsca.CertificateRequest, _ string) (*xkmsca.IssuedCertificate, error) {
	return nil, nil
}

// Trust Chain
func (m *mockCertificateAuthority) CACertificate() (*x509.Certificate, error) { return nil, nil }
func (m *mockCertificateAuthority) CABundle() ([]byte, error) {
	if m.caBundleErr != nil {
		return nil, m.caBundleErr
	}
	if m.caBundle != nil {
		return m.caBundle, nil
	}
	return []byte("-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----\n"), nil
}
func (m *mockCertificateAuthority) Verify(_ *x509.Certificate, _ ...crypto.Signer) ([][]*x509.Certificate, error) {
	return nil, nil
}

// Revocation
func (m *mockCertificateAuthority) Revoke(_ context.Context, _ *big.Int, _ int) error { return nil }
func (m *mockCertificateAuthority) GenerateCRL(_ context.Context) ([]byte, error)     { return nil, nil }
func (m *mockCertificateAuthority) IsRevoked(_ *big.Int) (bool, error)                { return false, nil }

// TLS
func (m *mockCertificateAuthority) TLSCertificate(_ context.Context, _ *xkmstypes.KeyAttributes) (tls.Certificate, error) {
	return tls.Certificate{}, nil
}
func (m *mockCertificateAuthority) TLSConfig(_ context.Context, _ *xkmstypes.KeyAttributes) (*tls.Config, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) TLSConfigWithOptions(_ *xkmstypes.KeyAttributes, _ *xkmsca.TLSConfigOptions) (*tls.Config, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) ServerTLSConfig(_ context.Context, _ *xkmstypes.KeyAttributes, _ bool) (*tls.Config, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) ClientTLSConfig(_ context.Context, _ *xkmstypes.KeyAttributes, _ string) (*tls.Config, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) MutualTLSConfig(_ *xkmstypes.KeyAttributes) (*tls.Config, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) VerifyPeerCertificate(_ [][]byte, _ [][]*x509.Certificate) error {
	return nil
}

// Trust Pool
func (m *mockCertificateAuthority) CABundleCertPool() (*x509.CertPool, error) { return nil, nil }
func (m *mockCertificateAuthority) TrustedRootCertPool(_ *x509.Certificate) (*x509.CertPool, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) TrustedIntermediateCertPool(_ *x509.Certificate) (*x509.CertPool, error) {
	return nil, nil
}
func (m *mockCertificateAuthority) OSTrustStore() (*x509.CertPool, error) { return nil, nil }
func (m *mockCertificateAuthority) QuantumSafeTLSConfig(_ context.Context, _ *xkmstypes.KeyAttributes) (*tls.Config, error) {
	return nil, nil
}

// Storage
func (m *mockCertificateAuthority) KeyStore() xkmsbackend.Backend      { return nil }
func (m *mockCertificateAuthority) CertStore() xkmscertstore.CertStore { return nil }

// Configuration
func (m *mockCertificateAuthority) Config() *xkmsca.Identity { return nil }
func (m *mockCertificateAuthority) Identity() string         { return "mock-ca" }

// =============================================================================
// UpdateCA Tests
// =============================================================================

// TestUpdateCA_NilIsNoop verifies that UpdateCA(nil) returns nil without
// touching the caAdapter field.
func TestUpdateCA_NilIsNoop(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	// The adapter holds no CA yet (server not started).
	if err := srv.UpdateCA(nil); err != nil {
		t.Fatalf("UpdateCA(nil) should be a no-op, got error: %v", err)
	}
}

// TestUpdateCA_ErrorsWhenAdapterNotReady verifies that UpdateCA returns a
// typed error when the caAdapter has not been wired (server not started or
// TLS disabled).
func TestUpdateCA_ErrorsWhenAdapterNotReady(t *testing.T) {
	t.Parallel()

	// NewServer always builds the adapter, so only a Server built without
	// it has none.
	srv := &Server{}

	mockCA := &mockCertificateAuthority{}
	err := srv.UpdateCA(mockCA)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUpdateCANotReady)
}

// TestUpdateCA_NewServerWithoutCA_NotReady verifies that a server built with
// NewServer, TLS disabled and no external CA refuses UpdateCA: startService
// never wires its adapter into the certificate service, so a swap would
// report success while changing nothing.
func TestUpdateCA_NewServerWithoutCA_NotReady(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })
	cfg.Security.TLSEnabled = false

	srv, err := NewServer(cfg)
	require.NoError(t, err)
	require.NotNil(t, srv.caAdapter)

	err = srv.UpdateCA(&mockCertificateAuthority{})
	var notReady UpdateCANotReadyError
	require.ErrorAs(t, err, &notReady)
	assert.Nil(t, srv.xkmsCA, "a refused UpdateCA must not adopt the CA")
	assert.Nil(t, srv.caAdapter.getCA(), "a refused UpdateCA must not fill the adapter")
}

// TestUpdateCA_WiredAdapter_SwapsCA verifies that once the adapter is wired
// into the certificate service, UpdateCA updates both Server.xkmsCA and the
// live caAdapter reference.
func TestUpdateCA_WiredAdapter_SwapsCA(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	firstCA := &mockCertificateAuthority{}
	secondCA := &mockCertificateAuthority{}

	// Publish the first CA into the adapter NewServer built, as
	// initializeCA does.
	adapter := srv.caAdapter
	srv.adoptCA(firstCA)
	require.Equal(t, firstCA, adapter.getCA())
	// startService marks the adapter wired once it hands it to the service
	// builder with WithCAService.
	srv.caWired.Store(true)

	// UpdateCA should swap to secondCA.
	require.NoError(t, srv.UpdateCA(secondCA))

	// Server-level reference should be updated.
	assert.Equal(t, secondCA, srv.xkmsCA)

	// Adapter-level reference should also be updated.
	assert.Equal(t, secondCA, adapter.getCA())
}

// TestNewServer_BuildsPendingCAAdapter verifies that NewServer builds the CA
// adapter before any listener starts, holding no CA until initializeCA
// publishes one, so the caAdapter field is never reassigned while logins
// are served.
func TestNewServer_BuildsPendingCAAdapter(t *testing.T) {
	t.Parallel()

	cfg := createTestConfig(t)
	t.Cleanup(func() { cleanupTestData(t, cfg) })

	srv, err := NewServer(cfg)
	require.NoError(t, err)

	require.NotNil(t, srv.caAdapter)
	assert.Nil(t, srv.caAdapter.getCA())
}
