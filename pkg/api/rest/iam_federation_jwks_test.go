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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// federationJWKSRequest drives one federation provider handler with the
// tenant (and, when set, provider) route parameters and returns the recorder.
func federationJWKSRequest(t *testing.T, handle http.HandlerFunc, method, target, providerID string, body any) *httptest.ResponseRecorder {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant123")
	if providerID != "" {
		rctx.URLParams.Add("provider_id", providerID)
	}
	req = req.WithContext(callerRouteContext(req.Context(), rctx))

	rec := httptest.NewRecorder()
	handle(rec, req)
	return rec
}

// TestFederationProvider_JWKSURLRoundTrip registers a provider with a JWKS
// URL, reads it back through get and list, updates the JWKS URL and reads
// it back again.
func TestFederationProvider_JWKSURLRoundTrip(t *testing.T) {
	const (
		registeredJWKS = "https://idp.example.com/.well-known/jwks.json"
		updatedJWKS    = "https://idp.example.com/keys/v2/jwks.json"
		base           = "/api/v1/tenants/tenant123/providers"
	)

	fedMgr := newMockFederationManager()
	handler, _ := createFederationTestHandler(fedMgr)

	rec := federationJWKSRequest(t, handler.RegisterProvider, http.MethodPost, base, "", RegisterProviderOptions{
		Name:     "example",
		Type:     "oidc",
		Enabled:  true,
		ClientID: "example-client-id",
		Issuer:   "https://idp.example.com",
		JWKSURL:  registeredJWKS,
		Scopes:   []string{"openid", "email"},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var created FederatedProvider
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	assert.Equal(t, registeredJWKS, created.JWKSURL)

	readBack := func(want string) {
		t.Helper()

		rec := federationJWKSRequest(t, handler.GetProvider, http.MethodGet, base+"/"+created.ID, created.ID, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got FederatedProvider
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.Equal(t, created.ID, got.ID)
		assert.Equal(t, want, got.JWKSURL, "get must return the stored JWKS URL")

		var fields map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &fields))
		assert.Equal(t, want, fields["jwks_url"], "get must answer the jwks_url key")

		rec = federationJWKSRequest(t, handler.ListProviders, http.MethodGet, base, "", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"jwks_url":"`+want+`"`, "list must return the stored JWKS URL")
	}

	readBack(registeredJWKS)

	newJWKS := updatedJWKS
	rec = federationJWKSRequest(t, handler.UpdateProvider, http.MethodPut, base+"/"+created.ID, created.ID, UpdateProviderOptions{
		JWKSURL: &newJWKS,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	readBack(updatedJWKS)
}
