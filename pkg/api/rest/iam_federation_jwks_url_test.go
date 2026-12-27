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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFederationProvider_JWKSURLRefused checks that register and update
// refuse a jwks_url that is not an absolute https URL with a host, without
// user information and without a fragment, before the manager is used.
func TestFederationProvider_JWKSURLRefused(t *testing.T) {
	refused := []string{
		"http://idp.example.com/jwks",
		"file:///etc/passwd",
		"//idp.example.com/jwks",
		"/jwks",
		"https:///jwks",
		"https://user:pw@idp.example.com/jwks",
		"https://idp.example.com/jwks#k",
		"https://idp.example.com/%zz",
	}
	for _, raw := range refused {
		t.Run(raw, func(t *testing.T) {
			t.Run("register", func(t *testing.T) {
				fedMgr := newMockFederationManager()
				handler, _ := createFederationTestHandler(fedMgr)

				rec := federationJWKSRequest(t, handler.RegisterProvider, http.MethodPost, "/api/v1/tenants/tenant123/providers", "", RegisterProviderOptions{
					Name:     "example",
					Type:     "oidc",
					Enabled:  true,
					ClientID: "example-client-id",
					Issuer:   "https://idp.example.com",
					JWKSURL:  raw,
				})

				assert.Equal(t, http.StatusBadRequest, rec.Code, "body: %s", rec.Body.String())
				assert.Contains(t, rec.Body.String(), "jwks_url must be an absolute https URL")
				assert.Empty(t, fedMgr.providers, "a refused register must store no provider")
			})

			t.Run("update", func(t *testing.T) {
				fedMgr := newMockFederationManager()
				stored := rebindRESTProvider()
				stored.JWKSURL = "https://idp.example.com/.well-known/jwks.json"
				fedMgr.providers[stored.ID] = stored
				handler, server := createFederationTestHandler(fedMgr)
				server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{grantRolesAssign: true})

				value := raw
				rec := httptest.NewRecorder()
				handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{JWKSURL: &value}))

				assert.Equal(t, http.StatusBadRequest, rec.Code, "body: %s", rec.Body.String())
				assert.Contains(t, rec.Body.String(), "jwks_url must be an absolute https URL")
				saved := fedMgr.providers[stored.ID]
				assert.Same(t, stored, saved, "a refused update must not be saved")
				assert.Equal(t, "https://idp.example.com/.well-known/jwks.json", saved.JWKSURL)
			})
		})
	}
}

// TestUpdateProvider_ClearJWKSURL checks that an empty jwks_url clears the
// pinned key set, and that an update which does not name jwks_url keeps it.
func TestUpdateProvider_ClearJWKSURL(t *testing.T) {
	const pinned = "https://idp.example.com/.well-known/jwks.json"

	t.Run("empty clears", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		stored := rebindRESTProvider()
		stored.JWKSURL = pinned
		fedMgr.providers[stored.ID] = stored
		handler, server := createFederationTestHandler(fedMgr)
		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{})

		empty := ""
		rec := httptest.NewRecorder()
		handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{JWKSURL: &empty}))

		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		saved := fedMgr.providers[stored.ID]
		require.NotNil(t, saved)
		assert.Empty(t, saved.JWKSURL, "an empty jwks_url must clear the pinned key set")
	})

	t.Run("name only keeps", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		stored := rebindRESTProvider()
		stored.JWKSURL = pinned
		fedMgr.providers[stored.ID] = stored
		handler, server := createFederationTestHandler(fedMgr)
		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{})

		name := "renamed"
		rec := httptest.NewRecorder()
		handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{Name: &name}))

		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		saved := fedMgr.providers[stored.ID]
		require.NotNil(t, saved)
		assert.Equal(t, "renamed", saved.Name)
		assert.Equal(t, pinned, saved.JWKSURL, "an update that does not name jwks_url must keep it")
	})
}

// TestUpdateProvider_JWKSURLRebindRequiresRolesAssign checks that changing
// the jwks_url of a provider with linked accounts takes roles:assign.
func TestUpdateProvider_JWKSURLRebindRequiresRolesAssign(t *testing.T) {
	const newJWKS = "https://idp.example.com/keys/v2/jwks.json"

	cases := []struct {
		name       string
		grant      bool
		wantStatus int
	}{
		{"without roles:assign", false, http.StatusForbidden},
		{"with roles:assign", true, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fedMgr := newMockFederationManager()
			stored := rebindRESTProvider()
			fedMgr.providers[stored.ID] = stored
			fedMgr.linkedProviders = map[string]bool{stored.ID: true}
			handler, server := createFederationTestHandler(fedMgr)
			authz := &roleAssignAuthorizer{grantRolesAssign: tc.grant}
			server.SetBarrierScopeAuthorizer(authz)

			value := newJWKS
			rec := httptest.NewRecorder()
			handler.UpdateProvider(rec, rebindUpdateRequest(t, UpdateProviderOptions{JWKSURL: &value}))

			assert.Equal(t, tc.wantStatus, rec.Code, "body: %s", rec.Body.String())
			assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant123"})
			saved := fedMgr.providers[stored.ID]
			require.NotNil(t, saved)
			if tc.wantStatus != http.StatusOK {
				assert.Same(t, stored, saved, "a refused update must not be saved")
				assert.Empty(t, saved.JWKSURL)
				return
			}
			assert.Equal(t, newJWKS, saved.JWKSURL)
		})
	}
}
