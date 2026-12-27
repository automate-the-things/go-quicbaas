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

//go:build integration && rag

package orchestration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// authTestClient returns an HTTP client configured for the integration
// cluster's self-signed TLS. The orchestration suite always talks to the
// REST front door over HTTPS in the docker environment.
func authTestClient() *http.Client {
	return helpers.NewHTTPClient(15 * time.Second)
}

// appRegistrarClient returns the client that registers the OAuth2 application.
// POST /api/v1/tenants/{tenant_id}/apps/ needs apps:create in that tenant,
// which the tenant's own admin holds; the system tenant has no reach into
// another tenant's apps. So the registration is sent as the suite's tenant
// principal, the admin of the tenant appTenantID names. Every other request of
// this file keeps authTestClient: the token grant is the login ceremony, and
// the orchestrator calls present the minted bearer or, on the negative path,
// none.
func appRegistrarClient(t *testing.T) *http.Client {
	t.Helper()
	return helpers.NewTenantHTTPClient(t, 15*time.Second)
}

// appTenantID returns the tenant the OAuth2 application is registered in:
// QUICBAAS_TEST_TENANT_ID when set, otherwise the suite's tenant principal's
// own tenant, the one appRegistrarClient administers.
func appTenantID(t *testing.T) string {
	t.Helper()
	if id := os.Getenv("QUICBAAS_TEST_TENANT_ID"); id != "" {
		return id
	}
	return helpers.TenantPrincipalID(t, env.quicbaasURL)
}

// oauth2Credentials holds the client credentials minted for an OAuth2
// service-account application.
type oauth2Credentials struct {
	ClientID     string
	ClientSecret string
	TenantID     string
}

// registerOAuth2App registers a fresh OAuth2 application with the
// client_credentials grant and returns its client credentials. Each call uses
// a unique name so repeated runs against a live cluster do not collide.
func registerOAuth2App(ctx context.Context, t *testing.T, client *http.Client, tenantID string) *oauth2Credentials {
	t.Helper()

	appReq := map[string]interface{}{
		"name":          "orchestration-auth-test-app-" + time.Now().Format("20060102150405.000000000"),
		"redirect_uris": []string{"https://app.example.com/callback"},
		"grant_types":   []string{"client_credentials"},
	}

	body, err := json.Marshal(appReq)
	require.NoError(t, err, "marshal app registration request")

	endpoint := env.quicbaasURL + "/api/v1/tenants/" + tenantID + "/apps"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	require.NoError(t, err, "build app registration request")
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	require.NoError(t, err, "app registration request should complete")
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read app registration response")

	require.Truef(t,
		resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated,
		"OAuth2 app registration must succeed, got status %d: %s", resp.StatusCode, string(respBody))

	var appResp struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	require.NoError(t, json.Unmarshal(respBody, &appResp), "decode app registration response")
	require.NotEmpty(t, appResp.ClientID, "registered app must return a client_id")
	require.NotEmpty(t, appResp.ClientSecret, "registered app must return a client_secret")

	return &oauth2Credentials{
		ClientID:     appResp.ClientID,
		ClientSecret: appResp.ClientSecret,
		TenantID:     tenantID,
	}
}

// mintClientCredentialsToken runs the OAuth2 client_credentials grant against
// /oauth2/token and returns the access token. It also validates that the
// issued token is a structurally valid JWT bundle.
func mintClientCredentialsToken(ctx context.Context, t *testing.T, client *http.Client, creds *oauth2Credentials) string {
	t.Helper()

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", creds.ClientID)
	form.Set("client_secret", creds.ClientSecret)
	form.Set("scope", "api")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		env.quicbaasURL+"/oauth2/token", strings.NewReader(form.Encode()))
	require.NoError(t, err, "build token request")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	require.NoError(t, err, "token request should complete")
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read token response")

	require.Equalf(t, http.StatusOK, resp.StatusCode,
		"client_credentials grant must succeed, got status %d: %s", resp.StatusCode, string(body))

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	require.NoError(t, json.Unmarshal(body, &tokenResp), "decode token response")
	require.NotEmpty(t, tokenResp.AccessToken, "access token must not be empty")
	assert.Equal(t, "Bearer", tokenResp.TokenType, "token_type should be Bearer")
	assert.NotZero(t, tokenResp.ExpiresIn, "expires_in should be set")

	// The issued access token must be a JWT (header.payload.signature).
	assert.True(t, strings.HasPrefix(tokenResp.AccessToken, "eyJ"),
		"access token should be a JWT")
	assert.Len(t, strings.Split(tokenResp.AccessToken, "."), 3,
		"JWT access token should have three segments")

	return tokenResp.AccessToken
}

