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

//go:build integration
// +build integration

package iam_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// dcrRegisterPath is the RFC 7591 dynamic client registration endpoint.
const dcrRegisterPath = "/oauth2/register"

// dcrTokenScope is the scope list the SDK integration bootstrap requests
// (dataPlaneScopes in sdk/go/test/integration/auth_bootstrap_test.go),
// copied here so the client_credentials grant below asks for exactly what
// the SDK suite asks for when it bootstraps through the same chain.
const dcrTokenScope = "kv:get kv:put kv:delete kv:list " +
	"keys:get keys:list keys:create keys:delete " +
	"certs:read certs:list certs:generate certs:revoke " +
	"credentials:retrieve credentials:list credentials:store credentials:delete " +
	"tenants:read tenants:list tenants:create tenants:delete " +
	"transaction:execute timeseries:query timeseries:write " +
	"tenant_barrier:status tenant_barrier:init tenant_barrier:seal tenant_barrier:unseal " +
	"ceremony:status ceremony:initialize " +
	"scheduler:read scheduler:list scheduler:create scheduler:update " +
	"scheduler:delete scheduler:trigger scheduler:pause scheduler:resume " +
	"scheduler:cancel scheduler:history scheduler:status " +
	"objstore:get objstore:list objstore:put objstore:delete " +
	"orchestrator:status orchestrator:list orchestrator:spawn orchestrator:close " +
	"messaging:channel_read messaging:channel_list messaging:channel_create " +
	"messaging:channel_delete messaging:publish messaging:subscribe " +
	"parameters:read parameters:list parameters:write parameters:delete " +
	"dynamic_secrets:role_read dynamic_secrets:role_list dynamic_secrets:role_create " +
	"dynamic_secrets:role_delete dynamic_secrets:generate " +
	"project:read project:list project:create project:delete " +
	"ollama:health ollama:model_list ollama:embed"

// dcrRegistrationBody is the client_credentials registration request the SDK
// bootstrap sends, with a unique client name per test.
func dcrRegistrationBody() map[string]interface{} {
	return map[string]interface{}{
		"client_name":                "dcr-integration-" + generateUniqueTenantID(),
		"grant_types":                []string{"client_credentials"},
		"token_endpoint_auth_method": "client_secret_post",
		"scope":                      dcrTokenScope,
	}
}

// doFormPost POSTs an application/x-www-form-urlencoded body with no
// Authorization header and returns the status and response body.
func doFormPost(t *testing.T, cluster *testCluster, path string, form url.Values) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cluster.httpEndpoint+path,
		strings.NewReader(form.Encode()))
	require.NoError(t, err, "build POST %s", path)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := cluster.client.Do(req)
	require.NoError(t, err, "POST %s", path)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err, "read POST %s response", path)
	return resp.StatusCode, body
}

// TestDCR_InitialAccessTokenRegistersClient drives the SDK bootstrap chain
// against the real unified server: the PIV admin bearer is presented as the
// initial access token and registration returns a client; the client's
// scoped token request is refused with invalid_scope before any grant; the
// admin grants the registered scopes through the app-update route; and the
// client then gets a client_credentials access token. The grantor gate lets a
// caller grant only scopes it holds, so the granting admin first takes a
// test-only role carrying the granted scopes (test setup; the fixture admin's
// product roles are unchanged) and grants with a fresh bearer naming it.
func TestDCR_InitialAccessTokenRegistersClient(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()
	initialAccessToken := helpers.AuthPIV(t, cluster.httpEndpoint)

	status, body := doBearerRequest(t, cluster, http.MethodPost, dcrRegisterPath,
		initialAccessToken, dcrRegistrationBody())
	require.Equal(t, http.StatusCreated, status,
		"DCR with an initial access token must register the client: %s", body)

	var client struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	require.NoError(t, json.Unmarshal(body, &client), "decode DCR response: %s", body)
	require.NotEmpty(t, client.ClientID, "DCR response has no client_id: %s", body)
	require.NotEmpty(t, client.ClientSecret, "DCR response has no client_secret: %s", body)

	// Registration stores no grant: the token endpoint must refuse the
	// requested permissions until an administrator grants them.
	status, body = doFormPost(t, cluster, "/oauth2/token", dcrTokenForm(client.ClientID, client.ClientSecret))
	require.Equal(t, http.StatusBadRequest, status,
		"an ungranted DCR client must not get its requested scopes: %s", body)
	require.Contains(t, string(body), "invalid_scope",
		"the refusal of an ungranted DCR client must be invalid_scope: %s", body)

	// The initial-access-token holder grants the scopes through the admin
	// app-update route, where the grantor gate checks it holds them.
	grantorBearer := grantAdminDCRTestRole(t, cluster, initialAccessToken)
	status, body = doBearerRequest(t, cluster, http.MethodPut,
		"/api/v1/tenants/"+qrdbsdk.SystemTenantID+"/apps/"+client.ClientID, grantorBearer,
		map[string]interface{}{"scopes": strings.Fields(dcrTokenScope)})
	require.Equal(t, http.StatusOK, status,
		"the admin must be able to grant the DCR client its scopes: %s", body)

	status, body = doFormPost(t, cluster, "/oauth2/token", dcrTokenForm(client.ClientID, client.ClientSecret))
	require.Equal(t, http.StatusOK, status,
		"the registered client must get a client_credentials token: %s", body)

	var tok struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal(body, &tok), "decode token response: %s", body)
	require.NotEmpty(t, tok.AccessToken, "token response has no access_token: %s", body)
}

