//go:build !integration

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

const (
	platformTokenLoginRoute = "/api/v1/auth/login/piv"
	platformTokenOtherRoute = "/api/v1/auth/other"
	platformTokenModuleBody = `{"access_token":"tok-test","user":"admin"}`
)

// errPlatformTokenStubAuth is the stub module's bearer refusal.
var errPlatformTokenStubAuth = errors.New("stub module refuses every bearer")

// platformTokenBareModule is a ServiceModule with none of the extensions the
// exchange needs.
type platformTokenBareModule struct{}

func (m *platformTokenBareModule) Name() string                              { return "bare" }
func (m *platformTokenBareModule) RegisterGRPC(grpc.ServiceRegistrar)        {}
func (m *platformTokenBareModule) RegisterQUIC(grpc.ServiceRegistrar)        {}
func (m *platformTokenBareModule) RegisterHTTP(*qrdbsdk.ModuleHTTPRegistrar) {}
func (m *platformTokenBareModule) RegisterMCP(*mcpserver.MCPServer)          {}
func (m *platformTokenBareModule) Start(context.Context) error               { return nil }
func (m *platformTokenBareModule) Stop(context.Context) error                { return nil }

// platformTokenStubModule answers both of its public routes with a fixed
// status and body, and carries every extension the exchange forwards.
type platformTokenStubModule struct {
	platformTokenBareModule
	status int
	body   string
}

func (m *platformTokenStubModule) RegisterHTTP(r *qrdbsdk.ModuleHTTPRegistrar) {
	answer := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Module", "stub")
		w.WriteHeader(m.status)
		_, _ = w.Write([]byte(m.body))
	}
	r.HandlePublic(http.MethodPost, platformTokenLoginRoute, answer)
	r.HandlePublic(http.MethodPost, platformTokenOtherRoute, answer)
}

func (m *platformTokenStubModule) MCPToolPermissions() map[string]qrdbsdk.Permission { return nil }
func (m *platformTokenStubModule) PublicGRPCMethods() []string                       { return nil }
func (m *platformTokenStubModule) AuthenticateHTTP(*http.Request) (*qrdbsdk.Identity, error) {
	return nil, errPlatformTokenStubAuth
}

// platformTokenRouter mounts the stub, wrapped by the exchange for srv, on a
// bare router the way the node's module router does.
func platformTokenRouter(t *testing.T, srv *Server, status int, body string) http.Handler {
	t.Helper()
	hosted, err := newXKMSLoginPlatformTokenModule(srv, &platformTokenStubModule{status: status, body: body},
		[]string{platformTokenLoginRoute}, nil)
	require.NoError(t, err)
	return moduleRouter(hosted)
}

func postPlatformTokenRoute(router http.Handler, path string, tlsState *tls.ConnectionState) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.TLS = tlsState
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestXKMSLoginPlatformToken_RefusesModuleWithoutExtensions(t *testing.T) {
	_, err := newXKMSLoginPlatformTokenModule(&Server{}, nil, nil, nil)
	var nilModule *apimodule.NilModuleError
	assert.True(t, errors.As(err, &nilModule), "nil module: got %v", err)

	_, err = newXKMSLoginPlatformTokenModule(nil, &platformTokenStubModule{}, nil, nil)
	var nilServer *xkmsLoginPlatformTokenNilServerError
	assert.True(t, errors.As(err, &nilServer), "nil server: got %v", err)

	_, err = newXKMSLoginPlatformTokenModule(&Server{}, &platformTokenBareModule{}, nil, nil)
	var missing *apimodule.ModuleExtensionMissingError
	assert.True(t, errors.As(err, &missing), "bare module: got %v", err)
}

func TestXKMSLoginPlatformToken_PassesNon200Through(t *testing.T) {
	router := platformTokenRouter(t, &Server{}, http.StatusUnauthorized, `{"error":"no"}`)

	rec := postPlatformTokenRoute(router, platformTokenLoginRoute, nil)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, `{"error":"no"}`, rec.Body.String())
	assert.Equal(t, "stub", rec.Header().Get("X-Module"))
}

func TestXKMSLoginPlatformToken_LeavesOtherRoutesUnwrapped(t *testing.T) {
	router := platformTokenRouter(t, &Server{}, http.StatusOK, platformTokenModuleBody)

	rec := postPlatformTokenRoute(router, platformTokenOtherRoute, nil)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, platformTokenModuleBody, rec.Body.String())
}

func TestXKMSLoginPlatformToken_NoPeerCertificateNoTokens(t *testing.T) {
	router := platformTokenRouter(t, &Server{}, http.StatusOK, platformTokenModuleBody)

	rec := postPlatformTokenRoute(router, platformTokenLoginRoute, nil)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.NotContains(t, rec.Body.String(), "access_token")
	assert.NotContains(t, rec.Body.String(), "tok-test")
}

func TestXKMSLoginPlatformToken_NoIAMNoTokens(t *testing.T) {
	router := platformTokenRouter(t, &Server{}, http.StatusOK, platformTokenModuleBody)
	leaf := &x509.Certificate{Raw: []byte("leaf")}

	rec := postPlatformTokenRoute(router, platformTokenLoginRoute,
		&tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}})

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), "access_token")
	assert.NotContains(t, rec.Body.String(), "tok-test")
}

// TestXKMSLoginPlatformToken_NoUserNoTokens is the fail-closed refusal with
// IAM attached: the module accepted the login, but no IAM user holds the
// presented certificate, so the exchange answers 401 and none of the
// module's tokens reach the client.
func TestXKMSLoginPlatformToken_NoUserNoTokens(t *testing.T) {
	srv, _, _ := newOperatorTLSIntegrationNode(t)
	router := platformTokenRouter(t, srv, http.StatusOK, platformTokenModuleBody)
	leaf := buildSelfSignedRoot(t, "nobody")

	rec := postPlatformTokenRoute(router, platformTokenLoginRoute,
		&tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}})

	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "access_token")
	assert.NotContains(t, rec.Body.String(), "tok-test")
}

