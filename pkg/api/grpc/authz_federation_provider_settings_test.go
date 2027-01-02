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
)

// TestFederationProviderSettingsRequireRolesAssign pins the further grant a
// FederationService provider create or update takes: a request that sets
// automatic provisioning, account linking or default roles also takes
// roles:assign, and a request setting none of them takes only the method's
// own grant from pkg/authzmap.
func TestFederationProviderSettingsRequireRolesAssign(t *testing.T) {
	type settingsCase struct {
		name string
		req  interface{}
		// linking rows also need federation_linking:manage, asked first.
		linking bool
	}
	methods := []struct {
		method string
		set    []settingsCase
		none   interface{}
		other  interface{}
		op     authzmap.Operation
	}{
		{
			method: "/quicbaas.iam.v1.FederationService/CreateProvider",
			set: []settingsCase{
				{"auto_provision", &iampb.CreateProviderRequest{AutoProvision: true}, false},
				{"allow_linking", &iampb.CreateProviderRequest{AllowLinking: true}, true},
				{"default_roles", &iampb.CreateProviderRequest{DefaultRoles: []string{"admin"}}, false},
			},
			none:  &iampb.CreateProviderRequest{Name: "idp", ClientId: "c"},
			other: &iampb.UpdateProviderRequest{},
			op:    authzmap.ProviderCreate,
		},
		{
			method: "/quicbaas.iam.v1.FederationService/UpdateProvider",
			set: []settingsCase{
				{"auto_provision", &iampb.UpdateProviderRequest{AutoProvision: true}, false},
				{"allow_linking", &iampb.UpdateProviderRequest{AllowLinking: true}, true},
				{"default_roles", &iampb.UpdateProviderRequest{DefaultRoles: []string{"admin"}}, false},
			},
			none:  &iampb.UpdateProviderRequest{Name: "idp"},
			other: &iampb.CreateProviderRequest{},
			op:    authzmap.ProviderUpdate,
		},
	}

	for _, m := range methods {
		info := &grpc.UnaryServerInfo{FullMethod: m.method}
		// The method's own grant comes from pkg/authzmap.
		methodGrant, ok := authzmap.For(m.op)
		require.True(t, ok, "authzmap has no permission for %s", m.op)
		grant := methodGrant.String()
		run := func(t *testing.T, granted []string, req interface{}) (*grantSetAuthorizer, bool, error) {
			t.Helper()
			authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
			for _, p := range granted {
				authz.granted[p] = true
			}
			called := false
			handler := func(context.Context, interface{}) (interface{}, error) {
				called = true
				return "ok", nil
			}
			_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctxWithBearer("tok"), req, info, handler)
			return authz, called, err
		}

		for _, tc := range m.set {
			if tc.linking {
				t.Run(m.method+"/method grant only, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{grant}, tc.req)
					require.Error(t, err)
					assert.Equal(t, codes.PermissionDenied, status.Code(err))
					assert.False(t, called, "handler must not run without federation_linking:manage")
					assert.Equal(t, []string{grant, "federation_linking:manage"}, authz.asked)
				})

				t.Run(m.method+"/method grant and federation_linking:manage, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{grant, "federation_linking:manage"}, tc.req)
					require.Error(t, err)
					assert.Equal(t, codes.PermissionDenied, status.Code(err))
					assert.False(t, called, "handler must not run without roles:assign")
					assert.Equal(t, []string{grant, "federation_linking:manage", "roles:assign"}, authz.asked)
				})

				t.Run(m.method+"/method grant, federation_linking:manage and roles:assign, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{grant, "federation_linking:manage", "roles:assign"}, tc.req)
					require.NoError(t, err)
					assert.True(t, called)
					assert.Equal(t, []string{grant, "federation_linking:manage", "roles:assign"}, authz.asked)
				})
				continue
			}

			t.Run(m.method+"/method grant only, "+tc.name, func(t *testing.T) {
				authz, called, err := run(t, []string{grant}, tc.req)
				require.Error(t, err)
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
				assert.False(t, called, "handler must not run without roles:assign")
				assert.Equal(t, []string{grant, "roles:assign"}, authz.asked)
			})

			t.Run(m.method+"/method grant and roles:assign, "+tc.name, func(t *testing.T) {
				authz, called, err := run(t, []string{grant, "roles:assign"}, tc.req)
				require.NoError(t, err)
				assert.True(t, called)
				assert.Equal(t, []string{grant, "roles:assign"}, authz.asked)
			})
		}

		t.Run(m.method+"/method grant only, no settings", func(t *testing.T) {
			authz, called, err := run(t, []string{grant}, m.none)
			require.NoError(t, err)
			assert.True(t, called)
			assert.Equal(t, []string{grant}, authz.asked)
		})

		t.Run(m.method+"/nil request", func(t *testing.T) {
			_, called, err := run(t, []string{grant, "roles:assign"}, nil)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called)
		})

		t.Run(m.method+"/request of another type", func(t *testing.T) {
			_, called, err := run(t, []string{grant, "roles:assign"}, m.other)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called)
		})
	}
}

// TestFederationServer_ProviderSettingsGrantsAtHandler calls the handlers
// directly, with no interceptor, as a server that does not run the method
// table would: the further grants a provider setting takes are still decided.
func TestFederationServer_ProviderSettingsGrantsAtHandler(t *testing.T) {
	create := &iampb.CreateProviderRequest{TenantId: "t1", Name: "corp", ClientId: "c1", AutoProvision: true}
	update := &iampb.UpdateProviderRequest{TenantId: "t1", ProviderId: "p1", Name: "corp", DefaultRoles: []string{"admin"}}

	t.Run("no checker bound", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		_, err := srv.CreateProvider(callerContext("t1"), create)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		_, err = srv.UpdateProvider(callerContext("t1"), update)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "RegisterProvider", mock.Anything, mock.Anything)
		mgr.AssertNotCalled(t, "GetProvider", mock.Anything, mock.Anything, mock.Anything)
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})
	t.Run("roles:assign denied", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		var asked []string
		_, err := srv.CreateProvider(grantingCallerContext(&asked), create)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		_, err = srv.UpdateProvider(grantingCallerContext(&asked), update)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.Equal(t, []string{"roles:assign", "roles:assign"}, asked)
		mgr.AssertNotCalled(t, "RegisterProvider", mock.Anything, mock.Anything)
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})
	t.Run("roles:assign allowed", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("RegisterProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		stored := storedLinkingProvider([]string{"example.com"})
		stored.AllowLinking = false
		expectProviderUpdate(mgr, stored)
		var asked []string
		_, err := srv.CreateProvider(grantingCallerContext(&asked, "roles:assign"), create)
		require.NoError(t, err)
		_, err = srv.UpdateProvider(grantingCallerContext(&asked, "roles:assign"), update)
		require.NoError(t, err)
		mgr.AssertCalled(t, "RegisterProvider", mock.Anything, mock.Anything)
		mgr.AssertCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})
}
