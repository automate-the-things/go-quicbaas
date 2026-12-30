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
	"/quicbaas.iam.v1.FederationService/LinkAccount": {"federation", "link"},
	// GET /api/v1/tenants/{tenant_id}/users/{user_id}/links/
	"/quicbaas.iam.v1.FederationService/GetUserLinks": {"users", "read"},
	// DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/links/{provider_id}
	// Every request also takes tenants:delete (grpcArgumentPermissions):
	// REST's handler asks it for another user's link and admits the verified
	// owner; gRPC has no verified-self exemption.
	"/quicbaas.iam.v1.FederationService/UnlinkAccount": {"users", "update"},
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
			if method == unlinkAccountMethod {
				// The one method whose own grant never suffices.
				asked, called, err := runUnlinkAccount(grant, "tenants:delete")
				require.NoError(t, err)
				assert.True(t, called, "a caller holding both grants must reach the handler")
				assert.Equal(t, []string{grant, "tenants:delete"}, asked)
				return
			}
			authorizer := &fakeValidatorAuthorizer{
				token:       "good",
				grantedPerm: grant,
				authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }

			_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), federationSessionRequest(method), info, handler)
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

			_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), grantEnforcedRequest(method), info, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.NotEqual(t, (&UnmappedMethodError{Method: method}).Error(), status.Convert(err).Message(),
				"refusal must come from the grant check, not from the method being unmapped")
			assert.Equal(t, grant, authorizer.lastPerm)
			assert.False(t, called, "handler must not run when authorization denies")
		})
	}
}

// TestLinkAccountGRPC_UserEditorRefused pins that a user-profile editor
// (users:update, no federation:link) cannot link a credential to an account:
// linking takes its own permission, held by administrators alone.
func TestLinkAccountGRPC_UserEditorRefused(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "users:update",
		authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
	}
	called := false
	handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/quicbaas.iam.v1.FederationService/LinkAccount"}

	_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), nil, info, handler)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, "federation:link", authorizer.lastPerm)
	assert.False(t, called, "a users:update caller must not reach LinkAccount")
}

const unlinkAccountMethod = "/quicbaas.iam.v1.FederationService/UnlinkAccount"

// runUnlinkAccount sends an UnlinkAccount through the interceptor for a caller
// holding exactly granted. It returns the permissions asked, in order, and
// whether the handler ran.
func runUnlinkAccount(granted ...string) (asked []string, called bool, err error) {
	authz := &grantSetAuthorizer{token: "tok", subject: "u1", tenantID: "t1", granted: map[string]bool{}}
	for _, p := range granted {
		authz.granted[p] = true
	}
	handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
	_, err = UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"),
		&iampb.UnlinkAccountRequest{TenantId: "t1", UserId: "42", ProviderId: "p1"},
		&grpc.UnaryServerInfo{FullMethod: unlinkAccountMethod}, handler)
	return authz.asked, called, err
}

// TestUnlinkAccountGRPC_BothGrantsAdmitted pins that UnlinkAccount takes
// users:update, its REST route's grant, and tenants:delete on every request:
// a caller holding both reaches the handler, and tenants:delete alone, the
// method's grant before go-quicbaas#341 was answered, does not.
func TestUnlinkAccountGRPC_BothGrantsAdmitted(t *testing.T) {
	asked, called, err := runUnlinkAccount("users:update", "tenants:delete")
	require.NoError(t, err)
	assert.True(t, called)
	assert.Equal(t, []string{"users:update", "tenants:delete"}, asked)

	asked, called, err = runUnlinkAccount("tenants:delete")
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, called, "tenants:delete alone must not reach UnlinkAccount")
	assert.Equal(t, []string{"users:update"}, asked)

	// Whatever the request, a nil one included, tenants:delete is demanded.
	perms, ok, err := RequestFieldPermissions(unlinkAccountMethod, nil)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"tenants:delete"}, perms)
}

