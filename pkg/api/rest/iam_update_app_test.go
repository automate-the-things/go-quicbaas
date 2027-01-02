//go:build rest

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

package rest

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/appcredtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/rbactest"
)

// registerUpdateTarget registers an app in appsTenant and returns its client ID.
func registerUpdateTarget(t *testing.T, handler *IAMHandler) string {
	t.Helper()
	w := httptest.NewRecorder()
	handler.RegisterApp(w, appRequest(t, http.MethodPost, map[string]interface{}{
		"name":          "Update Target",
		"redirect_uris": []string{"https://app.example/callback"},
		"grant_types":   []string{"authorization_code"},
	}, map[string]string{"tenant_id": appsTenant}))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	var app map[string]interface{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&app))
	clientID, ok := app["client_id"].(string)
	require.True(t, ok)
	return clientID
}

// credentialRequest is an app update by a caller that may change a client's
// credential.
func credentialRequest(t *testing.T, body map[string]interface{}, params map[string]string) *http.Request {
	t.Helper()
	req := appRequest(t, http.MethodPut, body, params)
	return req.WithContext(rbactest.CallerContext(req.Context(), "alice", appsTenant, appsCredentialRole))
}

// TestUpdateApp_CredentialChangeNeedsTheGrant: a caller without the
// credential grant is answered 403 and the client keeps its method.
func TestUpdateApp_CredentialChangeNeedsTheGrant(t *testing.T) {
	w, app := grantorUpdate(t, map[string]interface{}{"token_endpoint_auth_method": "client_secret_post"}, appsKVReaderRole)
	require.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, iam.AuthMethodClientSecretBasic, app.TokenEndpointAuthMethod)
}

// TestUpdateApp_CredentialChangeTakesTenantsCreate: a change of how a client
// logs in reaches the app for a caller that holds tenants:create, and is
// answered 403 for one that holds only apps:update and tenants:update.
func TestUpdateApp_CredentialChangeTakesTenantsCreate(t *testing.T) {
	for _, change := range appcredtest.Changes(t) {
		for role, allowed := range map[string]bool{appcredtest.AllowedRole: true, appcredtest.RefusedRole: false} {
			t.Run(change.Field+"/"+role, func(t *testing.T) {
				handler, cleanup := setupAppHandler(t)
				defer cleanup()
				client := appcredtest.New(t)
				handler.server.service.(*appMockService).manager = client.Apps
				before := client.Stored(t)

				req := appRequest(t, http.MethodPut, map[string]interface{}{change.Field: change.Value},
					map[string]string{"tenant_id": appcredtest.Tenant, "client_id": client.ClientID})
				w := httptest.NewRecorder()
				handler.UpdateApp(w, req.WithContext(appcredtest.Caller(req.Context(), role)))

				if allowed {
					require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
					assert.Equal(t, change.Value, change.Read(client.Stored(t)))
					return
				}
				require.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
				assert.Equal(t, before, client.Stored(t), "a refused update must not land")
			})
		}
	}
}