func TestXKMSLoginPlatformToken_BearerFallbackDefersToModule(t *testing.T) {
	hosted, err := newXKMSLoginPlatformTokenModule(&Server{}, &platformTokenStubModule{}, nil, nil)
	require.NoError(t, err)
	fallback, ok := hosted.(qrdbsdk.ModuleAuthFallback)
	require.True(t, ok)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer tok-test")
	_, err = fallback.AuthenticateHTTP(req)

	assert.ErrorIs(t, err, errPlatformTokenStubAuth)
}

const (
	passkeyLoginFinishRoute = "/api/v1/webauthn/login/finish"
	passkeySDKFinishRoute   = "/api/v1/webauthn/sdk/authentication/finish"
	passkeyModuleToken      = "xkms-token-test"
	passkeyModuleRefresh    = "xkms-refresh-test"
	passkeyUsername         = "passkey-user-test"
	passkeySDKBody          = `{"success":true,"token":"xkms-token-test","username":"passkey-user-test","message":"ok"}`
	passkeyLoginBody        = `{"token":"xkms-token-test","refresh_token":"xkms-refresh-test"}`
)

// passkeyStubModule answers both go-xkms passkey login routes with a fixed
// status and body, and accepts its own token as a bearer only when identity
// is set, the way go-xkms's fallback accepts its passkey token.
type passkeyStubModule struct {
	platformTokenStubModule
	identity *qrdbsdk.Identity
}

func (m *passkeyStubModule) RegisterHTTP(r *qrdbsdk.ModuleHTTPRegistrar) {
	answer := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Module", "stub")
		w.WriteHeader(m.status)
		_, _ = w.Write([]byte(m.body))
	}
	r.HandlePublic(http.MethodPost, passkeyLoginFinishRoute, answer)
	r.HandlePublic(http.MethodPost, passkeySDKFinishRoute, answer)
}

func (m *passkeyStubModule) AuthenticateHTTP(req *http.Request) (*qrdbsdk.Identity, error) {
	if m.identity == nil || req.Header.Get("Authorization") != "Bearer "+passkeyModuleToken {
		return nil, errPlatformTokenStubAuth
	}
	return m.identity, nil
}

// passkeyUserHandle encodes id the way go-xkms's qrdb user store does: the
// qrdb user id as 8 big-endian bytes, base64url without padding.
func passkeyUserHandle(id uint64) string {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], id)
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

// passkeyModuleIdentity is the identity go-xkms's fallback returns for its
// passkey token.
func passkeyModuleIdentity(id uint64, subjectKind string) *qrdbsdk.Identity {
	metadata := map[string]string{"username": passkeyUsername}
	if subjectKind != "" {
		metadata["sub_kind"] = subjectKind
	}
	return &qrdbsdk.Identity{
		Subject:  passkeyUserHandle(id),
		TenantID: xkmsModuleWebAuthnTenantID,
		Metadata: metadata,
	}
}

// newPasskeyLoginNode builds a node with IAM and one system-tenant user.
func newPasskeyLoginNode(t *testing.T) (*Server, service.IAMComponents, *iam.User) {
	t.Helper()
	srv, components, _ := newOperatorTLSIntegrationNode(t)
	user, err := components.GetIdentityStore().CreateUser(context.Background(), qrdbsdk.SystemTenantID, iam.CreateUserOptions{
		Email:    "passkey-user-test@example.com",
		Username: passkeyUsername,
	})
	require.NoError(t, err)
	require.NotNil(t, user)
	return srv, components, user
}

// passkeyRouter mounts the passkey stub, wrapped by the exchange for srv.
func passkeyRouter(t *testing.T, srv *Server, stub *passkeyStubModule) http.Handler {
	t.Helper()
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	return moduleRouter(hosted)
}

// passkeyFactorCheck stands in for the node's passkey login factor check: it
// answers err and records what it was asked about. It is safe for concurrent
// logins.
type passkeyFactorCheck struct {
	mu           sync.Mutex
	err          error
	calls        int
	tenantID     string
	userID       uint64
	credentialID []byte
}

func (c *passkeyFactorCheck) CheckActiveLoginFactor(_ context.Context, tenantID string, userID uint64, credentialID []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.tenantID, c.userID, c.credentialID = tenantID, userID, credentialID
	return c.err
}

// usePasskeyLoginFactors makes hosted's passkey exchange ask check whether
// the asserted credential is an active login factor.
func usePasskeyLoginFactors(t *testing.T, hosted qrdbsdk.ServiceModule, check xkmsPasskeyLoginFactors) {
	t.Helper()
	module, ok := hosted.(*xkmsLoginPlatformTokenModule)
	require.True(t, ok, "hosted module is %T", hosted)
	module.loginFactors = func() xkmsPasskeyLoginFactors { return check }
}

// acceptPasskeyLoginFactors makes hosted's passkey exchange treat every
// asserted credential as an active login factor, for tests of what follows
// the check.
func acceptPasskeyLoginFactors(t *testing.T, hosted qrdbsdk.ServiceModule) {
	t.Helper()
	usePasskeyLoginFactors(t, hosted, &passkeyFactorCheck{})
}

// verifyAgainstJWKS checks that token is signed under a kid the provider's
// JWKS publishes and returns its verified claims.
func verifyAgainstJWKS(t *testing.T, provider *iam.OIDCProvider, token string) map[string]any {
	t.Helper()
	jws, err := jose.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256, jose.ES256, jose.ES384, jose.EdDSA})
	require.NoError(t, err)
	require.Len(t, jws.Signatures, 1)
	kid := jws.Signatures[0].Header.KeyID
	keys := provider.GetJWKS().Key(kid)
	require.NotEmpty(t, keys, "the token's kid %q must be in the node's JWKS", kid)
	payload, err := jws.Verify(keys[0])
	require.NoError(t, err, "the token must verify against the JWKS key")
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payload, &claims))
	return claims
}

