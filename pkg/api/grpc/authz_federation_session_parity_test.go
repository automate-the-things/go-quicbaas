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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// federationSessionGrants is the grant REST requires for the route each
// FederationService and SessionService RPC mirrors
// (pkg/api/rest/routes_permissions_generated.go). gRPC must take the same
// grant: an authenticated caller holding it is admitted, one without it is
// refused, whichever transport carried the call (go-quicbaas#1624).
var federationSessionGrants = map[string]methodPermission{
	// POST /api/v1/tenants/{tenant_id}/providers/
	"/quicbaas.iam.v1.FederationService/CreateProvider": {"tenants", "create"},
	// GET /api/v1/tenants/{tenant_id}/providers/{provider_id}
	"/quicbaas.iam.v1.FederationService/GetProvider": {"tenants", "read"},
	// GET /api/v1/tenants/{tenant_id}/providers/
	"/quicbaas.iam.v1.FederationService/ListProviders": {"tenants", "read"},
	// PUT /api/v1/tenants/{tenant_id}/providers/{provider_id}
	"/quicbaas.iam.v1.FederationService/UpdateProvider": {"tenants", "create"},
	// DELETE /api/v1/tenants/{tenant_id}/providers/{provider_id}
	"/quicbaas.iam.v1.FederationService/DeleteProvider": {"tenants", "delete"},
	// POST /api/v1/tenants/{tenant_id}/users/{user_id}/links/
	"/quicbaas.iam.v1.FederationService/LinkAccount": {"tenants", "create"},
	// GET /api/v1/tenants/{tenant_id}/users/{user_id}/links/
	"/quicbaas.iam.v1.FederationService/GetUserLinks": {"tenants", "read"},
	// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/links/{provider_id}
	"/quicbaas.iam.v1.FederationService/UnlinkAccount": {"tenants", "delete"},
	// GET /api/v1/iam/sessions
	"/quicbaas.iam.v1.SessionService/ListSessions": {"users", "read"},
	// GET /api/v1/iam/sessions/{id}
	"/quicbaas.iam.v1.SessionService/GetSession": {"users", "read"},
	// DELETE /api/v1/iam/sessions/{id}
	"/quicbaas.iam.v1.SessionService/RevokeSession": {"users", "update"},
	// DELETE /api/v1/iam/sessions
	"/quicbaas.iam.v1.SessionService/RevokeAllSessions": {"users", "update"},
	// POST /api/v1/iam/sessions/revoke-others
	"/quicbaas.iam.v1.SessionService/RevokeOtherSessions": {"users", "update"},
}

func TestFederationSessionGRPCResourceAndAction(t *testing.T) {
	for method, want := range federationSessionGrants {
		t.Run(method, func(t *testing.T) {
			resource, action, ok := grpcResourceAndAction(method)
			require.True(t, ok, "unmapped: under RequireAuthz the verb is refused for every caller")
			assert.Equal(t, want.resource, resource)
			assert.Equal(t, want.action, action)
		})
	}
}

func TestFederationSessionGRPCAuthorization(t *testing.T) {
	for method, want := range federationSessionGrants {
		grant := want.resource + ":" + want.action
		info := &grpc.UnaryServerInfo{FullMethod: method}

		t.Run(method+"/granted", func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: grant,
				authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }

			_, err := UnaryAuthorizationInterceptor(authorizer)(ctxWithBearer("good"), grantEnforcedRequest(method), info, handler)
			require.NoError(t, err)
			assert.True(t, called, "a caller holding %s must reach the handler", grant)
			assert.Equal(t, grant, authorizer.lastPerm)
		})

		t.Run(method+"/not_granted", func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: "kv:get",
				authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }

			_, err := UnaryAuthorizationInterceptor(authorizer)(ctxWithBearer("good"), grantEnforcedRequest(method), info, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.NotEqual(t, (&UnmappedMethodError{Method: method}).Error(), status.Convert(err).Message(),
				"refusal must come from the grant check, not from the method being unmapped")
			assert.Equal(t, grant, authorizer.lastPerm)
			assert.False(t, called, "handler must not run when authorization denies")
		})
	}
}

// federationSessionRequest is a request for method that asks for nothing
// beyond the method grant. The provider create and update field rules refuse a
// request they cannot read, so those two get an empty request of their type.
func federationSessionRequest(method string) interface{} {
	switch method {
	case "/quicbaas.iam.v1.FederationService/CreateProvider":
		return &iampb.CreateProviderRequest{}
	case "/quicbaas.iam.v1.FederationService/UpdateProvider":
		return &iampb.UpdateProviderRequest{}
	}
	return nil
}

// TestFederationProviderGRPCLinkingNeedsPermission: a provider create or
// update that sets allow_linking also needs federation_linking:manage, so a
// caller holding only the method grant is refused before the handler runs,
// and a caller holding both reaches it.
func TestFederationProviderGRPCLinkingNeedsPermission(t *testing.T) {
	assert.Equal(t, string(permission.FederationLinkingManage),
		federationLinkingPermission.resource+":"+federationLinkingPermission.action)
	cases := map[string]interface{}{
		"/quicbaas.iam.v1.FederationService/CreateProvider": &iampb.CreateProviderRequest{TenantId: "t1", AllowLinking: true},
		"/quicbaas.iam.v1.FederationService/UpdateProvider": &iampb.UpdateProviderRequest{TenantId: "t1", AllowLinking: true},
	}
	for method, req := range cases {
		info := &grpc.UnaryServerInfo{FullMethod: method}
		t.Run(method+"/method_grant_only", func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: "tenants:create",
				authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
			_, err := UnaryAuthorizationInterceptor(authorizer)(ctxWithBearer("good"), req, info, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Equal(t, string(permission.FederationLinkingManage), authorizer.lastPerm)
			assert.False(t, called)
		})
		t.Run(method+"/without_linking", func(t *testing.T) {
			perms, err := grpcRequestPermissions[method](federationSessionRequest(method))
			require.NoError(t, err)
			assert.Empty(t, perms)
		})
		t.Run(method+"/unreadable_request", func(t *testing.T) {
			_, err := grpcRequestPermissions[method](nil)
			require.Error(t, err)
		})
	}
}

