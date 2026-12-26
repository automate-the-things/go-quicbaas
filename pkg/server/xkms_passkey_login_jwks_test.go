//go:build rest && !integration

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	xkmslib "github.com/jeremyhahn/go-xkms/pkg/xkms"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// TestXKMSPasskeyLogin_TokenVerifiesAgainstJWKS drives a real FIDO2 login
// through the go-xkms module as the node hosts it: a passkey registered with
// the module's own ceremony, then a login with it. The token the login
// answers is the node's platform token: its kid is in the published JWKS, it
// verifies against that key, and the platform authenticator accepts it.
func TestXKMSPasskeyLogin_TokenVerifiesAgainstJWKS(t *testing.T) {
	key, _ := newPasskeyAuthenticator(t)
	srv, components := newPasskeyJWKSNode(t)
	ctx := context.Background()
	const email = "passkey-user-test@example.com"

	hosted, err := srv.hostXKMSModule(newXKMSPasskeyLoginModule(t, srv))
	require.NoError(t, err)
	router := moduleRouter(hosted)

	// Register the passkey through the module's own ceremony.
	options, session := postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/begin", "",
		map[string]any{"email": email})
	_, _ = postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/finish", session,
		key.register(options))

	// Log in with it.
	options, session = postPasskeyCeremony(t, router, "/api/v1/webauthn/login/begin", "",
		map[string]any{"email": email})
	encoded, err := json.Marshal(options)
	require.NoError(t, err)
	var assertion map[string]any
	require.NoError(t, json.Unmarshal([]byte(key.assert(string(encoded))), &assertion))
	answer, _ := postPasskeyCeremony(t, router, "/api/v1/webauthn/login/finish", session, assertion)

	token, ok := answer["token"].(string)
	require.True(t, ok, "the login answers a token: %v", answer)
	assert.Equal(t, answer["access_token"], token, "token is the platform access token")
	body, err := json.Marshal(answer)
	require.NoError(t, err)

	// The kid is in the JWKS and the token verifies against it.
	assertPasskeyPlatformToken(t, components, string(body))
	claims := verifyAgainstJWKS(t, components.GetOIDCProvider(), token)
	assert.Equal(t, qrdbsdk.SystemTenantID, claims["tenant_id"])

	// The platform authenticator accepts it as a bearer, for the same user.
	authn, ok := newPlatformBearerAuthenticator(srv).(*platformBearerAuthenticator)
	require.True(t, ok)
	identity, err := authn.authenticateAuthorization(ctx, "Bearer "+token)
	require.NoError(t, err, "the platform authenticator accepts the passkey login token")
	require.NotNil(t, identity)
	assert.Equal(t, qrdbsdk.SystemTenantID, identity.TenantID)

	// The module's handle for the user names the IAM user the token is for.
	userID, ok := answer["user_id"].(string)
	require.True(t, ok && userID != "", "the login answers the user handle: %v", answer)
	handle, err := base64.RawURLEncoding.DecodeString(userID)
	if err != nil {
		handle, err = base64.StdEncoding.DecodeString(userID)
	}
	require.NoError(t, err)
	require.Len(t, handle, 8, "the handle is the 8-byte user id")
	user, err := components.GetIdentityStore().GetUser(ctx, qrdbsdk.SystemTenantID, binary.BigEndian.Uint64(handle))
	require.NoError(t, err, "the handle names an IAM user")
	assert.Equal(t, email, user.Email)
	assert.Equal(t, strconv.FormatUint(user.ID, 10), claims["sub"], "the token is for that user")
}