// TestUpdateApp_StoredFieldReachesApp sends each stored field on its own and
// reads the app back from the manager to prove the field was applied.
func TestUpdateApp_StoredFieldReachesApp(t *testing.T) {
	sum := sha256.Sum256([]byte("client certificate"))
	thumbprint := base64.RawURLEncoding.EncodeToString(sum[:])

	tests := []struct {
		name  string
		body  map[string]interface{}
		check func(*testing.T, *iam.Application)
	}{
		{"name", map[string]interface{}{"name": "Renamed"}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, "Renamed", a.Name)
		}},
		{"redirect_uris", map[string]interface{}{"redirect_uris": []string{"https://app.example/new"}}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, []string{"https://app.example/new"}, a.RedirectURIs)
		}},
		{"resource_prefix", map[string]interface{}{"resource_prefix": "orders/"}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, "orders/", a.ResourcePrefix)
		}},
		{"default_audience", map[string]interface{}{"default_audience": "api://orders"}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, "api://orders", a.DefaultAudience)
		}},
		{"grant_types", map[string]interface{}{"grant_types": []string{"client_credentials"}}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, []string{"client_credentials"}, a.GrantTypes)
		}},
		{"response_types", map[string]interface{}{"response_types": []string{"code"}}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, []string{"code"}, a.ResponseTypes)
		}},
		{"token_endpoint_auth_method", map[string]interface{}{"token_endpoint_auth_method": "client_secret_post"}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, "client_secret_post", a.TokenEndpointAuthMethod)
		}},
		{"mtls_cert_thumbprint", map[string]interface{}{"mtls_cert_thumbprint": thumbprint}, func(t *testing.T, a *iam.Application) {
			assert.Equal(t, thumbprint, a.MTLSCertThumbprint)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, cleanup := setupAppHandler(t)
			defer cleanup()
			clientID := registerUpdateTarget(t, handler)

			w := httptest.NewRecorder()
			handler.UpdateApp(w, credentialRequest(t, tt.body,
				map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

			mgr := handler.server.service.(*appMockService).manager
			app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
			require.NoError(t, err)
			tt.check(t, app)
		})
	}
}

// TestUpdateApp_UnstoredFieldIsRefused proves a field the app cannot store is
// refused with 400 and leaves the app unchanged, rather than being dropped.
func TestUpdateApp_UnstoredFieldIsRefused(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)

	w := httptest.NewRecorder()
	handler.UpdateApp(w, appRequest(t, http.MethodPut, map[string]interface{}{
		"name":     "Renamed",
		"logo_uri": "https://app.example/logo.png",
	}, map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "does not store")

	mgr := handler.server.service.(*appMockService).manager
	app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	assert.Equal(t, "Update Target", app.Name)
}

// TestUpdateApp_UnsupportedGrantIsBadRequest proves an unsupported grant type
// is a client error (400), not an internal one, and leaves the grants unchanged.
func TestUpdateApp_UnsupportedGrantIsBadRequest(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)

	w := httptest.NewRecorder()
	handler.UpdateApp(w, appRequest(t, http.MethodPut, map[string]interface{}{
		"grant_types": []string{"password"},
	}, map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())

	mgr := handler.server.service.(*appMockService).manager
	app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	assert.Equal(t, []string{"authorization_code"}, app.GrantTypes)
}

// TestUpdateApp_UnsupportedResponseTypeIsBadRequest: a response type outside
// response_types_supported is refused with 400 and the app keeps its own.
func TestUpdateApp_UnsupportedResponseTypeIsBadRequest(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)

	w := httptest.NewRecorder()
	handler.UpdateApp(w, appRequest(t, http.MethodPut, map[string]interface{}{
		"response_types": []string{"code", "id_token"},
	}, map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())

	mgr := handler.server.service.(*appMockService).manager
	app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	assert.Equal(t, []string{"code"}, app.ResponseTypes)
}

// TestUpdateApp_AuthMethodBackToClientSecretBasic proves an app moved to
// client_secret_post moves back to client_secret_basic, an update that omits
// the method leaves it unchanged, and an unknown method is refused without
// touching the stored one (#1473).
func TestUpdateApp_AuthMethodBackToClientSecretBasic(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)
	params := map[string]string{"tenant_id": appsTenant, "client_id": clientID}
	mgr := handler.server.service.(*appMockService).manager

	update := func(body map[string]interface{}, wantCode int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.UpdateApp(w, credentialRequest(t, body, params))
		require.Equal(t, wantCode, w.Code, "body: %s", w.Body.String())
		app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
		require.NoError(t, err)
		return app.TokenEndpointAuthMethod
	}

	assert.Equal(t, iam.AuthMethodClientSecretPost,
		update(map[string]interface{}{"token_endpoint_auth_method": "client_secret_post"}, http.StatusOK))
	assert.Equal(t, iam.AuthMethodClientSecretBasic,
		update(map[string]interface{}{"token_endpoint_auth_method": "client_secret_basic"}, http.StatusOK))
	assert.Equal(t, iam.AuthMethodClientSecretBasic,
		update(map[string]interface{}{"name": "Renamed"}, http.StatusOK), "an omitted method must stay unchanged")
	assert.Equal(t, iam.AuthMethodClientSecretBasic,
		update(map[string]interface{}{"token_endpoint_auth_method": "client_secret_magic"}, http.StatusBadRequest))
}