// assertPasskeyPlatformToken checks that token is a node-issued platform
// token for a passkey login: verified against the JWKS, amr webauthn, no acr.
func assertPasskeyPlatformToken(t *testing.T, components service.IAMComponents, body string) {
	t.Helper()
	header := accessTokenHeader(t, body)
	var kids []string
	for _, key := range components.GetOIDCProvider().GetJWKS().Keys {
		kids = append(kids, key.KeyID)
	}
	assert.Contains(t, kids, header.Kid, "the access token's kid must be in the node's JWKS")

	var tokens struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &tokens))
	provider := components.GetOIDCProvider()
	access := verifyAgainstJWKS(t, provider, tokens.AccessToken)
	_, hasACR := access["acr"]
	assert.False(t, hasACR, "a passkey exchange claims no acr")

	// The provider carries the login's amr on the ID token.
	id := verifyAgainstJWKS(t, provider, tokens.IDToken)
	assert.Equal(t, []any{"webauthn"}, id["amr"])
	_, hasACR = id["acr"]
	assert.False(t, hasACR, "a passkey exchange claims no acr")
}

func TestXKMSLoginPlatformToken_PasskeyLoginReturnsPlatformTokens(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)

	t.Run("sdk authentication finish", func(t *testing.T) {
		router := passkeyRouter(t, srv, &passkeyStubModule{
			platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeySDKBody},
			identity:                passkeyModuleIdentity(user.ID, "user_handle"),
		})

		rec := postPlatformTokenRoute(router, passkeySDKFinishRoute, nil)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, true, body["success"])
		assert.Equal(t, passkeyUsername, body["username"])
		assert.Equal(t, "ok", body["message"])
		assert.Equal(t, body["access_token"], body["token"])
		assert.NotEqual(t, passkeyModuleToken, body["token"])
		assert.Equal(t, "stub", rec.Header().Get("X-Module"))
		assertPasskeyPlatformToken(t, components, rec.Body.String())
	})

	t.Run("login finish", func(t *testing.T) {
		router := passkeyRouter(t, srv, &passkeyStubModule{
			platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
			identity:                passkeyModuleIdentity(user.ID, ""),
		})

		rec := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, body["access_token"], body["token"])
		assert.NotEqual(t, passkeyModuleToken, body["token"])
		assert.NotEqual(t, passkeyModuleRefresh, body["refresh_token"])
		assert.NotContains(t, rec.Body.String(), passkeyModuleToken)
		assert.NotContains(t, rec.Body.String(), passkeyModuleRefresh)
		assertPasskeyPlatformToken(t, components, rec.Body.String())
	})
}

// passkeyAssertedCredential is the credential id the test assertions name,
// carried base64url-encoded as their id and rawId.
var passkeyAssertedCredential = []byte("passkey-credential-test")

// passkeyAssertion is a WebAuthn assertion body naming credential.
func passkeyAssertion(credential []byte) string {
	encoded := base64.RawURLEncoding.EncodeToString(credential)
	return `{"id":"` + encoded + `","rawId":"` + encoded + `","type":"public-key","response":{}}`
}

// passkeyFactorRouter mounts a passkey stub that authenticates user and
// answers body, wrapped by the exchange for srv with check as its login
// factor check.
func passkeyFactorRouter(t *testing.T, srv *Server, user *iam.User, body string, check xkmsPasskeyLoginFactors) http.Handler {
	t.Helper()
	stub := &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: body},
		identity:                passkeyModuleIdentity(user.ID, "user_handle"),
	}
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	usePasskeyLoginFactors(t, hosted, check)
	return moduleRouter(hosted)
}

// postPasskeyAssertion posts assertion to a passkey finish route.
func postPasskeyAssertion(router http.Handler, path, assertion string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(assertion))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// passkeySDKRequest is the request go-xkms's SDK posts to finish a login:
// assertion, the browser's credential JSON, carried as a string.
func passkeySDKRequest(t *testing.T, assertion string) string {
	t.Helper()
	encoded, err := json.Marshal(xkmstransport.FinishAuthenticationRequest{
		SessionID:     "sdk-session-test",
		Email:         "passkey-user-test@example.com",
		AssertionJSON: assertion,
	})
	require.NoError(t, err)
	return string(encoded)
}

// passkeyBrowserRequest is the request a browser posts to finish a login: the
// credential JSON itself.
func passkeyBrowserRequest(_ *testing.T, assertion string) string { return assertion }

// passkeyFinishRoutes pairs each go-xkms passkey finish route with the body
// its ceremony answers and the request format its clients post.
var passkeyFinishRoutes = []struct {
	path, body string
	request    func(t *testing.T, assertion string) string
}{
	{passkeyLoginFinishRoute, passkeyLoginBody, passkeyBrowserRequest},
	{passkeySDKFinishRoute, passkeySDKBody, passkeySDKRequest},
}

// TestXKMSLoginPlatformToken_PasskeyRevokedFactorRefused proves that on both
// public passkey routes a passkey whose fido2 login factor was revoked gets
// 401 and no token, though the module's ceremony accepted it (the credential
// is still readable) and the account is active, and that the check is asked
// about the asserted credential of the authenticated system-tenant account.
func TestXKMSLoginPlatformToken_PasskeyRevokedFactorRefused(t *testing.T) {
	srv, _, user := newActivePasskeyLoginNode(t)
	for _, route := range passkeyFinishRoutes {
		t.Run(route.path, func(t *testing.T) {
			check := &passkeyFactorCheck{err: &iam.WebAuthnLoginFactorInactiveError{TenantID: qrdbsdk.SystemTenantID, UserID: user.ID}}
			router := passkeyFactorRouter(t, srv, user, route.body, check)

			rec := postPasskeyAssertion(router, route.path, route.request(t, passkeyAssertion(passkeyAssertedCredential)))

			assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "token")
			assert.NotContains(t, rec.Body.String(), passkeyModuleToken)
			require.Equal(t, 1, check.calls, "the exchange checks the login factor")
			assert.Equal(t, qrdbsdk.SystemTenantID, check.tenantID)
			assert.Equal(t, user.ID, check.userID)
			assert.Equal(t, passkeyAssertedCredential, check.credentialID)
		})
	}
}