// TestFederationProviderGRPCEmailDomainsNeedLinkingPermission: sending an
// email domain list changes which accounts may be linked, so it takes
// federation_linking:manage even when allow_linking is not set.
func TestFederationProviderGRPCEmailDomainsNeedLinkingPermission(t *testing.T) {
	cases := []struct {
		name   string
		method string
		req    interface{}
	}{
		{"update_empty_list", "/quicbaas.iam.v1.FederationService/UpdateProvider",
			&iampb.UpdateProviderRequest{TenantId: "t1", ProviderId: "p1", AllowedEmailDomains: &iampb.EmailDomainList{}}},
		{"update_list", "/quicbaas.iam.v1.FederationService/UpdateProvider",
			&iampb.UpdateProviderRequest{TenantId: "t1", ProviderId: "p1", AllowedEmailDomains: &iampb.EmailDomainList{Domains: []string{"example.com"}}}},
		{"create_list", "/quicbaas.iam.v1.FederationService/CreateProvider",
			&iampb.CreateProviderRequest{TenantId: "t1", Name: "corp", ClientId: "c1", AllowedEmailDomains: []string{"example.com"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: "tenants:create",
				authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
			info := &grpc.UnaryServerInfo{FullMethod: tc.method}
			_, err := UnaryAuthorizationInterceptor(authorizer)(ctxWithBearer("good"), tc.req, info, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Equal(t, string(permission.FederationLinkingManage), authorizer.lastPerm)
			assert.False(t, called)
		})
	}
	t.Run("update_without_field", func(t *testing.T) {
		method := "/quicbaas.iam.v1.FederationService/UpdateProvider"
		perms, err := grpcRequestPermissions[method](&iampb.UpdateProviderRequest{TenantId: "t1", ProviderId: "p1", Name: "renamed"})
		require.NoError(t, err)
		assert.Empty(t, perms)
	})
	t.Run("create_empty_list", func(t *testing.T) {
		method := "/quicbaas.iam.v1.FederationService/CreateProvider"
		perms, err := grpcRequestPermissions[method](&iampb.CreateProviderRequest{TenantId: "t1", Name: "corp", ClientId: "c1", AllowedEmailDomains: []string{}})
		require.NoError(t, err)
		assert.Empty(t, perms)
	})
}

// TestFederationProviderGRPCIdentitySourceNeedsLinking proves an update that
// changes the identity source of a link-enabled provider is refused unless the
// request sets allow_linking, which makes the interceptor demand the linking
// permission. The stored provider is not touched.
func TestFederationProviderGRPCIdentitySourceNeedsLinking(t *testing.T) {
	stored := func(linking bool) *iam.ExternalProvider {
		return &iam.ExternalProvider{
			ID: "p1", TenantID: "t1", Name: "okta", Type: iam.ProviderTypeOIDC,
			ClientID: "client", IssuerURL: "https://issuer.example.com",
			AllowLinking: linking, AllowedEmailDomains: []string{"example.com"},
		}
	}
	issuerChange := func(allowLinking bool) *iampb.UpdateProviderRequest {
		return &iampb.UpdateProviderRequest{
			TenantId: "t1", ProviderId: "p1", Name: "okta", Enabled: true,
			IssuerUrl: "https://other.example", AllowLinking: allowLinking,
		}
	}

	t.Run("link-enabled provider without allow_linking is denied", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(stored(true), nil)
		_, err := srv.UpdateProvider(callerContext("t1"), issuerChange(false))
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})

	t.Run("link-enabled provider with allow_linking is passed on", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(stored(true), nil)
		mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		// The fold's handler decides the linking permission itself, and a
		// re-point of a link-enabled provider also needs roles:assign.
		var asked []string
		ctx := grantingCallerContext(&asked, "federation_linking:manage", "roles:assign")
		_, err := srv.UpdateProvider(ctx, issuerChange(true))
		require.NoError(t, err)
		mgr.AssertCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})

	t.Run("provider with linking off is updated", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(stored(false), nil)
		mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		_, err := srv.UpdateProvider(callerContext("t1"), issuerChange(false))
		require.NoError(t, err)
		mgr.AssertCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})

	t.Run("change outside the identity source is updated", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(stored(true), nil)
		mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		// Enabling a link-enabled provider needs roles:assign on the fold.
		var asked []string
		ctx := grantingCallerContext(&asked, "roles:assign")
		_, err := srv.UpdateProvider(ctx, &iampb.UpdateProviderRequest{
			TenantId: "t1", ProviderId: "p1", Name: "okta-renamed", Enabled: true,
		})
		require.NoError(t, err)
	})
}

func TestFederatedLoginGRPCStaysPublic(t *testing.T) {
	methods := []string{
		"/quicbaas.iam.v1.FederationService/BeginFederatedLogin",
		"/quicbaas.iam.v1.FederationService/HandleFederatedCallback",
	}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			_, mapped := grpcMethodPermissions[method]
			assert.False(t, mapped, "a public method carries no grant")

			authorizer := &fakeValidatorAuthorizer{denyErr: &platformtoken.InvalidTokenError{Detail: "should never be called"}}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }

			_, err := UnaryAuthorizationInterceptor(authorizer)(context.Background(), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.NoError(t, err)
			assert.True(t, called, "an anonymous caller must reach the handler")
		})
	}
}