// TestRegisterApp_TokenEndpointAuthMethod proves the REST register body
// carries the method: client_secret_post reads back through GetApp, an
// omitted method reads back as client_secret_basic, and an unsupported one
// is refused with 400 (#1473).
func TestRegisterApp_TokenEndpointAuthMethod(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()

	register := func(method string, wantCode int) map[string]interface{} {
		t.Helper()
		body := map[string]interface{}{
			"name":          "Method Target",
			"redirect_uris": []string{"https://app.example/callback"},
			"grant_types":   []string{"authorization_code"},
		}
		if method != "" {
			body["token_endpoint_auth_method"] = method
		}
		w := httptest.NewRecorder()
		handler.RegisterApp(w, appRequest(t, http.MethodPost, body, map[string]string{"tenant_id": appsTenant}))
		require.Equal(t, wantCode, w.Code, "body: %s", w.Body.String())
		var app map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&app))
		return app
	}
	readBack := func(clientID string) interface{} {
		t.Helper()
		w := httptest.NewRecorder()
		handler.GetApp(w, appRequest(t, http.MethodGet, nil, map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var app map[string]interface{}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&app))
		return app["token_endpoint_auth_method"]
	}

	posted := register("client_secret_post", http.StatusCreated)
	assert.Equal(t, "client_secret_post", readBack(posted["client_id"].(string)))
	omitted := register("", http.StatusCreated)
	assert.Equal(t, "client_secret_basic", readBack(omitted["client_id"].(string)))
	register("client_secret_magic", http.StatusBadRequest)
}

// grantorUpdate PUTs body to the app as a caller holding roles and returns
// the response with the stored app.
func grantorUpdate(t *testing.T, body map[string]interface{}, roles ...string) (*httptest.ResponseRecorder, *iam.Application) {
	t.Helper()
	handler, cleanup := setupAppHandler(t)
	t.Cleanup(cleanup)
	clientID := registerUpdateTarget(t, handler)

	req := appRequest(t, http.MethodPut, body, map[string]string{"tenant_id": appsTenant, "client_id": clientID})
	req = req.WithContext(rbactest.CallerContext(req.Context(), "alice", appsTenant, roles...))
	w := httptest.NewRecorder()
	handler.UpdateApp(w, req)

	mgr := handler.server.service.(*appMockService).manager
	app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	return w, app
}

func TestUpdateApp_GrantableScopesLand(t *testing.T) {
	w, app := grantorUpdate(t, map[string]interface{}{
		"name":   "Renamed",
		"scopes": []string{"kv:read", "openid"},
	}, appsKVReaderRole)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "Renamed", app.Name)
	assert.Equal(t, []string{"kv:read", "openid"}, app.Scopes)
}

func TestUpdateApp_UngrantableScopeIsForbidden(t *testing.T) {
	w, app := grantorUpdate(t, map[string]interface{}{
		"name":   "Renamed",
		"scopes": []string{"kv:read", "kv:write"},
	}, appsKVReaderRole)
	require.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "Update Target", app.Name)
	assert.Empty(t, app.Scopes)
}

// TestUpdateApp_UngrantableScopeRefusalNamesTheScope: the 403 names the first
// scope the caller does not hold. The scope is the caller's own input, so
// naming it discloses nothing.
func TestUpdateApp_UngrantableScopeRefusalNamesTheScope(t *testing.T) {
	w, _ := grantorUpdate(t, map[string]interface{}{
		"scopes": []string{"kv:read", "kv:write"},
	}, appsKVReaderRole)
	require.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "application update grants a scope the caller does not hold: kv:write")
}