// TestXKMSLoginPlatformToken_PasskeyFactorStoreUnavailableIs503 proves an
// unreadable factor store, and a node with no factor check bound, answer 503
// with no token, never a login.
func TestXKMSLoginPlatformToken_PasskeyFactorStoreUnavailableIs503(t *testing.T) {
	srv, _, user := newActivePasskeyLoginNode(t)
	assertion := passkeyAssertion(passkeyAssertedCredential)

	t.Run("unreadable factor store", func(t *testing.T) {
		check := &passkeyFactorCheck{err: &iam.WebAuthnLoginFactorCheckError{
			TenantID: qrdbsdk.SystemTenantID, Cause: errors.New("qrdb down"),
		}}
		rec := postPasskeyAssertion(passkeyFactorRouter(t, srv, user, passkeyLoginBody, check), passkeyLoginFinishRoute, assertion)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "token")
		assert.Equal(t, 1, check.calls)
	})

	t.Run("no factor check bound", func(t *testing.T) {
		require.Nil(t, srv.webAuthnServiceFactory(), "the node binds no WebAuthn factory")
		stub := &passkeyStubModule{
			platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
			identity:                passkeyModuleIdentity(user.ID, "user_handle"),
		}
		hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
		require.NoError(t, err)
		rec := postPasskeyAssertion(moduleRouter(hosted), passkeyLoginFinishRoute, assertion)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "token")
	})
}

// TestXKMSLoginPlatformToken_PasskeyActiveFactorTokensAreNotStored proves an
// active factor lets the exchange answer with platform tokens, and that the
// answer forbids caching (RFC 6749 5.1).
func TestXKMSLoginPlatformToken_PasskeyActiveFactorTokensAreNotStored(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	for _, route := range passkeyFinishRoutes {
		t.Run(route.path, func(t *testing.T) {
			check := &passkeyFactorCheck{}
			router := passkeyFactorRouter(t, srv, user, route.body, check)

			rec := postPasskeyAssertion(router, route.path, route.request(t, passkeyAssertion(passkeyAssertedCredential)))

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			assert.Equal(t, "no-cache", rec.Header().Get("Pragma"))
			assert.Equal(t, passkeyAssertedCredential, check.credentialID)
			assertPasskeyPlatformToken(t, components, rec.Body.String())
		})
	}
}

// TestXKMSAssertedCredential pins which credential id an assertion names:
// its rawId, and none when it carries none or its id disagrees.
func TestXKMSAssertedCredential(t *testing.T) {
	other := base64.RawURLEncoding.EncodeToString([]byte("other-credential"))
	raw := base64.RawURLEncoding.EncodeToString(passkeyAssertedCredential)
	assert.Equal(t, passkeyAssertedCredential, xkmsAssertedCredential([]byte(passkeyAssertion(passkeyAssertedCredential))))
	assert.Equal(t, passkeyAssertedCredential, xkmsAssertedCredential([]byte(`{"rawId":"`+raw+`"}`)))
	assert.Nil(t, xkmsAssertedCredential([]byte(`{"id":"`+other+`","rawId":"`+raw+`"}`)), "id and rawId disagree")
	assert.Nil(t, xkmsAssertedCredential([]byte(`{"id":"`+raw+`"}`)), "no rawId")
	assert.Nil(t, xkmsAssertedCredential([]byte(`{"rawId":"!!"}`)), "rawId is not base64")
	assert.Nil(t, xkmsAssertedCredential([]byte(`not json`)))
	assert.Nil(t, xkmsAssertedCredential(nil))
}

// TestXKMSSDKAssertedCredential pins which credential id an SDK finish
// request names: that of its assertion_json, and never one beside it.
func TestXKMSSDKAssertedCredential(t *testing.T) {
	other := base64.RawURLEncoding.EncodeToString([]byte("other-credential"))
	raw := base64.RawURLEncoding.EncodeToString(passkeyAssertedCredential)
	valid := passkeyAssertion(passkeyAssertedCredential)
	quoted, err := json.Marshal(valid)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		body string
		want []byte
	}{
		{"valid request", passkeySDKRequest(t, valid), passkeyAssertedCredential},
		{"empty assertion_json", passkeySDKRequest(t, ""), nil},
		{"assertion_json is not JSON", passkeySDKRequest(t, "not json"), nil},
		{"id and rawId disagree in assertion_json", passkeySDKRequest(t, `{"id":"`+other+`","rawId":"`+raw+`"}`), nil},
		{"only a top-level rawId", `{"rawId":"` + raw + `"}`, nil},
		{"browser format", valid, nil},
		{"top-level rawId beside an empty assertion_json", `{"rawId":"` + raw + `","assertion_json":""}`, nil},
		{"top-level rawId differs", `{"rawId":"` + other + `","assertion_json":` + string(quoted) + `}`, passkeyAssertedCredential},
		{"body is not JSON", "not json", nil},
		{"empty body", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := xkmsSDKAssertedCredential([]byte(tc.body))
			if tc.want == nil {
				assert.Nil(t, got)
				return
			}
			assert.Equal(t, tc.want, got)
		})
	}

	assert.Nil(t, xkmsAssertedCredential([]byte(passkeySDKRequest(t, valid))),
		"the browser route never reads assertion_json")
}

