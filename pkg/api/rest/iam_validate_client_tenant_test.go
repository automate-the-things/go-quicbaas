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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// validateClientAs posts body to the validate-client handler as a caller of
// tenantID.
func validateClientAs(t *testing.T, handler *IAMHandler, tenantID string, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ValidateClient(w, appRequest(t, http.MethodPost, body, map[string]string{"tenant_id": tenantID}))
	return w
}

// registerAppIn registers an app in tenantID and returns its ID and secret.
func registerAppIn(t *testing.T, handler *IAMHandler, tenantID string) (clientID, secret string) {
	t.Helper()
	w := httptest.NewRecorder()
	handler.RegisterApp(w, appRequest(t, http.MethodPost, map[string]interface{}{
		"name": "app of " + tenantID, "redirect_uris": []string{"https://app.example/callback"},
	}, map[string]string{"tenant_id": tenantID}))
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	return appCredentials(t, w)
}

func appCredentials(t *testing.T, w *httptest.ResponseRecorder) (clientID, secret string) {
	t.Helper()
	var app struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &app))
	require.NotEmpty(t, app.ClientSecret)
	return app.ClientID, app.ClientSecret
}

func TestValidateClient_FollowsRotation(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID, replaced := registerAppIn(t, handler, appsTenant)
	require.Equal(t, http.StatusOK, validateClientAs(t, handler, appsTenant,
		map[string]string{"client_id": clientID, "client_secret": replaced}).Code)

	w := httptest.NewRecorder()
	handler.RotateSecret(w, appRequest(t, http.MethodPost, nil, map[string]string{"tenant_id": appsTenant, "client_id": clientID}))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	_, current := appCredentials(t, w)

	w = validateClientAs(t, handler, appsTenant, map[string]string{"client_id": clientID, "client_secret": current})
	assert.Equal(t, http.StatusOK, w.Code, "the new secret: %s", w.Body.String())
	assert.JSONEq(t, `{"valid":true}`, w.Body.String())
	w = validateClientAs(t, handler, appsTenant, map[string]string{"client_id": clientID, "client_secret": replaced})
	assert.Equal(t, http.StatusUnauthorized, w.Code, "the replaced secret: %s", w.Body.String())
}

// TestValidateClient_RefusalsAreOneAnswer proves nothing in the answer tells a
// wrong secret, an unknown client and another tenant's client apart.
func TestValidateClient_RefusalsAreOneAnswer(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID, secret := registerAppIn(t, handler, appsTenant)
	foreignID, foreignSecret := registerAppIn(t, handler, otherAppsTenant)

	for name, body := range map[string]map[string]string{
		"wrong secret":             {"client_id": clientID, "client_secret": "sk_guess"},
		"unknown client":           {"client_id": "app_absent", "client_secret": secret},
		"client of another tenant": {"client_id": foreignID, "client_secret": foreignSecret},
		"own tenant named":         {"tenant_id": appsTenant, "client_id": foreignID, "client_secret": foreignSecret},
	} {
		t.Run(name, func(t *testing.T) {
			w := validateClientAs(t, handler, appsTenant, body)
			assert.Equal(t, http.StatusUnauthorized, w.Code)
			// The SDK's REST transport reads this body as "not valid".
			var answer IAMAPIError
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), "body: %s", w.Body.String())
			assert.Equal(t, *NewIAMAPIError(ErrInvalidClient, "invalid client credentials"), answer)
		})
	}
}

func TestValidateClient_NamingAnotherTenantIsForbidden(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	foreignID, foreignSecret := registerAppIn(t, handler, otherAppsTenant)

	w := validateClientAs(t, handler, appsTenant,
		map[string]string{"tenant_id": otherAppsTenant, "client_id": foreignID, "client_secret": foreignSecret})
	assert.Equal(t, http.StatusForbidden, w.Code, "body: %s", w.Body.String())
}