// TestXKMSPasskeyLogin_RevokedFactorRefused drives a real FIDO2 login through
// the hosted go-xkms module after the passkey's qrdb fido2 login factor was
// revoked while its credential stayed readable (the state a failed credential
// deletion leaves). The module's ceremony still verifies the assertion; the
// exchange refuses it with 401 and no token, though the account is active.
func TestXKMSPasskeyLogin_RevokedFactorRefused(t *testing.T) {
	key, _ := newPasskeyAuthenticator(t)
	srv, _ := newPasskeyJWKSNode(t)
	const email = "passkey-revoked-test@example.com"

	hosted, err := srv.hostXKMSModule(newXKMSPasskeyLoginModule(t, srv))
	require.NoError(t, err)
	router := moduleRouter(hosted)

	options, session := postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/begin", "",
		map[string]any{"email": email})
	_, _ = postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/finish", session,
		key.register(options))

	login := func() *httptest.ResponseRecorder {
		options, session := postPasskeyCeremony(t, router, "/api/v1/webauthn/login/begin", "",
			map[string]any{"email": email})
		encoded, err := json.Marshal(options)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webauthn/login/finish",
			bytes.NewReader([]byte(key.assert(string(encoded)))))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", passkeyOrigin)
		req.Header.Set("X-Session-Id", session)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Before the revocation the passkey logs in and names its account.
	rec := login()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var answer map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	userID, ok := answer["user_id"].(string)
	require.True(t, ok, "the login answers the user handle: %v", answer)
	handle := decodeXKMSBase64(userID)
	require.Len(t, handle, 8)
	uid := binary.BigEndian.Uint64(handle)

	revokePasskeyFactor(t, srv, uid)

	rec = login()
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "token")
}

// TestXKMSPasskeyLogin_SDKFormat drives a real FIDO2 login through the hosted
// go-xkms module in the format its SDK posts: the credential JSON as the
// assertion_json string of the finish request. While the passkey's factor is
// active the login answers a token that verifies against the node's JWKS;
// once the factor is revoked it is refused with 401 and no token.
func TestXKMSPasskeyLogin_SDKFormat(t *testing.T) {
	key, _ := newPasskeyAuthenticator(t)
	srv, components := newPasskeyJWKSNode(t)
	const email = "passkey-sdk-test@example.com"

	hosted, err := srv.hostXKMSModule(newXKMSPasskeyLoginModule(t, srv))
	require.NoError(t, err)
	router := moduleRouter(hosted)

	options, session := postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/begin", "",
		map[string]any{"email": email})
	_, _ = postPasskeyCeremony(t, router, "/api/v1/webauthn/registration/finish", session,
		key.register(options))

	login := func() *httptest.ResponseRecorder {
		begun, _ := postPasskeyCeremony(t, router, "/api/v1/webauthn/sdk/authentication/begin", "",
			xkmstransport.BeginAuthenticationRequest{Email: email})
		sessionID, ok := begun["session_id"].(string)
		require.True(t, ok, "the begin route answers a session: %v", begun)
		optionsJSON, ok := begun["options_json"].(string)
		require.True(t, ok, "the begin route answers the options: %v", begun)
		body, err := json.Marshal(xkmstransport.FinishAuthenticationRequest{
			SessionID:     sessionID,
			Email:         email,
			AssertionJSON: key.assert(optionsJSON),
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webauthn/sdk/authentication/finish", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", passkeyOrigin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	rec := login()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var answer xkmstransport.FinishAuthenticationResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	assert.True(t, answer.Success)
	require.NotEmpty(t, answer.Token, "the SDK reads the session token from token")
	assertPasskeyPlatformToken(t, components, rec.Body.String())
	claims := verifyAgainstJWKS(t, components.GetOIDCProvider(), answer.Token)
	assert.Equal(t, qrdbsdk.SystemTenantID, claims["tenant_id"])

	// The SDK answer names no user id; the verified token does.
	subject, ok := claims["sub"].(string)
	require.True(t, ok, "the token names its subject: %v", claims)
	uid, err := strconv.ParseUint(subject, 10, 64)
	require.NoError(t, err)
	user, err := components.GetIdentityStore().GetUser(context.Background(), qrdbsdk.SystemTenantID, uid)
	require.NoError(t, err)
	assert.Equal(t, email, user.Email, "the token is for the enrolled account")

	revokePasskeyFactor(t, srv, uid)

	rec = login()
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "token")
}

// revokePasskeyFactor revokes the one fido2 login factor of the system-tenant
// user uid, keeping the account active with another factor and leaving the
// passkey's credential in place.
func revokePasskeyFactor(t *testing.T, srv *Server, uid uint64) {
	t.Helper()
	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	factors := srv.GetQRDBNodeClient().UserAuthFactors()
	_, err := factors.AddAuthFactor(ctx, &qrdbtransport.AuthFactorAddRequest{
		UserID: uid, Type: string(qrdbtransport.FactorTypeMTLS), Label: "spare",
		Credential: []byte("spare-mtls-factor-test-0123456789"),
	})
	require.NoError(t, err)
	list, err := factors.ListAuthFactors(ctx, &qrdbtransport.AuthFactorListRequest{UserID: uid})
	require.NoError(t, err)
	revoked := 0
	for _, factor := range list.Factors {
		if factor.Type != string(qrdbtransport.FactorTypeFIDO2) || factor.RevokedAt != nil {
			continue
		}
		_, err := factors.RemoveAuthFactor(ctx, &qrdbtransport.AuthFactorRemoveRequest{FactorID: factor.ID})
		require.NoError(t, err)
		revoked++
	}
	require.Equal(t, 1, revoked, "the passkey enrolled one fido2 factor")
}

// newPasskeyJWKSNode builds the node newOperatorTLSIntegrationNode builds,
// with a WebAuthn relying party configured so IAM composes its passkey
// surface and publishes the factory the module's credential store uses. The
// enrollment assurance is the test environments' "any", which still holds
// administrators to hardware; the passkey user here is not one.
func newPasskeyJWKSNode(t *testing.T) (*Server, service.IAMComponents) {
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
	srv.config.IAM.WebAuthn.RPID = passkeyRPID
	srv.config.IAM.WebAuthn.RPOrigins = []string{passkeyOrigin}
	srv.config.IAM.WebAuthn.RPDisplayName = "QuicBaaS Test"
	srv.config.IAM.WebAuthn.Assurance = "any"
	require.NoError(t, srv.initializeCA(), "initializeCA")
	wireCAAdapter(t, srv)

	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)

	srv.config.IAM.SPIFFETrustDomain = testTrustDomain
	adminCertPath, _ := writeBootstrapPIVCert(t)
	srv.config.Auth.BootstrapAdminPIVCertPath = adminCertPath
	components, err := srv.initializeIAMComponents()
	require.NoError(t, err, "first boot")
	require.NotNil(t, components.GetWebAuthnManager(), "IAM composes the WebAuthn surface")
	srv.iamComponents = components
	srv.iamReady.Store(true)
	srv.quicBaaSService = &grpcOIDCGetterService{provider: components.GetOIDCProvider()}
	concrete, ok := components.(*iamComponents)
	require.True(t, ok)
	srv.bindXKMSModuleWebAuthnFactory(concrete)
	return srv, components
}