// TestLogoutBearerToken proves the logout reads a token only from an
// Authorization header of exactly a scheme and a token, and refuses any
// other shape rather than indexing past it.
func TestLogoutBearerToken(t *testing.T) {
	for header, want := range map[string]string{
		"Bearer abc":       "abc",
		"DPoP abc":         "abc",
		"":                 "",
		"Bearer":           "",
		"Bearer abc extra": "",
	} {
		req := httptest.NewRequest(http.MethodPost, xkmsLogoutRoute, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		got, ok := logoutBearerToken(req)
		assert.Equal(t, want != "", ok, "header %q", header)
		assert.Equal(t, want, got, "header %q", header)
	}
}

const lifecycleStubRefreshBody = `{"access_token":"xkms-renewed-test","refresh_token":"xkms-refresh-test-2","token_type":"Bearer","expires_in":900}`

// lifecycleStubModule is passkeyStubModule plus go-xkms's session lifecycle
// routes: refresh is public and logout is a session route, as go-xkms
// registers them. Each answers X-Module: stub and records its calls.
type lifecycleStubModule struct {
	passkeyStubModule

	mu           sync.Mutex
	refreshCalls int
	logoutCalls  int
	refreshBody  string
	logoutBody   string
}

func (m *lifecycleStubModule) RegisterHTTP(r *qrdbsdk.ModuleHTTPRegistrar) {
	m.passkeyStubModule.RegisterHTTP(r)
	r.HandlePublic(http.MethodPost, "/api/v1/auth/refresh", func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		m.mu.Lock()
		m.refreshCalls++
		m.refreshBody = string(raw)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Module", "stub")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(lifecycleStubRefreshBody))
	})
	r.Handle(http.MethodPost, "/api/v1/auth/logout", qrdbsdk.Permission("auth:logout"), func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		m.mu.Lock()
		m.logoutCalls++
		m.logoutBody = string(raw)
		m.mu.Unlock()
		w.Header().Set("X-Module", "stub")
		w.WriteHeader(http.StatusNoContent)
	})
}

func (m *lifecycleStubModule) calls() (refresh, logout int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refreshCalls, m.logoutCalls
}

// lifecycleRouter mounts the lifecycle stub, wrapped by the exchange for srv.
func lifecycleRouter(t *testing.T, srv *Server, stub *lifecycleStubModule) http.Handler {
	t.Helper()
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	return moduleRouter(hosted)
}

func newLifecycleStub(userID uint64) *lifecycleStubModule {
	return &lifecycleStubModule{passkeyStubModule: passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                passkeyModuleIdentity(userID, "user_handle"),
	}}
}

// postLifecycleRoute posts body to path with an optional bearer.
func postLifecycleRoute(router http.Handler, path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

type lifecycleTokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    *int64 `json:"expires_in"`
}

// passkeyLoginTokens runs a passkey login through router and returns its
// platform tokens.
func passkeyLoginTokens(t *testing.T, router http.Handler) lifecycleTokens {
	t.Helper()
	rec := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var tokens lifecycleTokens
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tokens))
	require.NotEmpty(t, tokens.AccessToken)
	require.NotEmpty(t, tokens.RefreshToken)
	require.NotEqual(t, passkeyModuleRefresh, tokens.RefreshToken)
	return tokens
}

// newActivePasskeyLoginNode is newPasskeyLoginNode with the user active: a
// renewal and a platform bearer are honoured only while the principal can
// authenticate.
func newActivePasskeyLoginNode(t *testing.T) (*Server, service.IAMComponents, *iam.User) {
	t.Helper()
	srv, components, user := newPasskeyLoginNode(t)
	active := iam.LifecycleActive
	_, err := components.GetIdentityStore().UpdateUser(context.Background(), qrdbsdk.SystemTenantID, user.ID,
		iam.UpdateUserOptions{Lifecycle: &active})
	require.NoError(t, err)
	return srv, components, user
}

func refreshBody(token string) string {
	raw, _ := json.Marshal(map[string]string{"refresh_token": token})
	return string(raw)
}

func TestXKMSLoginPlatformToken_PasskeyLoginRefreshesAtTheModuleRoute(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)
	login := passkeyLoginTokens(t, router)

	rec := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, rec.Header().Get("X-Module"), "the provider answers, not the module")
	refreshCalls, _ := stub.calls()
	assert.Zero(t, refreshCalls, "the module's refresh handler must not run")
	var renewed lifecycleTokens
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &renewed))
	require.NotEmpty(t, renewed.AccessToken)
	require.NotEmpty(t, renewed.RefreshToken)
	assert.NotEmpty(t, renewed.TokenType)
	require.NotNil(t, renewed.ExpiresIn)
	assert.Positive(t, *renewed.ExpiresIn)
	verifyAgainstJWKS(t, components.GetOIDCProvider(), renewed.AccessToken)
	assert.NotEqual(t, login.RefreshToken, renewed.RefreshToken, "the refresh credential rotates")

	replay := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, replay.Code, replay.Body.String())
	refreshCalls, _ = stub.calls()
	assert.Zero(t, refreshCalls, "a rotated provider credential must not reach the module")
}

func TestXKMSLoginPlatformToken_PasskeyLoginLogoutRevokesThePlatformSession(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)
	login := passkeyLoginTokens(t, router)

	rec := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, refreshBody(login.RefreshToken))

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	_, logoutCalls := stub.calls()
	assert.Zero(t, logoutCalls, "the module's logout handler must not run")

	refresh := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, refresh.Code, refresh.Body.String())

	_, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	assert.Error(t, err, "logout revokes the platform access token")
}

// TestXKMSLoginPlatformToken_LogoutWithoutABodyEndsTheRefreshToken proves a
// logout that names no refresh credential still ends the session's own, and
// leaves another login of the account alone.
func TestXKMSLoginPlatformToken_LogoutWithoutABodyEndsTheRefreshToken(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	router := lifecycleRouter(t, srv, newLifecycleStub(user.ID))
	login := passkeyLoginTokens(t, router)
	other := passkeyLoginTokens(t, router)

	rec := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, "{}")

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	_, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	assert.Error(t, err, "logout revokes the platform access token")
	refresh := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, refresh.Code, refresh.Body.String())
	_, err = components.GetOIDCProvider().ValidateAccessToken(context.Background(), other.AccessToken)
	assert.NoError(t, err, "the other login's bearer stays live")
	renewed := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(other.RefreshToken))
	assert.Equal(t, http.StatusOK, renewed.Code, renewed.Body.String())
}

// TestXKMSLoginPlatformToken_LogoutWithoutRecordsIsUnavailable proves a node
// with no session records refuses the logout and leaves the bearer live.
func TestXKMSLoginPlatformToken_LogoutWithoutRecordsIsUnavailable(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	router := lifecycleRouter(t, srv, newLifecycleStub(user.ID))
	login := passkeyLoginTokens(t, router)
	concrete, ok := components.(*iamComponents)
	require.True(t, ok, "components are %T", components)
	concrete.sessionManager = nil

	rec := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, "{}")

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	_, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	assert.NoError(t, err, "a refused logout leaves the bearer live")
}