// callLinkAccountGRPC runs a LinkAccount for userID through the authorization
// interceptor as caller u1 of tenant t1, who holds only granted. It answers
// the permission asked, whether the handler ran, and the interceptor's error.
func callLinkAccountGRPC(granted, userID string) (asked string, called bool, err error) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: granted,
		authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
	}
	handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/quicbaas.iam.v1.FederationService/LinkAccount"}
	req := &iampb.LinkAccountRequest{TenantId: "t1", UserId: userID, ProviderId: "p1", ExternalToken: "tok"}

	_, err = UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), req, info, handler)
	return authorizer.lastPerm, called, err
}

// TestLinkAccountGRPC_PermissionTable pins who may create an account link:
// the holder of federation:link alone, whether the target is the caller's own
// account or another. tenants:create, the grant it once took, is refused.
func TestLinkAccountGRPC_PermissionTable(t *testing.T) {
	callers := []struct {
		name    string
		granted string
		allowed bool
	}{
		{"user", "users:read", false},
		{"user manager", "users:update", false},
		{"administrator", string(permission.FederationLink), true},
		{"tenants:create only", "tenants:create", false},
	}
	targets := map[string]string{"own account": "u1", "another account": "u2"}
	for _, caller := range callers {
		for target, userID := range targets {
			t.Run(caller.name+"/"+target, func(t *testing.T) {
				asked, called, err := callLinkAccountGRPC(caller.granted, userID)
				assert.Equal(t, string(permission.FederationLink), asked)
				assert.Equal(t, caller.allowed, called, "handler reached")
				if caller.allowed {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
			})
		}
	}
}

// TestLink_SameRefusalOnEveryTransport pins the refusal of a caller without
// the linking permission: PermissionDenied, for permission.FederationLink.
// TestLinkAccountREST_PermissionTable and TestLinkAccountMCP_PermissionTable
// assert the same constant, so the transports cannot disagree.
func TestLink_SameRefusalOnEveryTransport(t *testing.T) {
	asked, called, err := callLinkAccountGRPC("kv:get", "u2")
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, string(permission.FederationLink), asked)
	assert.False(t, called, "a refused caller must not reach LinkAccount")
}

// TestUnlinkAccountGRPC_UserEditorRefused pins that a user-profile editor
// cannot remove a federated sign-in over gRPC: UnlinkAccount names the user
// by a caller-supplied ID and gRPC has no verified-self exemption, so it asks
// the tenant-admin grant on top of users:update.
func TestUnlinkAccountGRPC_UserEditorRefused(t *testing.T) {
	authorizer := &fakeValidatorAuthorizer{
		token:       "good",
		grantedPerm: "users:update",
		authzCtx:    &platformtoken.AuthorizedContext{Subject: "u1", TenantID: "t1"},
	}
	called := false
	handler := func(context.Context, interface{}) (interface{}, error) { called = true; return nil, nil }
	info := &grpc.UnaryServerInfo{FullMethod: "/quicbaas.iam.v1.FederationService/UnlinkAccount"}

	_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), nil, info, handler)
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Equal(t, "tenants:delete", authorizer.lastPerm)
	assert.False(t, called, "a users:update caller must not reach UnlinkAccount")

	asked, called, err := runUnlinkAccount("users:update")
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.False(t, called)
	assert.Equal(t, []string{"users:update", "tenants:delete"}, asked, "users:update is granted, tenants:delete is not")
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
			_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("good"), req, info, handler)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Equal(t, string(permission.FederationLinkingManage), authorizer.lastPerm)
			assert.False(t, called)
		})
		t.Run(method+"/without_linking", func(t *testing.T) {
			perms, err := grpcArgumentPermissions[method](federationSessionRequest(method))
			require.NoError(t, err)
			assert.Empty(t, perms)
		})
		t.Run(method+"/unreadable_request", func(t *testing.T) {
			_, err := grpcArgumentPermissions[method](nil)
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
			[]string{"tenants:create", "federation_linking:manage", "roles:assign"}, issuerChange(true))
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
			[]string{"tenants:create", "roles:assign"}, &iampb.UpdateProviderRequest{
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

			_, err := UnaryAuthorizationInterceptor(authorizer, WithRBACAuthorizer(allowRBAC{}))(context.Background(), nil,
				&grpc.UnaryServerInfo{FullMethod: method}, handler)
			require.NoError(t, err)
			assert.True(t, called, "an anonymous caller must reach the handler")
		})
	}
}