// newXKMSPasskeyLoginModule builds the go-xkms module with its passkey
// ceremony, configured as the node configures it except that public
// registration is open: the tests register their passkey through the
// ceremony before they log in with it.
func newXKMSPasskeyLoginModule(t *testing.T, srv *Server) qrdbsdkserver.ServiceModule {
	t.Helper()
	decorator, err := srv.xkmsModuleWebAuthnCredentialStoreDecorator()
	require.NoError(t, err)
	webAuthn := quicbaasWebAuthnConfigToXKMS(srv.config.IAM.WebAuthn)
	openRegistration := true
	webAuthn.AllowPublicRegistration = &openRegistration
	module, err := xkmssdk.NewServiceModule(
		func() *xkmslib.XKMSService {
			svc, getErr := xkmssdk.Get()
			if getErr != nil {
				return nil
			}
			return svc
		},
		xkmssdk.WithServiceModuleQRDBClient(srv.GetQRDBNodeClient),
		xkmssdk.WithServiceModuleWebAuthn(webAuthn),
		xkmssdk.WithServiceModuleWebAuthnCredentialStoreDecorator(decorator),
		xkmssdk.WithServiceModuleSession(&xkmssdk.ServiceModuleSessionOptions{}),
	)
	require.NoError(t, err)
	return module
}

// postPasskeyCeremony posts body to one ceremony route, carrying session as
// the ceremony's session header, and returns the decoded answer and the
// session header it set.
func postPasskeyCeremony(t *testing.T, router http.Handler, path, session string, body any) (map[string]any, string) {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", passkeyOrigin)
	if session != "" {
		req.Header.Set("X-Session-Id", session)
	}
	ctx, cancel := context.WithTimeout(req.Context(), time.Minute)
	defer cancel()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req.WithContext(ctx))
	require.Equal(t, http.StatusOK, rec.Code, "%s: %s", path, rec.Body.String())
	var answer map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer), "%s: %s", path, rec.Body.String())
	return answer, rec.Header().Get("X-Session-Id")
}