// TestE2E_AgentAuth_OAuth2 verifies the OAuth2 client_credentials flow end to
// end. It registers a service-account application, exchanges the client
// credentials for a JWT bearer at /oauth2/token, and confirms the token is
// accepted as an authenticated principal by a protected orchestrator endpoint.
//
// The password-based /api/v1/auth/login route was retired in the PIV/mTLS
// migration; the client_credentials grant is the surviving programmatic-agent
// authentication path and is what this test name describes.
//
// The application is registered without permission scopes, so its token is
// valid and holds no permission. REST authorization is enforced, so the
// orchestrator endpoint answers exactly 403: the caller is authenticated (not
// 401) and is not allowed (not 200).
func TestE2E_AgentAuth_OAuth2(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := authTestClient()
	tenantID := appTenantID(t)

	creds := registerOAuth2App(ctx, t, appRegistrarClient(t), tenantID)
	accessToken := mintClientCredentialsToken(ctx, t, client, creds)

	// Use the minted token against a protected orchestrator endpoint. The
	// token authenticates the caller and holds no permission.
	healthReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		env.quicbaasURL+"/api/v1/orchestrator/health", nil)
	require.NoError(t, err, "build orchestrator health request")
	healthReq.Header.Set("Authorization", "Bearer "+accessToken)

	healthResp, err := client.Do(healthReq)
	require.NoError(t, err, "orchestrator health request should complete")
	defer healthResp.Body.Close()

	require.Equal(t, http.StatusForbidden, healthResp.StatusCode,
		"a valid token without a permission must be denied with 403")
}

// TestE2E_AgentAuth_UnauthorizedDenied verifies that accessing a protected
// orchestrator endpoint without a token returns HTTP 401 Unauthorized.
func TestE2E_AgentAuth_UnauthorizedDenied(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Access a protected endpoint without any Authorization header.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		env.quicbaasURL+"/api/v1/orchestrator/tasks?tenant_id=auth-test-tenant", nil)
	require.NoError(t, err)
	// Intentionally not setting Authorization header.

	client := authTestClient()
	resp, err := client.Do(req)
	require.NoError(t, err, "request should complete")
	defer resp.Body.Close()

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode,
		"a request without a token must be refused with 401")
}

// TestE2E_AgentAuth_ForbiddenDenied verifies that a valid-but-unprivileged
// credential is denied a privileged operation with HTTP 403 Forbidden.
//
// The unprivileged principal is a fresh OAuth2 service-account registered with
// only the client_credentials grant. Its access token authenticates
// successfully (the OIDC provider signs it) but carries NO roles claim — the
// client_credentials grant attaches the app's scopes, not RBAC roles. The REST
// authz middleware (now wired via pkg/server/lifecycle_rest.go ->
// configureRESTAuthz) validates the token, builds a Subject with an empty role
// set, and the RBAC provider denies the orchestrator resource because a subject
// with no roles cannot satisfy any permission. The result is a deterministic
// 403 — distinct from the 401 an unauthenticated caller receives.
//
// This is the third leg of the auth matrix:
//   - no token            -> 401 (TestE2E_AgentAuth_UnauthorizedDenied)
//   - valid admin token   -> 200 (admin role grants *)
//   - valid bare token    -> 403 (this test)
func TestE2E_AgentAuth_ForbiddenDenied(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := authTestClient()
	tenantID := appTenantID(t)

	// Obtain a valid-but-unprivileged credential: a client_credentials token
	// for an app with no RBAC roles.
	creds := registerOAuth2App(ctx, t, appRegistrarClient(t), tenantID)
	accessToken := mintClientCredentialsToken(ctx, t, client, creds)

	// A protected, privileged orchestrator endpoint. spawn is a write action on
	// the orchestrator resource, which a roleless subject cannot perform.
	spawnReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		env.quicbaasURL+"/api/v1/orchestrator/sessions?tenant_id="+tenantID, nil)
	require.NoError(t, err, "build orchestrator sessions request")
	spawnReq.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := client.Do(spawnReq)
	require.NoError(t, err, "orchestrator request should complete")
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	// The credential is valid, so the request must NOT be rejected as
	// unauthenticated. It must be authorization-denied.
	require.NotEqualf(t, http.StatusUnauthorized, resp.StatusCode,
		"valid credential must authenticate (must not return 401), got status %d: %s",
		resp.StatusCode, string(body))
	require.Equalf(t, http.StatusForbidden, resp.StatusCode,
		"valid-but-unprivileged credential must be denied with 403, got status %d: %s",
		resp.StatusCode, string(body))
}
