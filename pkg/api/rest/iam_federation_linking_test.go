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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// The REST provider endpoints do not configure account linking: a register
// request that carries allow_linking or allowed_email_domains leaves linking
// off, and an update that names allowed_email_domains is refused.
func TestFederationProviderRESTCannotEnableLinking(t *testing.T) {
	t.Run("register", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		handler, _ := createFederationTestHandler(fedMgr)

		body := []byte(`{"name":"corp","type":"oidc","enabled":true,"client_id":"cid",` +
			`"allow_linking":true,"allowed_email_domains":["example.com"]}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant123/providers", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant123")
		req = req.WithContext(callerRouteContext(req.Context(), rctx))

		rec := httptest.NewRecorder()
		handler.RegisterProvider(rec, req)

		require.Equal(t, http.StatusCreated, rec.Code)
		stored, ok := fedMgr.providers["prov_corp"]
		require.True(t, ok, "provider is stored")
		assert.False(t, stored.AllowLinking, "REST must not enable linking")
		assert.Empty(t, stored.AllowedEmailDomains)
	})

	t.Run("update", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		fedMgr.providers["prov_corp"] = &iam.ExternalProvider{
			ID:       "prov_corp",
			TenantID: "tenant123",
			Name:     "corp",
			Type:     "oidc",
			Enabled:  true,
			ClientID: "cid",
			Created:  time.Now().UTC(),
			Updated:  time.Now().UTC(),
		}
		handler, _ := createFederationTestHandler(fedMgr)

		body := []byte(`{"allow_linking":true,"allowed_email_domains":["example.com"]}`)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant123/providers/prov_corp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant123")
		rctx.URLParams.Add("provider_id", "prov_corp")
		req = req.WithContext(callerRouteContext(req.Context(), rctx))

		rec := httptest.NewRecorder()
		handler.UpdateProvider(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code)
		stored := fedMgr.providers["prov_corp"]
		require.NotNil(t, stored)
		assert.False(t, stored.AllowLinking, "REST must not enable linking")
		assert.Empty(t, stored.AllowedEmailDomains)
	})
}

// A REST provider update cannot apply allowed_email_domains, so a body that
// names it is refused rather than answered 200 with the stored list kept.
func TestUpdateProvider_EmailDomainsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"a list":        `{"allowed_email_domains":["example.com"]}`,
		"an empty list": `{"allowed_email_domains":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			fedMgr := newMockFederationManager()
			fedMgr.providers["prov_corp"] = &iam.ExternalProvider{
				ID:                  "prov_corp",
				TenantID:            "tenant123",
				Name:                "corp",
				Type:                "oidc",
				Enabled:             true,
				ClientID:            "cid",
				AllowedEmailDomains: []string{"keep.example"},
				Created:             time.Now().UTC(),
				Updated:             time.Now().UTC(),
			}
			handler, _ := createFederationTestHandler(fedMgr)

			req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant123/providers/prov_corp", bytes.NewReader([]byte(body)))
			req.Header.Set("Content-Type", "application/json")
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("tenant_id", "tenant123")
			rctx.URLParams.Add("provider_id", "prov_corp")
			req = req.WithContext(callerRouteContext(req.Context(), rctx))

			rec := httptest.NewRecorder()
			handler.UpdateProvider(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			stored := fedMgr.providers["prov_corp"]
			require.NotNil(t, stored)
			assert.Equal(t, []string{"keep.example"}, stored.AllowedEmailDomains)
		})
	}
}
