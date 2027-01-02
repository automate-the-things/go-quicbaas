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
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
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
			handler.UpdateApp(w, appRequest(t, http.MethodPut, tt.body,
				map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

			mgr := handler.server.service.(*appMockService).manager
			app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
			require.NoError(t, err)
			tt.check(t, app)
		})
	}
}

// denyOne denies the one permission it names, as a policy does, and allows
// every other.
type denyOne string

func (d denyOne) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	if resource+":"+action == string(d) {
		return &qrdbsdk.ABACPolicyDeniedError{}
	}
	return nil
}

// TestUpdateApp_RoutePermissionIsAskedAgain proves the decision on the
// submitted scopes asks for the permission of the registered route too: a
// policy that denies it refuses the update, one on another permission does not.
func TestUpdateApp_RoutePermissionIsAskedAgain(t *testing.T) {
	perm, ok := frozenRoutePermissions["PUT /api/v1/tenants/{tenant_id}/apps/{client_id}"]
	require.True(t, ok)
	for denied, want := range map[denyOne]int{
		denyOne(perm.resource + ":" + perm.action): http.StatusForbidden,
		"tenants:delete": http.StatusOK,
	} {
		t.Run(string(denied), func(t *testing.T) {
			handler, cleanup := setupAppHandler(t)
			defer cleanup()
			clientID := registerUpdateTarget(t, handler)
			mgr := handler.server.service.(*appMockService).manager
			iam.WithGrantorAuthorizer(func() qrdbsdk.Authorizer { return denied })(mgr)

			req := appRequest(t, http.MethodPut, map[string]interface{}{"scopes": []string{"kv:read"}},
				map[string]string{"tenant_id": appsTenant, "client_id": clientID})
			ctx := rbactest.CallerContext(req.Context(), "alice", appsTenant, appsKVReaderRole)
			w := httptest.NewRecorder()
			handler.UpdateApp(w, req.WithContext(withRoutePermission(ctx, perm.resource, perm.action)))
			require.Equal(t, want, w.Code, "body: %s", w.Body.String())

			app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
			require.NoError(t, err)
			assert.Equal(t, want == http.StatusOK, len(app.Scopes) == 1, "scopes %v", app.Scopes)
		})
	}
}

// TestUpdateApp_WithoutRoutePermissionIsRefused proves an update that carries
// no route permission is refused and leaves the app unchanged, for a caller
// whose update is accepted with one.
func TestUpdateApp_WithoutRoutePermissionIsRefused(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)
	mgr := handler.server.service.(*appMockService).manager
	before, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPut, "/x", strings.NewReader(`{"name":"Renamed","scopes":["kv:read"]}`))
	req = withChiParams(req, map[string]string{"tenant_id": appsTenant, "client_id": clientID})
	req = req.WithContext(rbactest.CallerContext(req.Context(), "alice", appsTenant, appsKVReaderRole))
	w := httptest.NewRecorder()
	handler.UpdateApp(w, req)
	require.Equal(t, http.StatusInternalServerError, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "route permission not available")

	after, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// permissionRecorder allows every decision and records what it was asked for.
type permissionRecorder struct{ asked []string }

func (p *permissionRecorder) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	p.asked = append(p.asked, resource+":"+action)
	return nil
}

// TestUpdateApp_RealRouteCarriesItsPermission mounts the update route of the
// production table as the unified server does and proves the app manager asks
// for the permission that route is registered with, tenants:create.
func TestUpdateApp_RealRouteCarriesItsPermission(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID := registerUpdateTarget(t, handler)
	mgr := handler.server.service.(*appMockService).manager
	recorder := &permissionRecorder{}
	iam.WithGrantorAuthorizer(func() qrdbsdk.Authorizer { return recorder })(mgr)

	router := chi.NewRouter()
	mounted := 0
	for _, spec := range Routes() {
		if spec.Method == http.MethodPut && spec.Pattern == "/api/v1/tenants/{tenant_id}/apps/{client_id}" {
			router.Method(spec.Method, spec.Pattern, handler.server.BindRoute(spec))
			mounted++
		}
	}
	require.Equal(t, 1, mounted, "the update route in the production table")

	req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/"+appsTenant+"/apps/"+clientID,
		strings.NewReader(`{"scopes":["kv:read"]}`))
	req = req.WithContext(rbactest.CallerContext(req.Context(), "alice", appsTenant, appsKVReaderRole))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, recorder.asked, "tenants:create")

	app, err := mgr.GetAppInTenant(context.Background(), appsTenant, clientID)
	require.NoError(t, err)
	assert.Equal(t, []string{"kv:read"}, app.Scopes)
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
		handler.UpdateApp(w, appRequest(t, http.MethodPut, body, params))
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
	assert.Contains(t, w.Body.String(), "the application would hold a scope the caller does not hold: kv:write")
}

// TestRotateAppSecret_NeedsTheAppScopes proves a caller cannot obtain the
// secret of an application holding a permission it lacks: the rotation answers
// 403 without a secret and the old secret stays valid.
func TestRotateAppSecret_NeedsTheAppScopes(t *testing.T) {
	for name, tc := range map[string]struct {
		appScope string
		want     int
	}{
		"scope the caller lacks": {"kv:write", http.StatusForbidden},
		"scope the caller holds": {"kv:read", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			handler, cleanup := setupAppHandler(t)
			t.Cleanup(cleanup)
			clientID := registerUpdateTarget(t, handler)
			mgr := handler.server.service.(*appMockService).manager
			_, err := mgr.GrantScopes(context.Background(), appsTenant, clientID, []string{tc.appScope})
			require.NoError(t, err)

			req := appRequest(t, http.MethodPost, nil, map[string]string{"tenant_id": appsTenant, "client_id": clientID})
			req = req.WithContext(rbactest.CallerContext(req.Context(), "alice", appsTenant, appsKVReaderRole))
			w := httptest.NewRecorder()
			handler.RotateSecret(w, req)
			require.Equal(t, tc.want, w.Code, "body: %s", w.Body.String())

			var body map[string]interface{}
			require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
			if tc.want != http.StatusOK {
				assert.NotContains(t, body, "client_secret")
				return
			}
			_, err = mgr.ValidateClient(context.Background(), clientID, body["client_secret"].(string))
			assert.NoError(t, err, "the returned secret must be valid")
		})
	}
}
