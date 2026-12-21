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
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	xkmslib "github.com/jeremyhahn/go-xkms/pkg/xkms"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// xkmsPIVLoginPath is the xkms module's own certificate login route. It
// reads the tenant only from a certificate that names one (first subject OU
// and SPIFFE trust domain agreeing), and checks the account's policy for piv.
const xkmsPIVLoginPath = "/api/v1/auth/login/piv"

// iamPIVLoginPath is this server's own PIV login, the one the integration
// helpers log PIV certificates in through. It places the tenant by SPIFFE
// SAN, then by home-realm discovery.
const iamPIVLoginPath = "/api/v1/iam/login/piv"

// newIntegrationLikeNode boots a fresh embedded node with the integration
// cluster's IAM settings (test/integration/docker-compose.integration.yml):
// a bootstrap admin PIV certificate, PIV login enabled and unattested login
// allowed. It then runs IAM initialization, and so first boot, exactly as the
// daemon does, and returns the server and the bound certificate.
func newIntegrationLikeNode(t *testing.T, configure ...func(*Server)) (*Server, service.IAMComponents, *x509.Certificate) {
	t.Helper()
	setupOIDCTestXKMS(t)
	srv := newFreshInstallNode(t)
	srv.xkmsCA = newFakeTrustedCA(t)
	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	srv.config.IAM.PIVLogin.Enabled = true
	srv.config.IAM.PIVLogin.AllowUnattested = true
	certPath, _ := writeBootstrapPIVCert(t)
	srv.config.Auth.BootstrapAdminPIVCertPath = certPath
	for _, fn := range configure {
		fn(srv)
	}
	wireCAAdapter(t, srv)

	components, err := srv.initializeIAMComponents()
	require.NoError(t, err, "first boot")

	certPEM, err := os.ReadFile(certPath)
	require.NoError(t, err)
	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	return srv, components, cert
}

// xkmsPIVLoginRouter mounts the xkms module the way unifiedModuleServerOptions
// composes it: the server's own PIV login options and node client, wrapped in
// the composer's route exclusions.
func xkmsPIVLoginRouter(t *testing.T, srv *Server) http.Handler {
	t.Helper()
	hosted, err := srv.hostXKMSModule(newXKMSPIVLoginModule(t, srv))
	require.NoError(t, err)
	return moduleRouter(hosted)
}

// newXKMSPIVLoginModule builds the go-xkms service module with the PIV login
// options srv derives from its configuration, as the qrdb node builds it.
func newXKMSPIVLoginModule(t *testing.T, srv *Server) qrdbsdkserver.ServiceModule {
	t.Helper()
	module, err := xkmssdk.NewServiceModule(
		func() *xkmslib.XKMSService {
			svc, getErr := xkmssdk.Get()
			if getErr != nil {
				return nil
			}
			return svc
		},
		xkmssdk.WithServiceModuleQRDBClient(srv.GetQRDBNodeClient),
		xkmssdk.WithServiceModuleSession(&xkmssdk.ServiceModuleSessionOptions{}),
		xkmssdk.WithServiceModulePIVLogin(srv.pivLoginModuleOptions()),
	)
	require.NoError(t, err)
	return module
}

// moduleRouter mounts every HTTP route module registers, guarded and public,
// on a bare router.
func moduleRouter(module qrdbsdkserver.ServiceModule) http.Handler {
	router := chi.NewRouter()
	module.RegisterHTTP(qrdbsdkserver.NewModuleHTTPRegistrar(router,
		func(method, pattern string, _ qrdbsdk.Permission, h http.HandlerFunc) {
			router.MethodFunc(method, pattern, h)
		},
		func(method, pattern string, h http.HandlerFunc) {
			router.MethodFunc(method, pattern, h)
		},
		func(method, pattern string, h http.HandlerFunc) {
			router.MethodFunc(method, pattern, h)
		},
	))
	return router
}

// pivLoginFacade is the part of the QuicBaaS facade this server's PIV login
// reads: the identity store and the OIDC provider IAM initialization built.
type pivLoginFacade struct {
	service.QuicBaaS
	components service.IAMComponents
}