// TestValidateClient_SystemCaller proves a system caller that names no tenant
// checks the clients of the system tenant only, and one that names a tenant
// without a route permission to authorize there is refused.
func TestValidateClient_SystemCaller(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID, secret := registerAppIn(t, handler, appsTenant)
	own, err := handler.server.service.(*appMockService).manager.RegisterApp(context.Background(), tenantctx.SystemTenantID,
		iam.RegisterAppOptions{Name: "app of the system tenant", RedirectURIs: []string{"https://app.example/callback"}})
	require.NoError(t, err)
	check := func(body map[string]string) (int, IAMAPIError) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		handler.ValidateClient(w, systemRequest(http.MethodPost, "/x", bytes.NewReader(raw)))
		var answer IAMAPIError
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer), "body: %s", w.Body.String())
		return w.Code, answer
	}

	code, answer := check(map[string]string{"client_id": clientID, "client_secret": secret})
	assert.Equal(t, http.StatusUnauthorized, code, "a client of a tenant the request does not name")
	assert.Equal(t, string(ErrInvalidClient), answer.Error)
	code, _ = check(map[string]string{"client_id": clientID, "client_secret": "sk_guess"})
	assert.Equal(t, http.StatusUnauthorized, code)

	code, _ = check(map[string]string{"client_id": own.ClientID, "client_secret": own.ClientSecret})
	assert.Equal(t, http.StatusOK, code, "a client of the system tenant")
	code, _ = check(map[string]string{"client_id": own.ClientID, "client_secret": "sk_guess"})
	assert.Equal(t, http.StatusUnauthorized, code)

	code, _ = check(map[string]string{"tenant_id": appsTenant, "client_id": clientID, "client_secret": secret})
	assert.Equal(t, http.StatusForbidden, code, "a named tenant that denies the caller")
}

// tenantsReadRecorder is a node authorizer double: it records the decision it
// was asked for and answers with err.
type tenantsReadRecorder struct {
	asked []string
	err   error
}

func (a *tenantsReadRecorder) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.asked = append(a.asked, identity.Subject+" "+resource+":"+action+" in "+tenant)
	return a.err
}

// TestValidateClient_SystemCallerIsAuthorizedInTheNamedTenant proves a system
// caller that names a tenant is asked for the route's permission in that
// tenant: a denial is the answer, whatever the pair, and an allow gives the
// verdict on that tenant's client.
func TestValidateClient_SystemCallerIsAuthorizedInTheNamedTenant(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	clientID, secret := registerAppIn(t, handler, appsTenant)
	foreignID, foreignSecret := registerAppIn(t, handler, otherAppsTenant)

	for name, tt := range map[string]struct {
		clientID, secret string
		decision         error
		want             int
	}{
		"allowed, right secret":             {clientID, secret, nil, http.StatusOK},
		"allowed, wrong secret":             {clientID, "sk_guess", nil, http.StatusUnauthorized},
		"allowed, client of another tenant": {foreignID, foreignSecret, nil, http.StatusUnauthorized},
		"denied, right secret":              {clientID, secret, &ForbiddenError{Reason: "denied"}, http.StatusForbidden},
		"denied, wrong secret":              {clientID, "sk_guess", &ForbiddenError{Reason: "denied"}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			authorizer := &tenantsReadRecorder{err: tt.decision}
			handler.server.barrierScopeAuthz = authorizer
			raw, err := json.Marshal(map[string]string{"tenant_id": appsTenant, "client_id": tt.clientID, "client_secret": tt.secret})
			require.NoError(t, err)
			r := systemRequest(http.MethodPost, "/x", bytes.NewReader(raw))
			ctx := qrdbsdk.WithIdentity(r.Context(), &qrdbsdk.Identity{Subject: "operator", TenantID: qrdbsdk.SystemTenantID})
			w := httptest.NewRecorder()
			handler.ValidateClient(w, r.WithContext(withRoutePermission(ctx, "tenants", "read")))

			assert.Equal(t, tt.want, w.Code, "body: %s", w.Body.String())
			assert.Equal(t, []string{"operator tenants:read in " + appsTenant}, authorizer.asked)
			if tt.want == http.StatusOK {
				assert.JSONEq(t, `{"valid":true}`, w.Body.String())
			}
		})
	}
}

// outageMemKV answers every read with a backend failure.
type outageMemKV struct{ *introspectMemKV }

func (outageMemKV) Get(context.Context, string) ([]byte, error) {
	return nil, &errors.QBError{Code: errors.ErrInternal, Op: "mock.get"}
}

func TestValidateClient_OutageIsNotUnauthorized(t *testing.T) {
	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	handler.server.service.(*appMockService).manager = iam.NewAppManager(
		iam.NewBackendStorage(outageMemKV{newIntrospectMemKV()}), nil)

	w := validateClientAs(t, handler, appsTenant, map[string]string{"client_id": "app_any", "client_secret": "sk_do_not_repeat"})
	assert.GreaterOrEqual(t, w.Code, http.StatusInternalServerError, "body: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "sk_do_not_repeat")
}
