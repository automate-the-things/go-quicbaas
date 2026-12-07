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
	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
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
	// Provider and account-link RPCs mirror in-tenant REST routes and take
	// their permission from pkg/authzmap.
	"/quicbaas.iam.v1.FederationService/CreateProvider": sharedGrant("/quicbaas.iam.v1.FederationService/CreateProvider"),
	"/quicbaas.iam.v1.FederationService/GetProvider":    sharedGrant("/quicbaas.iam.v1.FederationService/GetProvider"),
	"/quicbaas.iam.v1.FederationService/ListProviders":  sharedGrant("/quicbaas.iam.v1.FederationService/ListProviders"),
	"/quicbaas.iam.v1.FederationService/UpdateProvider": sharedGrant("/quicbaas.iam.v1.FederationService/UpdateProvider"),
	"/quicbaas.iam.v1.FederationService/DeleteProvider": sharedGrant("/quicbaas.iam.v1.FederationService/DeleteProvider"),
	"/quicbaas.iam.v1.FederationService/LinkAccount":    sharedGrant("/quicbaas.iam.v1.FederationService/LinkAccount"),
	"/quicbaas.iam.v1.FederationService/GetUserLinks":   sharedGrant("/quicbaas.iam.v1.FederationService/GetUserLinks"),
	"/quicbaas.iam.v1.FederationService/UnlinkAccount":  sharedGrant("/quicbaas.iam.v1.FederationService/UnlinkAccount"),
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

			_, err := UnaryAuthorizationInterceptor(authorizer)(ctxWithBearer("good"), federationSessionRequest(method), info, handler)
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
// federationOpGrant returns the permission pkg/authzmap maps op to, the grant
// a FederationService method checks before its further checks.
func federationOpGrant(t *testing.T, op authzmap.Operation) string {
	t.Helper()
	p, ok := authzmap.For(op)
	require.True(t, ok, "authzmap has no permission for %s", op)
	return p.String()
}

func TestFederationProviderGRPCLinkingNeedsPermission(t *testing.T) {
	assert.Equal(t, string(permission.FederationLinkingManage),
		federationLinkingPermission.resource+":"+federationLinkingPermission.action)
	// Each method's own grant comes from pkg/authzmap, so the only check
	// left to refuse a linking request is federation_linking:manage.
	cases := map[string]struct {
		req interface{}
		op  authzmap.Operation
	}{
		"/quicbaas.iam.v1.FederationService/CreateProvider": {&iampb.CreateProviderRequest{TenantId: "t1", AllowLinking: true}, authzmap.ProviderCreate},
		"/quicbaas.iam.v1.FederationService/UpdateProvider": {&iampb.UpdateProviderRequest{TenantId: "t1", AllowLinking: true}, authzmap.ProviderUpdate},
	}
	for method, tc := range cases {
		info := &grpc.UnaryServerInfo{FullMethod: method}
		req := tc.req
		methodGrant, ok := authzmap.For(tc.op)
		require.True(t, ok, "authzmap has no permission for %s", tc.op)
		t.Run(method+"/method_grant_only", func(t *testing.T) {
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: methodGrant.String(),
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
		// allow_linking also takes roles:assign, and re-pointing a
		// link-enabled provider takes it too.
		saved, err := runProviderUpdate(t, stored(true), false,
			[]string{federationOpGrant(t, authzmap.ProviderUpdate), "federation_linking:manage", "roles:assign"}, issuerChange(true))
		require.NoError(t, err)
		require.NotNil(t, saved, "the update must reach the manager")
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
		saved, err := runProviderUpdate(t, stored(true), false,
			[]string{federationOpGrant(t, authzmap.ProviderUpdate), "roles:assign"}, &iampb.UpdateProviderRequest{
				TenantId: "t1", ProviderId: "p1", Name: "okta-renamed", Enabled: true,
			})
		require.NoError(t, err)
		require.NotNil(t, saved, "the update must reach the manager")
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
