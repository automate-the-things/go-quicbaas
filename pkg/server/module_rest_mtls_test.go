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

//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

const moduleMTLSTenant = "acme"

// moduleMTLSCert is a self-signed client certificate that names its tenant in
// a SPIFFE address of the test trust domain.
func moduleMTLSCert(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	spiffe, err := url.Parse("spiffe://" + testTrustDomain + "/tenant/" + moduleMTLSTenant + "/svc/agent")
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "agent"},
		URIs:         []*url.URL{spiffe},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// moduleTokenMTLS asks the token route of h for a token with cert.
func moduleTokenMTLS(h *restapi.IAMHandler, cert *x509.Certificate, clientID string) *httptest.ResponseRecorder {
	form := url.Values{"grant_type": {iam.GrantTypeClientCredentials}, "client_id": {clientID}}
	req := httptest.NewRequest(http.MethodPost, "/oauth2/token-mtls", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
	w := httptest.NewRecorder()
	h.TokenMTLS(w, req)
	return w
}

// TestModuleRESTServer_WiresCertificateAuthenticators: with the REST listener
// off, the module's REST server is the one that serves the token route, and
// it authenticates certificate clients as the listener's does. A client whose
// registered set holds its certificate passes client authentication. A client registered with
// a jwks_uri reaches the self-signed authenticator through the guarded
// transport, which refuses the loopback address of the test's key set server:
// the set is never read and the client is refused.
func TestModuleRESTServer_WiresCertificateAuthenticators(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Server.REST.Enabled = false
	require.NoError(t, srv.initialize())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	require.Nil(t, srv.getRESTServer(), "test precondition: the REST listener is off")

	module := srv.ModuleRESTServer()
	require.NotNil(t, module, "the module's REST server is built")
	h, ok := module.IAMHandler().(*restapi.IAMHandler)
	require.True(t, ok)

	ctx := context.Background()
	require.NotNil(t, srv.iamComponents)
	_, err := srv.iamComponents.GetTenantManager().CreateTenant(ctx, iam.CreateTenantOptions{ID: moduleMTLSTenant, Name: "Acme"})
	require.NoError(t, err)
	apps := srv.iamComponents.GetAppManager()

	cert := moduleMTLSCert(t)
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: cert.PublicKey, Certificates: []*x509.Certificate{cert}}}})
	require.NoError(t, err)

	inline, err := apps.RegisterApp(ctx, moduleMTLSTenant, iam.RegisterAppOptions{
		Name:                    "inline",
		GrantTypes:              []string{iam.GrantTypeClientCredentials},
		TokenEndpointAuthMethod: iam.AuthMethodSelfSignedTLSClientAuth,
		JWKS:                    string(set),
	})
	require.NoError(t, err)
	// This server has no CA, so it builds no OIDC provider and issues no
	// token: the answer after a passed client authentication says so. A
	// handler without the authenticators answers 401 here instead.
	w := moduleTokenMTLS(h, cert, inline.ClientID)
	require.NotEqual(t, http.StatusUnauthorized, w.Code, "the registered certificate authenticates: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "client authentication failed")
	assert.Contains(t, w.Body.String(), "OIDC provider not initialized")

	var reads atomic.Int32
	keySets := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		_, _ = w.Write(set)
	}))
	t.Cleanup(keySets.Close)
	byAddress, err := apps.RegisterApp(ctx, moduleMTLSTenant, iam.RegisterAppOptions{
		Name:                    "by-address",
		GrantTypes:              []string{iam.GrantTypeClientCredentials},
		TokenEndpointAuthMethod: iam.AuthMethodSelfSignedTLSClientAuth,
		JWKSURI:                 keySets.URL,
	})
	require.NoError(t, err)
	w = moduleTokenMTLS(h, cert, byAddress.ClientID)
	assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "access_token")
	assert.Zero(t, reads.Load(), "the guarded transport never reads a loopback address")
}
