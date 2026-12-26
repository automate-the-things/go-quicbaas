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
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// newOperatorTLSIntegrationNode boots a node in the integration cluster's TLS
// posture: an operator-supplied server cert and CA (QUICBAAS_SECURITY_TLS_*),
// optional mTLS, the platform xkms CA the node generates for itself, and the
// IAM settings of newIntegrationLikeNode. It returns the server, its IAM
// components and the operator cert, which clients pin as their root. Each
// configure function runs before the CA and TLS are initialized.
func newOperatorTLSIntegrationNode(t *testing.T, configure ...func(*Server)) (*Server, service.IAMComponents, *x509.Certificate) {
	t.Helper()
	setupOIDCTestXKMS(t)
	srv := withTempServer(t)
	certFile, keyFile := writeOperatorPair(t, t.TempDir())
	srv.config.Security.TLSEnabled = true
	srv.config.Security.TLSClientAuth = false
	srv.config.Security.TLSCertFile = certFile
	srv.config.Security.TLSKeyFile = keyFile
	srv.config.Security.TLSCAFile = certFile
	srv.config.CA.KeysDir = filepath.Join(t.TempDir(), "ca-keys")
	// The production posture: authorization enforced, and the node itself
	// serving REST on a loopback listener, so a login reaches the handler the
	// node composes (unifiedModuleServerOptions), behind its own guard and
	// route exclusions.
	srv.config.Security.RequireAuthz = true
	srv.config.Server.Embedded = false
	srv.config.Server.Host = "127.0.0.1"
	srv.config.Server.REST.Enabled = true
	srv.config.Server.REST.BindAddress = "127.0.0.1"
	srv.config.Server.REST.Port = getFreePort(t)
	// The IAM settings are configuration, loaded before the node composes its
	// modules, as the daemon loads them.
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	srv.config.IAM.PIVLogin.Enabled = true
	srv.config.IAM.PIVLogin.AllowUnattested = true
	adminCertPath, _ := writeBootstrapPIVCert(t)
	srv.config.Auth.BootstrapAdminPIVCertPath = adminCertPath
	for _, fn := range configure {
		fn(srv)
	}
	require.NoError(t, srv.initializeCA(), "initializeCA")
	wireCAAdapter(t, srv)

	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	// startService publishes the persistent data-plane barrier once the
	// listeners are up; until then the node's sealed-window gate answers every
	// route "barrier sealed". This fixture does not run startService, so it
	// publishes the same barrier through publishDataPlaneBarrier. A fresh
	// barrier is uninitialized and gates nothing. The fixture holds the seal
	// store open in srv.dataPlaneBarrierCloser; a test that calls
	// startService, which opens the same store again, closes it first.
	_, barrier, _, closer, err := buildDataPlaneBarrierService(srv.config, nil)
	require.NoError(t, err, "build the data-plane barrier")
	require.NotNil(t, barrier)
	srv.dataPlaneBarrierCloser = closer
	t.Cleanup(func() {
		if srv.dataPlaneBarrierCloser != nil {
			assert.NoError(t, srv.dataPlaneBarrierCloser.Close(), "closing the data-plane barrier")
			srv.dataPlaneBarrierCloser = nil
		}
	})
	srv.publishDataPlaneBarrier(barrier)
	require.False(t, srv.SealedWindowProbe().IsSealed(), "a fresh, uninitialized published barrier leaves the gate open")

	components, err := srv.initializeIAMComponents()
	require.NoError(t, err, "first boot")
	// Production attaches IAM in startService before the REST listener serves
	// logins: the components on the server, the OIDC provider on the facade.
	srv.iamComponents = components
	srv.iamReady.Store(true)
	srv.quicBaaSService = &grpcOIDCGetterService{provider: components.GetOIDCProvider()}

	// The node composes its authorization gate before it serves. The probe is
	// the xkms module's key listing, a permission route every build of the
	// node serves: anonymous, it is refused; with the bearer a provisioned
	// tenant admin's certificate login mints on this node, it is served, so
	// the refusal is the gate's and not a route the node lacks.
	root := diskLeaf(t, certFile)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    roots,
			ServerName: "localhost",
			MinVersion: tls.VersionTLS13,
		}},
	}
	t.Cleanup(client.CloseIdleConnections)
	addr := srv.RESTAddr()
	require.NotNil(t, addr, "the node serves REST")
	base := "https://" + addr.String()
	status, body := keyListingStatus(t, client, base, "")
	require.Equal(t, http.StatusUnauthorized, status, "the node enforces authorization: %s", body)

	probeCert := provisionCertModeTenant(t, components, "authz-probe")
	status, body = postPIVLoginOverTLS(t, srv, root, probeCert)
	require.Equal(t, http.StatusOK, status, "the probe tenant's admin logs in: %s", body)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &login), body)
	require.NotEmpty(t, login.AccessToken, body)
	status, body = keyListingStatus(t, client, base, login.AccessToken)
	require.Equal(t, http.StatusOK, status, "the node serves the probe route to an authorized caller: %s", body)

	return srv, components, root
}

// keyListingStatus sends GET /api/v1/keys?backend=software, the xkms
// module's listing of the node's software keys, to
// the node at base with bearer as its Authorization (none when empty) and
// returns the status and the body.
func keyListingStatus(t *testing.T, client *http.Client, base, bearer string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+"/api/v1/keys?backend=software", nil)
	require.NoError(t, err)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