// TestXKMSLoginPlatformToken_LogoutErrorCodes proves which code each failure
// to end the session answers with, and that the cause is not shown.
func TestXKMSLoginPlatformToken_LogoutErrorCodes(t *testing.T) {
	srv, _, user := newActivePasskeyLoginNode(t)
	hosted, err := newXKMSLoginPlatformTokenModule(srv, newLifecycleStub(user.ID), []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	module, ok := hosted.(*xkmsLoginPlatformTokenModule)
	require.True(t, ok, "hosted module is %T", hosted)
	router := moduleRouter(hosted)
	login := passkeyLoginTokens(t, router)

	cause := errors.New("secret-cause")
	for name, tc := range map[string]struct {
		err  error
		code int
	}{
		"ambiguous":      {errors.Join(&iam.SessionEndAmbiguousError{SessionID: "secret-cause"}, cause), http.StatusConflict},
		"unavailable":    {&iam.SessionEndUnavailableError{}, http.StatusServiceUnavailable},
		"liveness store": {&platformtoken.LivenessCheckError{Cause: cause}, http.StatusServiceUnavailable},
		"other":          {&iam.SessionEndError{Op: "revoke", Cause: cause}, http.StatusInternalServerError},
	} {
		module.revokeToken = func(context.Context, *iam.OIDCProvider, string) error { return tc.err }
		rec := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, "{}")
		assert.Equal(t, tc.code, rec.Code, name)
		assert.NotContains(t, rec.Body.String(), "secret-cause", name)
	}
}

// TestXKMSLoginPlatformToken_LogoutRefusesAnotherSessionsToken proves a
// logout revokes nothing when its body names a token outside the bearer's
// session: another session's access token, another session's refresh
// credential, or the bearer's own access token in place of a refresh
// credential. Each is refused with 401 and every token stays live.
func TestXKMSLoginPlatformToken_LogoutRefusesAnotherSessionsToken(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)
	mine := passkeyLoginTokens(t, router)
	victim := passkeyLoginTokens(t, router)
	provider := components.GetOIDCProvider()

	for name, body := range map[string]string{
		"another session's access token":      victim.AccessToken,
		"another session's refresh token":     victim.RefreshToken,
		"own access token as a refresh token": mine.AccessToken,
	} {
		rec := postLifecycleRoute(router, "/api/v1/auth/logout", mine.AccessToken, refreshBody(body))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s: %s", name, rec.Body.String())
	}
	_, logoutCalls := stub.calls()
	assert.Zero(t, logoutCalls, "the module's logout handler must not run")

	_, err := provider.ValidateAccessToken(context.Background(), victim.AccessToken)
	require.NoError(t, err, "the other session's access token stays live")
	_, err = provider.ValidateAccessToken(context.Background(), mine.AccessToken)
	require.NoError(t, err, "a refused logout leaves the caller's bearer live")
	renewed := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(victim.RefreshToken))
	assert.Equal(t, http.StatusOK, renewed.Code, "the other session's refresh credential stays live: %s", renewed.Body.String())
}

// TestXKMSLoginPlatformToken_LogoutRefreshLookupFailureIsNot204 proves a
// logout whose refresh revocation fails for any reason other than not found
// is refused: answering 204 would leave the refresh token live.
func TestXKMSLoginPlatformToken_LogoutRefreshLookupFailureIsNot204(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	module, ok := hosted.(*xkmsLoginPlatformTokenModule)
	require.True(t, ok, "hosted module is %T", hosted)
	router := moduleRouter(hosted)
	login := passkeyLoginTokens(t, router)

	outage := errors.New("token store unavailable")
	module.revokeRefresh = func(_ context.Context, _ *iam.OIDCProvider, refresh string, _ *iam.Claims) error {
		return fmt.Errorf("iam.OIDCProvider.RevokeSessionRefreshForBearer: look up refresh credential: %w", outage)
	}

	rec := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, refreshBody(login.RefreshToken))

	assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	_, logoutCalls := stub.calls()
	assert.Zero(t, logoutCalls, "the module's logout handler must not run")
	_, err = components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	require.NoError(t, err, "the bearer stays live while its refresh credential could not be revoked")

	// The same logout, retried once the store answers, revokes both.
	module.revokeRefresh = nil
	retry := postLifecycleRoute(router, "/api/v1/auth/logout", login.AccessToken, refreshBody(login.RefreshToken))
	require.Equal(t, http.StatusNoContent, retry.Code, retry.Body.String())
	_, err = components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	assert.Error(t, err, "the retried logout revokes the access token")
	refresh := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, refresh.Code, refresh.Body.String())
	_, logoutCalls = stub.calls()
	assert.Zero(t, logoutCalls, "the module's logout handler must not run")
}

// TestXKMSLoginPlatformToken_RefreshStoreOutageIs503 proves a refresh that
// fails for a store or signing outage answers 503, so the client keeps its
// session and retries, while a rejected credential still answers 401.
func TestXKMSLoginPlatformToken_RefreshStoreOutageIs503(t *testing.T) {
	srv, _, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	module, ok := hosted.(*xkmsLoginPlatformTokenModule)
	require.True(t, ok, "hosted module is %T", hosted)
	router := moduleRouter(hosted)
	login := passkeyLoginTokens(t, router)

	module.refreshSession = func(context.Context, *iam.OIDCProvider, iam.SessionRefreshRequest) (*iam.SessionTokens, error) {
		return nil, errors.New("store down")
	}
	rec := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	refreshCalls, _ := stub.calls()
	assert.Zero(t, refreshCalls, "the module's refresh handler must not run")

	module.refreshSession = func(context.Context, *iam.OIDCProvider, iam.SessionRefreshRequest) (*iam.SessionTokens, error) {
		return nil, &iam.SessionRefreshRejectedError{}
	}
	rejected := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, rejected.Code, rejected.Body.String())
	refreshCalls, _ = stub.calls()
	assert.Zero(t, refreshCalls, "the module's refresh handler must not run")
}