// grantAdminDCRTestRole is test setup for the DCR scope grant: it creates a
// test-only system-tenant role carrying the DCR client's scopes, binds it to
// the admin named by adminBearer, and returns a fresh (uncached) admin bearer
// whose roles include it. Bearer roles are captured at login, so the cached
// adminBearer does not carry the new role. Cleanup unbinds and deletes the
// role.
func grantAdminDCRTestRole(t *testing.T, cluster *testCluster, adminBearer string) string {
	t.Helper()

	userID := bearerSubject(t, adminBearer)
	roleID := "dcr-it-grantor-" + generateUniqueTenantID()
	rolesPath := "/api/v1/tenants/" + qrdbsdk.SystemTenantID + "/roles"
	bindingsPath := "/api/v1/tenants/" + qrdbsdk.SystemTenantID + "/users/" + userID + "/roles"

	status, body := doBearerRequest(t, cluster, http.MethodPost, rolesPath, adminBearer,
		map[string]interface{}{"id": roleID, "name": roleID, "permissions": strings.Fields(dcrTokenScope)})
	require.True(t, status >= 200 && status < 300,
		"create the DCR grantor test role %s: status %d: %s", roleID, status, body)

	status, body = doBearerRequest(t, cluster, http.MethodPost, bindingsPath, adminBearer,
		map[string]interface{}{"role_id": roleID})
	require.True(t, status >= 200 && status < 300,
		"bind the DCR grantor test role %s to user %s: status %d: %s", roleID, userID, status, body)

	t.Cleanup(func() {
		if st, b := doBearerRequest(t, cluster, http.MethodDelete, bindingsPath+"/"+roleID, adminBearer, nil); st < 200 || st >= 300 {
			t.Logf("cleanup: unbind DCR grantor test role %s: status %d: %s", roleID, st, b)
		}
		if st, b := doBearerRequest(t, cluster, http.MethodDelete, rolesPath+"/"+roleID, adminBearer, nil); st < 200 || st >= 300 {
			t.Logf("cleanup: delete DCR grantor test role %s: status %d: %s", roleID, st, b)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()
	session, err := helpers.AuthPIVFullSession(ctx, cluster.httpEndpoint, "", "", "")
	require.NoError(t, err, "fresh admin login after binding the DCR grantor test role")
	require.NotEmpty(t, session.AccessToken, "fresh admin login returned no access token")
	return session.AccessToken
}

// bearerSubject returns the sub claim (the decimal user ID) of a JWT bearer.
func bearerSubject(t *testing.T, bearer string) string {
	t.Helper()
	parts := strings.Split(bearer, ".")
	require.Len(t, parts, 3, "admin bearer is not a JWT")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err, "decode admin bearer payload")
	var claims struct {
		Sub string `json:"sub"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims), "unmarshal admin bearer claims")
	require.NotEmpty(t, claims.Sub, "admin bearer has no sub claim")
	return claims.Sub
}

// dcrTokenForm is the client_credentials form a DCR client posts for
// dcrTokenScope.
func dcrTokenForm(clientID, clientSecret string) url.Values {
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("scope", dcrTokenScope)
	return form
}

// TestDCR_RegistrationRequiresInitialAccessToken proves registration stays
// protected on the integration node: no bearer is refused with 401 by the
// route's authentication before the registration handler runs, so no client
// is created. The handler's own "initial access token is required" refusal is
// covered by the unit test TestDCRRegistration_RequiresInitialAccessToken in
// pkg/api/rest. A bearer that is not a real token is refused without creating
// a client.
func TestDCR_RegistrationRequiresInitialAccessToken(t *testing.T) {
	cluster := setupTestCluster(t)
	defer cluster.Close()

	status, body := doBearerRequest(t, cluster, http.MethodPost, dcrRegisterPath, "", dcrRegistrationBody())
	require.Equal(t, http.StatusUnauthorized, status,
		"DCR without an initial access token must be refused: %s", body)
	require.NotContains(t, string(body), "client_secret",
		"DCR without an initial access token must not create a client: %s", body)

	status, body = doBearerRequest(t, cluster, http.MethodPost, dcrRegisterPath,
		"not-a-real-token", dcrRegistrationBody())
	require.GreaterOrEqual(t, status, 400, "DCR with a garbage bearer must be refused: %s", body)
	require.Less(t, status, 500, "DCR with a garbage bearer must be a client error: %s", body)
	require.NotEqual(t, http.StatusNotFound, status,
		"DCR must be routed on the integration node: %s", body)
}
