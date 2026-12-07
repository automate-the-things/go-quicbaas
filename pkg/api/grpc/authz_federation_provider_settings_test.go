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
<<<<<<< HEAD
	"github.com/stretchr/testify/mock"
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
)

// TestFederationProviderSettingsRequireRolesAssign pins the further grant a
// FederationService provider create or update takes: a request that sets
// automatic provisioning, account linking or default roles also takes
// roles:assign, and a request setting none of them takes only the method's
// tenants:create.
func TestFederationProviderSettingsRequireRolesAssign(t *testing.T) {
	type settingsCase struct {
		name string
		req  interface{}
<<<<<<< HEAD
=======
		// linking rows also need federation_linking:manage, asked first.
		linking bool
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
	}
	methods := []struct {
		method string
		set    []settingsCase
		none   interface{}
		other  interface{}
	}{
		{
			method: "/quicbaas.iam.v1.FederationService/CreateProvider",
			set: []settingsCase{
<<<<<<< HEAD
				{"auto_provision", &iampb.CreateProviderRequest{AutoProvision: true}},
				{"allow_linking", &iampb.CreateProviderRequest{AllowLinking: true}},
				{"default_roles", &iampb.CreateProviderRequest{DefaultRoles: []string{"admin"}}},
=======
				{"auto_provision", &iampb.CreateProviderRequest{AutoProvision: true}, false},
				{"allow_linking", &iampb.CreateProviderRequest{AllowLinking: true}, true},
				{"default_roles", &iampb.CreateProviderRequest{DefaultRoles: []string{"admin"}}, false},
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
			},
			none:  &iampb.CreateProviderRequest{Name: "idp", ClientId: "c"},
			other: &iampb.UpdateProviderRequest{},
		},
		{
			method: "/quicbaas.iam.v1.FederationService/UpdateProvider",
			set: []settingsCase{
<<<<<<< HEAD
				{"auto_provision", &iampb.UpdateProviderRequest{AutoProvision: true}},
				{"allow_linking", &iampb.UpdateProviderRequest{AllowLinking: true}},
				{"default_roles", &iampb.UpdateProviderRequest{DefaultRoles: []string{"admin"}}},
=======
				{"auto_provision", &iampb.UpdateProviderRequest{AutoProvision: true}, false},
				{"allow_linking", &iampb.UpdateProviderRequest{AllowLinking: true}, true},
				{"default_roles", &iampb.UpdateProviderRequest{DefaultRoles: []string{"admin"}}, false},
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
			},
			none:  &iampb.UpdateProviderRequest{Name: "idp"},
			other: &iampb.CreateProviderRequest{},
		},
	}

	for _, m := range methods {
		info := &grpc.UnaryServerInfo{FullMethod: m.method}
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
			_, err := UnaryAuthorizationInterceptor(authz)(ctxWithBearer("tok"), req, info, handler)
			return authz, called, err
		}

		for _, tc := range m.set {
<<<<<<< HEAD
			// allow_linking also asks federation_linking:manage, ahead of
			// roles:assign; the denied caller is refused at that first ask.
			linking := tc.name == "allow_linking"
			denied := []string{"tenants:create", "roles:assign"}
			granted := []string{"tenants:create", "roles:assign"}
			if linking {
				denied = []string{"tenants:create", "federation_linking:manage"}
				granted = []string{"tenants:create", "federation_linking:manage", "roles:assign"}
=======
			if tc.linking {
				t.Run(m.method+"/tenants:create only, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{"tenants:create"}, tc.req)
					require.Error(t, err)
					assert.Equal(t, codes.PermissionDenied, status.Code(err))
					assert.False(t, called, "handler must not run without federation_linking:manage")
					assert.Equal(t, []string{"tenants:create", "federation_linking:manage"}, authz.asked)
				})

				t.Run(m.method+"/tenants:create and federation_linking:manage, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{"tenants:create", "federation_linking:manage"}, tc.req)
					require.Error(t, err)
					assert.Equal(t, codes.PermissionDenied, status.Code(err))
					assert.False(t, called, "handler must not run without roles:assign")
					assert.Equal(t, []string{"tenants:create", "federation_linking:manage", "roles:assign"}, authz.asked)
				})

				t.Run(m.method+"/tenants:create, federation_linking:manage and roles:assign, "+tc.name, func(t *testing.T) {
					authz, called, err := run(t, []string{"tenants:create", "federation_linking:manage", "roles:assign"}, tc.req)
					require.NoError(t, err)
					assert.True(t, called)
					assert.Equal(t, []string{"tenants:create", "federation_linking:manage", "roles:assign"}, authz.asked)
				})
				continue
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
			}

			t.Run(m.method+"/tenants:create only, "+tc.name, func(t *testing.T) {
				authz, called, err := run(t, []string{"tenants:create"}, tc.req)
				require.Error(t, err)
				assert.Equal(t, codes.PermissionDenied, status.Code(err))
<<<<<<< HEAD
				assert.False(t, called, "handler must not run without the settings grants")
				assert.Equal(t, denied, authz.asked)
			})

			t.Run(m.method+"/tenants:create and roles:assign, "+tc.name, func(t *testing.T) {
				authz, called, err := run(t, granted, tc.req)
				require.NoError(t, err)
				assert.True(t, called)
				assert.Equal(t, granted, authz.asked)
=======
				assert.False(t, called, "handler must not run without roles:assign")
				assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
			})

			t.Run(m.method+"/tenants:create and roles:assign, "+tc.name, func(t *testing.T) {
				authz, called, err := run(t, []string{"tenants:create", "roles:assign"}, tc.req)
				require.NoError(t, err)
				assert.True(t, called)
				assert.Equal(t, []string{"tenants:create", "roles:assign"}, authz.asked)
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
			})
		}

		t.Run(m.method+"/tenants:create only, no settings", func(t *testing.T) {
			authz, called, err := run(t, []string{"tenants:create"}, m.none)
			require.NoError(t, err)
			assert.True(t, called)
			assert.Equal(t, []string{"tenants:create"}, authz.asked)
		})

		t.Run(m.method+"/nil request", func(t *testing.T) {
			_, called, err := run(t, []string{"tenants:create", "roles:assign"}, nil)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called)
		})

		t.Run(m.method+"/request of another type", func(t *testing.T) {
			_, called, err := run(t, []string{"tenants:create", "roles:assign"}, m.other)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, called)
		})
	}
}
<<<<<<< HEAD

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
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