// TestXKMSLoginPlatformToken_LogoutWithPeerCertificateRevokesProviderBearer
// proves a logout that carries a client certificate is still recognised as a
// provider logout: the certificate must not send the provider's bearer to
// the module, which would answer 204 with the platform session still live.
func TestXKMSLoginPlatformToken_LogoutWithPeerCertificateRevokesProviderBearer(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)
	login := passkeyLoginTokens(t, router)

	state := &tls.ConnectionState{PeerCertificates: []*x509.Certificate{buildSelfSignedRoot(t, "logout-peer")}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(refreshBody(login.RefreshToken)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+login.AccessToken)
	req.TLS = state
	req = req.WithContext(qrdbsdk.WithTLSState(req.Context(), state))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	_, logoutCalls := stub.calls()
	assert.Zero(t, logoutCalls, "the module's logout handler must not run")
	_, err := components.GetOIDCProvider().ValidateAccessToken(context.Background(), login.AccessToken)
	assert.Error(t, err, "logout revokes the platform access token")
	refresh := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody(login.RefreshToken))
	assert.Equal(t, http.StatusUnauthorized, refresh.Code, refresh.Body.String())
}

// TestXKMSLoginPlatformToken_LogoutRefusesBearerBoundToAnotherCertificate:
// a cnf.x5t#S256 bearer presented with another client certificate, or with
// none, is refused and revokes nothing; with its own certificate it logs out.
func TestXKMSLoginPlatformToken_LogoutRefusesBearerBoundToAnotherCertificate(t *testing.T) {
	srv, _, user := newActivePasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	hosted, err := newXKMSLoginPlatformTokenModule(srv, stub, []string{platformTokenLoginRoute}, xkmsPasskeyLoginRoutes)
	require.NoError(t, err)
	acceptPasskeyLoginFactors(t, hosted)
	module, ok := hosted.(*xkmsLoginPlatformTokenModule)
	require.True(t, ok, "hosted module is %T", hosted)

	now := time.Now()
	issuer := newPlatformBearerTestIssuer(t, "logout-kid")
	validator, err := platformtoken.NewValidator(platformtoken.Options{
		Issuer:       "https://issuer.example",
		Audience:     "https://quicbaas.example",
		JWKS:         issuer.jwks(),
		ModeResolver: func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOffline },
	})
	require.NoError(t, err)
	module.bearer = &platformBearerAuthenticator{validator: validator}
	var revoked []string
	module.revokeToken = func(_ context.Context, _ *iam.OIDCProvider, token string) error {
		revoked = append(revoked, token)
		return nil
	}
	router := moduleRouter(hosted)

	boundCert := buildSelfSignedRoot(t, "logout-bound")
	otherCert := buildSelfSignedRoot(t, "logout-other")
	token := issuer.sign(t, platformBearerTestClaims{
		issuer:   "https://issuer.example",
		audience: []string{"https://quicbaas.example"},
		subject:  "bound-user",
		tenant:   "tenant-a",
		x5tS256:  iam.CertThumbprintS256(boundCert),
		expires:  now.Add(10 * time.Minute),
		issued:   now,
	})
	logout := func(cert *x509.Certificate) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if cert != nil {
			state := &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
			req.TLS = state
			req = req.WithContext(qrdbsdk.WithTLSState(req.Context(), state))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	for name, cert := range map[string]*x509.Certificate{"other certificate": otherCert, "no certificate": nil} {
		rec := logout(cert)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "%s: %s", name, rec.Body.String())
		assert.Empty(t, revoked, "%s: a refused logout revokes nothing", name)
	}
	_, logoutCalls := stub.calls()
	assert.Zero(t, logoutCalls, "a refused platform bearer is never handed to the module")

	rec := logout(boundCert)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, []string{token}, revoked)
}

func TestXKMSLoginPlatformToken_ModuleRefreshAndLogoutPassThrough(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)
	body := refreshBody(passkeyModuleRefresh)

	rec := postLifecycleRoute(router, "/api/v1/auth/refresh", "", body)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "stub", rec.Header().Get("X-Module"))
	assert.Equal(t, lifecycleStubRefreshBody, rec.Body.String())
	refreshCalls, _ := stub.calls()
	assert.Equal(t, 1, refreshCalls)
	stub.mu.Lock()
	assert.Equal(t, body, stub.refreshBody, "the module sees the body unchanged")
	stub.mu.Unlock()

	rec = postLifecycleRoute(router, "/api/v1/auth/logout", passkeyModuleToken, body)

	assert.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, "stub", rec.Header().Get("X-Module"))
	_, logoutCalls := stub.calls()
	assert.Equal(t, 1, logoutCalls)
	stub.mu.Lock()
	assert.Equal(t, body, stub.logoutBody, "the module sees the body unchanged")
	stub.mu.Unlock()
}

func TestXKMSLoginPlatformToken_RefreshBeforeIAMReadyPassesThrough(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	require.NotNil(t, srv.iamComponents)
	srv.iamReady.Store(false)
	stub := newLifecycleStub(user.ID)
	router := lifecycleRouter(t, srv, stub)

	rec := postLifecycleRoute(router, "/api/v1/auth/refresh", "", refreshBody("any-refresh-test"))

	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "stub", rec.Header().Get("X-Module"))
	refreshCalls, _ := stub.calls()
	assert.Equal(t, 1, refreshCalls)
}

// TestXKMSLoginPlatformToken_BeforeIAMReadyUnavailable pins the startup gate:
// a server whose IAM components are set but not yet published by iamReady
// answers 503 and issues no tokens.
func TestXKMSLoginPlatformToken_BeforeIAMReadyUnavailable(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	require.NotNil(t, srv.iamComponents)
	srv.iamReady.Store(false)

	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                passkeyModuleIdentity(user.ID, ""),
	})

	rec := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "identity service unavailable")
	assert.NotContains(t, rec.Body.String(), "access_token")
	assert.NotContains(t, rec.Body.String(), passkeyModuleToken)
}

