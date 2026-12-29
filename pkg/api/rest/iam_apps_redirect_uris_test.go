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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegisterApp_RedirectURIsFollowTheGrantTypes proves a register needs a
// redirect URI only when the application's grant types use one, and that a
// refused register stores no application.
func TestRegisterApp_RedirectURIsFollowTheGrantTypes(t *testing.T) {
	const missingRedirectURI = "at least one redirect URI is required"

	handler, cleanup := setupAppHandler(t)
	defer cleanup()
	tenantParams := map[string]string{"tenant_id": appsTenant}

	type appBody struct {
		Name       string   `json:"name"`
		ClientID   string   `json:"client_id"`
		GrantTypes []string `json:"grant_types"`
	}

	register := func(t *testing.T, body map[string]interface{}) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.RegisterApp(w, appRequest(t, http.MethodPost, body, tenantParams))
		return w
	}

	listedNames := func(t *testing.T) []string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ListApps(w, appRequest(t, http.MethodGet, nil, tenantParams))
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var list struct {
			Applications []appBody `json:"applications"`
		}
		require.NoError(t, json.NewDecoder(w.Body).Decode(&list))
		names := make([]string, 0, len(list.Applications))
		for _, app := range list.Applications {
			names = append(names, app.Name)
		}
		return names
	}

	t.Run("client_credentials without redirect_uris", func(t *testing.T) {
		w := register(t, map[string]interface{}{
			"name":        t.Name(),
			"grant_types": []string{"client_credentials"},
		})
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
		var created appBody
		require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
		require.NotEmpty(t, created.ClientID)

		got := httptest.NewRecorder()
		handler.GetApp(got, appRequest(t, http.MethodGet, nil,
			map[string]string{"tenant_id": appsTenant, "client_id": created.ClientID}))
		require.Equal(t, http.StatusOK, got.Code, "body: %s", got.Body.String())
		var stored appBody
		require.NoError(t, json.NewDecoder(got.Body).Decode(&stored))
		assert.Equal(t, []string{"client_credentials"}, stored.GrantTypes)
		// The refusals below rely on the list naming the stored applications.
		assert.Contains(t, listedNames(t), t.Name())
	})

	t.Run("client_credentials with empty redirect_uris", func(t *testing.T) {
		w := register(t, map[string]interface{}{
			"name":          t.Name(),
			"grant_types":   []string{"client_credentials"},
			"redirect_uris": []string{},
		})
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	})

	refusals := []struct {
		name   string
		fields map[string]interface{}
		text   string
	}{
		{
			name:   "authorization_code without redirect_uris",
			fields: map[string]interface{}{"grant_types": []string{"authorization_code"}},
			text:   missingRedirectURI,
		},
		{
			name:   "client_credentials and authorization_code without redirect_uris",
			fields: map[string]interface{}{"grant_types": []string{"client_credentials", "authorization_code"}},
			text:   missingRedirectURI,
		},
		{
			name:   "no grant_types and no redirect_uris",
			fields: map[string]interface{}{},
			text:   missingRedirectURI,
		},
		{
			name: "authorization_code with a fragment in the redirect URI",
			fields: map[string]interface{}{
				"grant_types":   []string{"authorization_code"},
				"redirect_uris": []string{"https://app.example/cb#x"},
			},
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			tc.fields["name"] = t.Name()
			w := register(t, tc.fields)
			assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
			assert.Contains(t, w.Body.String(), tc.text)
			assert.NotContains(t, listedNames(t), t.Name())
		})
	}
}