// provisionCertModeTenant provisions a tenant the way the integration helper
// ProvisionTenant does: the admin's CSR is signed by the node and the
// returned certificate is the admin's login credential.
func provisionCertModeTenant(t *testing.T, components service.IAMComponents, tenantID string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "admin"},
	}, key)
	require.NoError(t, err)

	resp, err := components.GetTenantProvisioner().Provision(context.Background(), &service.IAMProvisionTenantRequest{
		IsolationType: qrdbsdk.TenantIsolationPrefix,
		TenantID:      tenantID,
		AdminCSRPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})),
	})
	require.NoError(t, err, "provision")

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	pair, err := tls.X509KeyPair([]byte(resp.AdminCertPEM),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	require.NoError(t, err)
	return pair
}

// postPIVLoginOverTLS logs in with clientCert over a real handshake against
// the REST listener the node serves, as the integration helpers do against the
// cluster.
func postPIVLoginOverTLS(t *testing.T, srv *Server, root *x509.Certificate, clientCert tls.Certificate) (int, string) {
	t.Helper()
	addr := srv.RESTAddr()
	require.NotNil(t, addr, "the node serves REST")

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

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://"+addr.String()+xkmsPIVLoginPath, nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// assertCertNamesTenant checks that the tenant admin's certificate names its
// tenant, the identity the node has to place the login in: qrdb's
// TenantFromClientCert contract asks a host that resolves a certificate's
// user on a public route to bind it. The request goes to the node unchanged;
// no test middleware binds the tenant for it.
func assertCertNamesTenant(t *testing.T, clientCert tls.Certificate, tenantID string) {
	t.Helper()
	leaf, err := x509.ParseCertificate(clientCert.Certificate[0])
	require.NoError(t, err)
	id, err := qrdbsdk.TenantFromCert(leaf, testTrustDomain)
	if assert.NoError(t, err, "the admin certificate names its tenant") {
		assert.Equal(t, tenantID, id)
	}
}

// TestOperatorTLS_ProvisionedTenantAdminCertReachesLogin is the second half of
// go-quicbaas#1727. With an operator server cert, the listener's ClientCAs held
// only the operator CA, so a client holding a certificate the platform CA
// signed (every cert-mode tenant admin) was never asked for it: Go's client
// sends a certificate only when its issuer is among the acceptable CAs, and the
// PIV login answered "client certificate required".
func TestOperatorTLS_ProvisionedTenantAdminCertReachesLogin(t *testing.T) {
	srv, components, root := newOperatorTLSIntegrationNode(t)
	adminCert := provisionCertModeTenant(t, components, "acme")

	_, body := postPIVLoginOverTLS(t, srv, root, adminCert)

	assert.NotContains(t, body, "client certificate required")
}

// TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS proves the rest of the
// login the provisioner owns: the certificate names the tenant, the admin's
// certificate resolves to the admin and its method policy permits mtls.
func TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS(t *testing.T) {
	srv, components, root := newOperatorTLSIntegrationNode(t)
	adminCert := provisionCertModeTenant(t, components, "acme")

	assertCertNamesTenant(t, adminCert, "acme")

	status, body := postPIVLoginOverTLS(t, srv, root, adminCert)

	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, "access_token")
}

// TestOperatorTLS_UnknownCACertIsNotAccepted is the refusal beside it: a
// certificate from a CA the node does not trust still never reaches the login.
func TestOperatorTLS_UnknownCACertIsNotAccepted(t *testing.T) {
	srv, _, root := newOperatorTLSIntegrationNode(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	certPEM := mustIssueSelfSignedCert(t, key, "stranger", now.Add(-time.Hour), now.Add(time.Hour))
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	stranger, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	require.NoError(t, err)

	status, body := postPIVLoginOverTLS(t, srv, root, stranger)

	assert.Equal(t, http.StatusUnauthorized, status, body)
	assert.Contains(t, body, "client certificate required")
}

// TestInitializeCA_OperatorCert_ClientCAsTrustOperatorAndPlatform pins the
// invariant lifecycle_client_ca_test.go states for the internal-CA path on the
// operator-cert path too: in optional mTLS the listener trusts both the
// operator's CA and the platform CA, and solicits but does not require a cert.
func TestInitializeCA_OperatorCert_ClientCAsTrustOperatorAndPlatform(t *testing.T) {
	srv, _, root := newOperatorTLSIntegrationNode(t)

	bundle, err := srv.xkmsCA.CABundle()
	require.NoError(t, err)
	block, _ := pem.Decode(bundle)
	require.NotNil(t, block, "the platform CA bundle holds a certificate")
	platformCA, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	_, err = platformCA.Verify(x509.VerifyOptions{Roots: srv.tlsConfig.ClientCAs})
	require.NoError(t, err, "the platform CA must be trusted for client certs")

	_, err = root.Verify(x509.VerifyOptions{Roots: srv.tlsConfig.ClientCAs})
	require.NoError(t, err, "the operator CA must stay trusted")
	assert.Equal(t, tls.VerifyClientCertIfGiven, srv.tlsConfig.ClientAuth)
}
