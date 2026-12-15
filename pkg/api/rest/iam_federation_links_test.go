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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// realFederationService serves a real federation manager to the handler.
type realFederationService struct {
	*mockServiceWithFederation
	mgr iam.FederationManager
}

func (s *realFederationService) GetFederationManager(context.Context) (iam.FederationManager, error) {
	return s.mgr, nil
}

// failingProviderLinks is a link store whose provider-wide lookup fails.
type failingProviderLinks struct {
	*iam.MemoryFederationStorage
}

func (failingProviderLinks) HasLinksForProvider(context.Context, string, string) (bool, error) {
	return false, errors.New("store unavailable")
}

// newProviderDeleteHandler builds a handler over a real federation manager
// holding provider prov_idp in tenant123, linked to an account when linked is
// set.
func newProviderDeleteHandler(t *testing.T, links iam.FederationStorage, linked bool) (*IAMHandler, *Server, *iam.MemoryProviderStorage) {
	t.Helper()
	ctx := context.Background()
	providers := iam.NewMemoryProviderStorage()
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(providers),
		iam.WithLinkStorage(links),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	require.NoError(t, providers.CreateProvider(ctx, rebindRESTProvider()))
	if linked {
		require.NoError(t, links.CreateLink(ctx, &iam.FederatedIdentity{
			ID: "link-1", UserID: 501, TenantID: "tenant123", ProviderID: "prov_idp", ExternalID: "ext-1", LastLogin: time.Now(),
		}))
	}
	server := &Server{service: &realFederationService{
		mockServiceWithFederation: &mockServiceWithFederation{auditLogger: &mockAuditLogger{}},
		mgr:                       mgr,
	}}
	return NewIAMHandler(IAMHandlerDependencies{Server: server}), server, providers
}

// providerDeleteRequest builds a DELETE of provider prov_idp made by an
// authenticated tenant123 caller.
func providerDeleteRequest() *http.Request {
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/tenants/tenant123/providers/prov_idp", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant123")
	rctx.URLParams.Add("provider_id", "prov_idp")
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})
	return req.WithContext(callerRouteContext(ctx, rctx))
}

// providerKept reports whether provider prov_idp is still stored.
func providerKept(providers *iam.MemoryProviderStorage) bool {
	_, err := providers.GetProvider(context.Background(), "tenant123", "prov_idp")
	return err == nil
}

// TestDeleteProvider_WithLinksRequiresRolesAssign pins that a REST delete of
// a provider with linked accounts takes roles:assign, decided by the
// federation manager, and that a delete of a provider without links asks for
// nothing more.
func TestDeleteProvider_WithLinksRequiresRolesAssign(t *testing.T) {
	cases := []struct {
		name       string
		linked     bool
		grant      bool
		wantStatus int
	}{
		{"linked without roles:assign", true, false, http.StatusForbidden},
		{"linked with roles:assign", true, true, http.StatusNoContent},
		{"unlinked", false, false, http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler, server, providers := newProviderDeleteHandler(t, iam.NewMemoryFederationStorage(), tc.linked)
			authz := &roleAssignAuthorizer{grantRolesAssign: tc.grant}
			server.SetBarrierScopeAuthorizer(authz)

			rec := httptest.NewRecorder()
			handler.DeleteProvider(rec, providerDeleteRequest())

			assert.Equal(t, tc.wantStatus, rec.Code, "body: %s", rec.Body.String())
			assert.Equal(t, tc.wantStatus != http.StatusNoContent, providerKept(providers),
				"only an allowed delete removes the provider")
			if tc.linked {
				assert.Contains(t, authz.made(), roleAssignDecision{resource: "roles", action: "assign", tenant: "tenant123"})
			} else {
				assert.Empty(t, authz.made(), "a delete without links asks for nothing more")
			}
		})
	}
}

// TestDeleteProvider_FailsClosed pins that the REST delete is refused when the
// link question errors or no authorizer is wired.
func TestDeleteProvider_FailsClosed(t *testing.T) {
	t.Run("link lookup error", func(t *testing.T) {
		handler, server, providers := newProviderDeleteHandler(t, failingProviderLinks{iam.NewMemoryFederationStorage()}, false)
		server.SetBarrierScopeAuthorizer(&roleAssignAuthorizer{grantRolesAssign: true})

		rec := httptest.NewRecorder()
		handler.DeleteProvider(rec, providerDeleteRequest())

		assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "store unavailable")
		assert.True(t, providerKept(providers))
	})

	t.Run("no authorizer wired", func(t *testing.T) {
		handler, _, providers := newProviderDeleteHandler(t, iam.NewMemoryFederationStorage(), true)

		rec := httptest.NewRecorder()
		handler.DeleteProvider(rec, providerDeleteRequest())

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "body: %s", rec.Body.String())
		assert.True(t, providerKept(providers))
	})
}

// TestRegisterProvider_SurvivingLinksConflict pins that a registration the
// manager refuses because links still name the provider ID is a 409.
func TestRegisterProvider_SurvivingLinksConflict(t *testing.T) {
	for _, undecided := range []bool{false, true} {
		fedMgr := newMockFederationManager()
		fedMgr.registerProviderErr = &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   "iam.federation.register",
			Err:  &iam.ProviderLinksRemainError{ProviderID: "prov_idp", Undecided: undecided},
		}
		handler, _ := createFederationTestHandler(fedMgr)

		raw, err := json.Marshal(RegisterProviderOptions{
			ID:       "prov_idp",
			Name:     "idp",
			Type:     "oidc",
			ClientID: "client",
			Issuer:   "https://idp.example.com",
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant123/providers", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("tenant_id", "tenant123")
		ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant123"})
		req = req.WithContext(callerRouteContext(ctx, rctx))

		rec := httptest.NewRecorder()
		handler.RegisterProvider(rec, req)

		assert.Equal(t, http.StatusConflict, rec.Code, "body: %s", rec.Body.String())
		assert.Contains(t, rec.Body.String(), "prov_idp")
	}
}