// TestXKMSLoginPlatformToken_ConcurrentWithIAMAttach runs logins while another
// goroutine attaches the IAM components as attachIAMComponents does (assign,
// then publish iamReady). Under -race it proves the login reads iamComponents
// only after iamReady publishes it; each login is either 503 or 200.
func TestXKMSLoginPlatformToken_ConcurrentWithIAMAttach(t *testing.T) {
	srv, components, user := newActivePasskeyLoginNode(t)
	srv.iamComponents = nil
	srv.iamReady.Store(false)

	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                passkeyModuleIdentity(user.ID, ""),
	})

	const logins = 16
	codes := make([]int, logins)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		srv.iamComponents = components
		srv.iamReady.Store(true)
	}()
	for i := range logins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes[i] = postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil).Code
		}()
	}
	close(start)
	wg.Wait()

	for _, code := range codes {
		assert.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, code)
	}
	rec := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertPasskeyPlatformToken(t, components, rec.Body.String())
}

// assertPasskeyRefused checks a fail-closed refusal: 401 and none of the
// module's tokens reach the client.
func assertPasskeyRefused(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), passkeyModuleToken)
	assert.NotContains(t, rec.Body.String(), "access_token")
}

func TestXKMSLoginPlatformToken_PasskeyNon200PassesThrough(t *testing.T) {
	router := passkeyRouter(t, &Server{}, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusUnauthorized, body: `{"error":"no"}`},
	})

	for _, route := range xkmsPasskeyLoginRoutes {
		rec := postPlatformTokenRoute(router, route, nil)

		assert.Equal(t, http.StatusUnauthorized, rec.Code, route)
		assert.Equal(t, `{"error":"no"}`, rec.Body.String(), route)
		assert.Equal(t, "stub", rec.Header().Get("X-Module"), route)
	}
}

func TestXKMSLoginPlatformToken_PasskeyUnverifiedTokenRefused(t *testing.T) {
	srv, _, _ := newPasskeyLoginNode(t)
	// No identity: the module's fallback refuses its own token.
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeySDKBody},
	})

	assertPasskeyRefused(t, postPlatformTokenRoute(router, passkeySDKFinishRoute, nil))
}

func TestXKMSLoginPlatformToken_PasskeyWrongSubjectKindRefused(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeySDKBody},
		identity:                passkeyModuleIdentity(user.ID, "username"),
	})

	assertPasskeyRefused(t, postPlatformTokenRoute(router, passkeySDKFinishRoute, nil))
}

// TestXKMSLoginPlatformToken_PasskeyUserIDMismatchRefused pins that a login
// answer naming a different account than its token's subject is refused.
func TestXKMSLoginPlatformToken_PasskeyUserIDMismatchRefused(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	body := `{"token":"` + passkeyModuleToken + `","user_id":"` + passkeyUserHandle(user.ID+1) + `"}`
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: body},
		identity:                passkeyModuleIdentity(user.ID, ""),
	})

	assertPasskeyRefused(t, postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil))
}

// TestXKMSLoginPlatformToken_PasskeyAccountThatCannotAuthenticateRefused
// proves the exchange issues no platform token to an account that cannot
// authenticate: a pending account, and one disabled after it was active.
func TestXKMSLoginPlatformToken_PasskeyAccountThatCannotAuthenticateRefused(t *testing.T) {
	srv, components, user := newPasskeyLoginNode(t)
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                passkeyModuleIdentity(user.ID, ""),
	})

	pending := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)
	assertPasskeyRefused(t, pending)
	assert.NotContains(t, pending.Body.String(), passkeyModuleRefresh)

	for _, lifecycle := range []iam.Lifecycle{iam.LifecycleActive, iam.LifecycleDisabled} {
		_, err := components.GetIdentityStore().UpdateUser(context.Background(), qrdbsdk.SystemTenantID, user.ID,
			iam.UpdateUserOptions{Lifecycle: &lifecycle})
		require.NoError(t, err)
	}
	disabled := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)
	assertPasskeyRefused(t, disabled)
	assert.NotContains(t, disabled.Body.String(), passkeyModuleRefresh)
}

func TestXKMSLoginPlatformToken_PasskeyUnknownUserRefused(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                passkeyModuleIdentity(user.ID+1, "user_handle"),
	})

	rec := postPlatformTokenRoute(router, passkeyLoginFinishRoute, nil)

	assertPasskeyRefused(t, rec)
	assert.NotContains(t, rec.Body.String(), passkeyModuleRefresh)
}

func TestXKMSLoginPlatformToken_PasskeyOtherTenantRefused(t *testing.T) {
	srv, _, user := newPasskeyLoginNode(t)
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeySDKBody},
		identity:                passkeyModuleIdentity(user.ID, "user_handle"),
	})

	req := httptest.NewRequest(http.MethodPost, passkeySDKFinishRoute, nil)
	req = req.WithContext(tenantctx.WithTenant(req.Context(), "tenant-test"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assertPasskeyRefused(t, rec)
}

// TestXKMSLoginPlatformToken_PasskeyPublicRouteRefusesTenantUser proves the
// public passkey finish, which binds no tenant, still issues no bearer to a
// tenant user: only the tenant-scoped finish does.
func TestXKMSLoginPlatformToken_PasskeyPublicRouteRefusesTenantUser(t *testing.T) {
	srv, components, _ := newPasskeyLoginNode(t)
	tenantUser, err := components.GetIdentityStore().CreateUser(context.Background(), "tenant-test", iam.CreateUserOptions{
		Email:    "passkey-tenant-user-test@example.com",
		Username: "passkey-tenant-user",
	})
	require.NoError(t, err)
	identity := passkeyModuleIdentity(tenantUser.ID, "user_handle")
	identity.TenantID = "tenant-test"
	router := passkeyRouter(t, srv, &passkeyStubModule{
		platformTokenStubModule: platformTokenStubModule{status: http.StatusOK, body: passkeyLoginBody},
		identity:                identity,
	})

	req := httptest.NewRequest(http.MethodPost, passkeyLoginFinishRoute, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assertPasskeyRefused(t, rec)
}
