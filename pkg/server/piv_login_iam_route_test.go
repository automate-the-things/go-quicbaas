//go:build !integration && rest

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

// This server's own PIV login is a REST route, so the tests that drive it
// build with the rest tag.

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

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

// postIAMPIVLogin sends the login to this server's own PIV login route, on
// iamPIVLoginHost.
func postIAMPIVLogin(router http.Handler, cert *x509.Certificate) *httptest.ResponseRecorder {
	req := newPIVLoginRequest(iamPIVLoginPath, cert)
	req.TLS.ServerName = iamPIVLoginHost
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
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