func (f *pivLoginFacade) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return f.components.GetIdentityStore(), nil
}

func (f *pivLoginFacade) GetOIDCProvider(context.Context) (*iam.OIDCProvider, error) {
	return f.components.GetOIDCProvider(), nil
}

// iamPIVLoginHost is the host the IAM PIV login tests reach the node on. The
// router registers it in home-realm discovery for the system tenant, so a
// certificate that names no tenant is placed there.
const iamPIVLoginHost = "piv-login.example.test"

// iamPIVLoginRouter is the REST server srv builds over components, which
// serves this server's own PIV login at iamPIVLoginPath, with
// iamPIVLoginHost routed to the system tenant by home-realm discovery.
func iamPIVLoginRouter(t *testing.T, srv *Server, components service.IAMComponents) http.Handler {
	t.Helper()
	directory := srv.buildHomeRealmDirectory()
	require.NotNil(t, directory, "home-realm discovery needs the node's shared store")
	require.NoError(t, directory.RegisterHost(context.Background(), qrdbsdk.SystemTenantID, iamPIVLoginHost))
	previous := srv.quicBaaSService
	srv.quicBaaSService = &pivLoginFacade{components: components}
	t.Cleanup(func() { srv.quicBaaSService = previous })
	restServer, err := srv.buildRESTServer()
	require.NoError(t, err)
	// The test node has no data-plane barrier to report unsealed, so the
	// sealed-window gate would refuse the login; the login is the subject
	// here, and the gate has its own tests.
	restServer.SetSealedWindowGate(nil, nil, nil)
	return restServer.GetRouter()
}

// postXKMSPIVLogin sends the login with cert as the TLS-verified peer
// certificate, as the unified server's listener presents it.
func postXKMSPIVLogin(router http.Handler, cert *x509.Certificate) *httptest.ResponseRecorder {
	return postPIVLogin(router, xkmsPIVLoginPath, cert)
}

// postIAMPIVLogin sends the login to this server's own PIV login route, on
// iamPIVLoginHost.
func postIAMPIVLogin(router http.Handler, cert *x509.Certificate) *httptest.ResponseRecorder {
	req := newPIVLoginRequest(iamPIVLoginPath, cert)
	req.TLS.ServerName = iamPIVLoginHost
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// postPIVLogin sends a PIV login to path with cert as the TLS-verified peer
// certificate.
func postPIVLogin(router http.Handler, path string, cert *x509.Certificate) *httptest.ResponseRecorder {
	req := newPIVLoginRequest(path, cert)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// newPIVLoginRequest is a PIV login POST to path with cert as the
// TLS-verified peer certificate.
func newPIVLoginRequest(path string, cert *x509.Certificate) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.TLS = &tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	}
	return req
}

// TestFirstBoot_BootstrapAdminPIVCertLogsInThroughIAMPIVLogin is
// go-quicbaas#1727. The integration cluster's system admin logs in with the
// PIV certificate first boot bound, through this server's PIV login, which
// places the tenant by home-realm discovery. The certificate names no tenant,
// so the xkms module's PIV login refuses it.
func TestFirstBoot_BootstrapAdminPIVCertLogsInThroughIAMPIVLogin(t *testing.T) {
	srv, components, cert := newIntegrationLikeNode(t)

	rec := postIAMPIVLogin(iamPIVLoginRouter(t, srv, components), cert)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "access_token")

	rec = postXKMSPIVLogin(xkmsPIVLoginRouter(t, srv), cert)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

// TestFirstBoot_UnboundCertIsRefusedByXKMSPIVLogin is the refusal beside it:
// a certificate first boot did not bind must not log in.
func TestFirstBoot_UnboundCertIsRefusedByXKMSPIVLogin(t *testing.T) {
	srv, _, _ := newIntegrationLikeNode(t)
	otherPath, _ := writeBootstrapPIVCert(t)
	otherPEM, err := os.ReadFile(otherPath)
	require.NoError(t, err)
	block, _ := pem.Decode(otherPEM)
	require.NotNil(t, block)
	other, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	rec := postXKMSPIVLogin(xkmsPIVLoginRouter(t, srv), other)

	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}
