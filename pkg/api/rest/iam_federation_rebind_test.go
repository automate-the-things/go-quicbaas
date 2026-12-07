//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// rebindRESTProvider is the stored provider the REST rebind tests update.
func rebindRESTProvider() *iam.ExternalProvider {
	return &iam.ExternalProvider{
		ID:        "prov_idp",
		TenantID:  "tenant123",
		Name:      "idp",
		Type:      iam.ProviderTypeOIDC,
		Enabled:   true,
		ClientID:  "client",
		IssuerURL: "https://idp.example.com",
	}
}

// rebindUpdateRequest builds a PUT of body to the stored provider, made by an
// authenticated tenant123 caller.
func rebindUpdateRequest(t *testing.T, body UpdateProviderOptions) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/tenants/tenant123/providers/prov_idp", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant123")
	rctx.URLParams.Add("provider_id", "prov_idp")
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})
	return req.WithContext(callerRouteContext(ctx, rctx))
}

// TestUpdateProvider_RebindRequiresRolesAssign pins that a REST update
// changing what a role-granting or linked provider binds to takes
// roles:assign, and that a display-name change does not.
<<<<<<< HEAD
// A link-enabled provider's identity source cannot change over REST at all.
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
func TestUpdateProvider_RebindRequiresRolesAssign(t *testing.T) {
	issuer := "https://other.example.com"
	newName := "renamed"
	enabled := true
	repoint := UpdateProviderOptions{Issuer: &issuer}
	rename := UpdateProviderOptions{Name: &newName, Enabled: &enabled}

	flagged := func() *iam.ExternalProvider {
		p := rebindRESTProvider()
		p.AllowLinking = true
		return p
	}

	cases := []struct {
		name       string
		stored     *iam.ExternalProvider
		linked     bool
		grant      bool
		body       UpdateProviderOptions
		wantStatus int
	}{
		{"flagged re-point without roles:assign", flagged(), false, false, repoint, http.StatusForbidden},
<<<<<<< HEAD
=======
		// A flagged provider links accounts, and REST never changes the
		// identity source of a link-enabled provider, roles:assign or not.
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
		{"flagged re-point with roles:assign", flagged(), false, true, repoint, http.StatusForbidden},
		{"linked re-point without roles:assign", rebindRESTProvider(), true, false, repoint, http.StatusForbidden},
		{"linked re-point with roles:assign", rebindRESTProvider(), true, true, repoint, http.StatusOK},
		{"flagged display name only", flagged(), false, false, rename, http.StatusOK},
		{"unflagged unlinked re-point", rebindRESTProvider(), false, false, repoint, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fedMgr := newMockFederationManager()
			fedMgr.providers[tc.stored.ID] = tc.stored
			fedMgr.linkedProviders = map[string]bool{tc.stored.ID: tc.linked}
			handler, server := createFederationTestHandler(fedMgr)
			authz := &roleAssignAuthorizer{grantRolesAssign: tc.grant}
			server.SetBarrierScopeAuthorizer(authz)

			rec := httptest.NewRecorder()
			handler.UpdateProvider(rec, rebindUpdateRequest(t, tc.body))

			assert.Equal(t, tc.wantStatus, rec.Code, "body: %s", rec.Body.String())
			saved := fedMgr.providers[tc.stored.ID]
			if tc.wantStatus != http.StatusOK {
				assert.Same(t, tc.stored, saved, "a refused update must not be saved")
				assert.Equal(t, "https://idp.example.com", saved.IssuerURL)
				assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant123"})
<<<<<<< HEAD
				if tc.grant {
					assert.Contains(t, rec.Body.String(), "requires the federation linking permission", "REST refuses a link-enabled provider's identity-source change even with roles:assign")
				}
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
				return
			}
			if tc.body.Name != nil {
				assert.Empty(t, authz.made(), "a display-name change asks for nothing more")
			}
		})
	}
}

// TestUpdateProvider_RebindFailsClosed pins that the REST update is refused
// when the link question errors or the role decision cannot be made.
func TestUpdateProvider_RebindFailsClosed(t *testing.T) {
	issuer := "https://other.example.com"
	body := UpdateProviderOptions{Issuer: &issuer}

	t.Run("link lookup error", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		stored := rebindRESTProvider()
		fedMgr.providers[stored.ID] = stored
		fedMgr.hasLinksErr = errors.New("store unavailable")
		handler, server := createFederationTestHandler(fedMgr)
		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{grantRolesAssign: true})

		rec := httptest.NewRecorder()
		handler.UpdateProvider(rec, rebindUpdateRequest(t, body))

		assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
		assert.Same(t, stored, fedMgr.providers[stored.ID])
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		stored := rebindRESTProvider()
		fedMgr.providers[stored.ID] = stored
		fedMgr.linkedProviders = map[string]bool{stored.ID: true}
		handler, _ := createFederationTestHandler(fedMgr)

		rec := httptest.NewRecorder()
		handler.UpdateProvider(rec, rebindUpdateRequest(t, body))

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "body: %s", rec.Body.String())
		assert.Same(t, stored, fedMgr.providers[stored.ID])
	})
}
