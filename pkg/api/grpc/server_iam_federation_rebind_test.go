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
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const updateProviderMethod = "/quicbaas.iam.v1.FederationService/UpdateProvider"

// rebindStoredProvider is the stored provider the rebind tests update.
func rebindStoredProvider() *iam.ExternalProvider {
	return &iam.ExternalProvider{
		ID:        "p1",
		TenantID:  "t1",
		Name:      "idp",
		Type:      iam.ProviderTypeOIDC,
		Enabled:   true,
		ClientID:  "client",
		IssuerURL: "https://idp.example.com",
		ClaimMappings: &iam.ClaimMappings{
			Subject:           "sub",
			Email:             "email",
			GroupRoleMappings: []iam.GroupRoleMapping{{Group: "admins", RoleID: "role-admin"}},
		},
	}
}

// runProviderUpdate sends req through the unary authorization interceptor to
// FederationServer.UpdateProvider with a token granted the given permissions.
// It returns the provider the manager was asked to save (nil when none was).
func runProviderUpdate(t *testing.T, stored *iam.ExternalProvider, linked bool, granted []string, req *iampb.UpdateProviderRequest) (*iam.ExternalProvider, error) {
	t.Helper()
	srv, mgr := newTestFederationServer(t)
	mgr.linkedProviders = map[string]bool{stored.ID: linked}

	var saved *iam.ExternalProvider
	mgr.On("GetProvider", mock.Anything, stored.TenantID, stored.ID).Return(stored, nil)
	mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).
		Run(func(args mock.Arguments) { saved = args.Get(1).(*iam.ExternalProvider) }).
		Return(nil).Maybe()

	authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
	for _, p := range granted {
		authz.granted[p] = true
	}
	handler := func(ctx context.Context, r interface{}) (interface{}, error) {
		return srv.UpdateProvider(ctx, r.(*iampb.UpdateProviderRequest))
	}
	ctx := tenantctx.WithTenant(ctxWithBearer("tok"), stored.TenantID)
	_, err := UnaryAuthorizationInterceptor(authz)(ctx, req, &grpc.UnaryServerInfo{FullMethod: updateProviderMethod}, handler)
	return saved, err
}

// TestFederationGRPCUpdateProviderRebindRequiresRolesAssign pins that a gRPC
// update changing what a role-granting or linked provider binds to takes
// roles:assign on top of tenants:create, and that a display-name change does
// not.
func TestFederationGRPCUpdateProviderRebindRequiresRolesAssign(t *testing.T) {
	updateOnly := []string{"tenants:create"}
	withAssign := []string{"tenants:create", "roles:assign"}

	flagged := func() *iam.ExternalProvider {
		p := rebindStoredProvider()
		p.AutoProvision = true
		p.DefaultRoles = []string{"role-user"}
		return p
	}
	repoint := &iampb.UpdateProviderRequest{
		TenantId: "t1", ProviderId: "p1", Enabled: true,
		IssuerUrl: "https://other.example.com", ClientId: "other",
	}
	remapEmail := &iampb.UpdateProviderRequest{
		TenantId: "t1", ProviderId: "p1", Enabled: true,
		ClaimMappings: &iampb.ClaimMappings{Email: "upn"},
	}
	rename := &iampb.UpdateProviderRequest{
		TenantId: "t1", ProviderId: "p1", Enabled: true, Name: "renamed",
	}

	cases := []struct {
		name    string
		stored  *iam.ExternalProvider
		linked  bool
		granted []string
		req     *iampb.UpdateProviderRequest
		allowed bool
	}{
		{"flagged re-point without roles:assign", flagged(), false, updateOnly, repoint, false},
		{"flagged re-point with roles:assign", flagged(), false, withAssign, repoint, true},
		{"linked re-point without roles:assign", rebindStoredProvider(), true, updateOnly, repoint, false},
		{"linked re-point with roles:assign", rebindStoredProvider(), true, withAssign, repoint, true},
		{"flagged email remap without roles:assign", flagged(), false, updateOnly, remapEmail, false},
		{"flagged email remap with roles:assign", flagged(), false, withAssign, remapEmail, true},
		{"flagged display name only", flagged(), false, updateOnly, rename, true},
		{"unflagged unlinked re-point", rebindStoredProvider(), false, updateOnly, repoint, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved, err := runProviderUpdate(t, tc.stored, tc.linked, tc.granted, tc.req)
			if tc.allowed {
				require.NoError(t, err)
				require.NotNil(t, saved)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Nil(t, saved, "a refused update must not be saved")
		})
	}
}

// TestFederationGRPCUpdateProviderRebindFailsClosed pins that the update is
// refused when the link question errors or no grant checker is bound.
func TestFederationGRPCUpdateProviderRebindFailsClosed(t *testing.T) {
	req := &iampb.UpdateProviderRequest{
		TenantId: "t1", ProviderId: "p1", Enabled: true, IssuerUrl: "https://other.example.com",
	}

	t.Run("link lookup error", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.hasLinksErr = stderrors.New("store unavailable")
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(rebindStoredProvider(), nil)

		_, err := srv.UpdateProvider(callerContext("t1"), req)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})

	t.Run("no grant checker bound", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.linkedProviders = map[string]bool{"p1": true}
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(rebindStoredProvider(), nil)

		_, err := srv.UpdateProvider(callerContext("t1"), req)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})

	t.Run("stored provider not loaded", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(nil, iam.ErrProviderNotFound)

		_, err := srv.UpdateProvider(callerContext("t1"), req)
		require.Error(t, err)
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})
}

// TestMergeProtoClaimMappingsKeepsStoredMappings pins that a partial gRPC
// claim mapping overlays the stored mappings rather than replacing them.
func TestMergeProtoClaimMappingsKeepsStoredMappings(t *testing.T) {
	stored := &iam.ClaimMappings{
		Subject:            "sub",
		Email:              "email",
		Name:               "name",
		Groups:             "groups",
		Attributes:         map[string]string{"dept": "department"},
		GroupRoleMappings:  []iam.GroupRoleMapping{{Group: "admins", RoleID: "role-admin"}},
		GroupScopeMappings: []iam.GroupScopeMapping{{Group: "ops", Scope: "svc.read"}},
	}

<<<<<<< HEAD
	merged := mergeProtoClaimMappings(&iampb.ClaimMappings{Email: "upn"}, stored)

	assert.Equal(t, "upn", merged.Email)
	assert.Equal(t, "sub", merged.Subject)
	assert.Equal(t, "name", merged.Name)
	assert.Equal(t, "groups", merged.Groups)
=======
	merged := mergeProtoClaimMappings(&iampb.ClaimMappings{
		Subject:    "oid",
		Email:      "upn",
		Attributes: map[string]string{"dept": "department"},
	}, stored)

	assert.Equal(t, "upn", merged.Email)
	assert.Equal(t, "oid", merged.Subject)
	assert.Empty(t, merged.Name, "a field the update leaves empty clears the stored value")
	assert.Empty(t, merged.Groups)
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
	assert.Equal(t, map[string]string{"dept": "department"}, merged.Attributes)
	assert.Equal(t, stored.GroupRoleMappings, merged.GroupRoleMappings)
	assert.Equal(t, stored.GroupScopeMappings, merged.GroupScopeMappings)

	merged.GroupRoleMappings[0].RoleID = "changed"
	merged.Attributes["dept"] = "changed"
	assert.Equal(t, "role-admin", stored.GroupRoleMappings[0].RoleID, "the stored mappings are not modified")
	assert.Equal(t, "department", stored.Attributes["dept"])

	t.Run("attributes sent replace the stored map", func(t *testing.T) {
		merged := mergeProtoClaimMappings(&iampb.ClaimMappings{Attributes: map[string]string{"x": "y"}}, stored)
		assert.Equal(t, map[string]string{"x": "y"}, merged.Attributes)
		assert.Equal(t, stored.GroupRoleMappings, merged.GroupRoleMappings)
	})

<<<<<<< HEAD
=======
	t.Run("an empty email clears the stored value", func(t *testing.T) {
		merged := mergeProtoClaimMappings(&iampb.ClaimMappings{Subject: "sub"}, stored)
		assert.Equal(t, "sub", merged.Subject)
		assert.Empty(t, merged.Email)
		assert.Nil(t, merged.Attributes, "no attributes sent clears the stored map")
		assert.Equal(t, "email", stored.Email, "the stored mappings are not modified")
		assert.Equal(t, stored.GroupScopeMappings, merged.GroupScopeMappings)
	})

>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
	t.Run("no stored mappings", func(t *testing.T) {
		merged := mergeProtoClaimMappings(&iampb.ClaimMappings{Subject: "oid"}, nil)
		assert.Equal(t, "oid", merged.Subject)
		assert.Empty(t, merged.GroupRoleMappings)
	})

	t.Run("update through the handler keeps group-role mappings", func(t *testing.T) {
		saved, err := runProviderUpdate(t, rebindStoredProvider(), false, []string{"tenants:create"},
			&iampb.UpdateProviderRequest{
				TenantId: "t1", ProviderId: "p1", Enabled: true,
				ClaimMappings: &iampb.ClaimMappings{Name: "display_name"},
			})
		require.NoError(t, err)
		require.NotNil(t, saved)
		require.NotNil(t, saved.ClaimMappings)
		assert.Equal(t, "display_name", saved.ClaimMappings.Name)
<<<<<<< HEAD
		assert.Equal(t, "email", saved.ClaimMappings.Email)
		assert.Equal(t, []iam.GroupRoleMapping{{Group: "admins", RoleID: "role-admin"}}, saved.ClaimMappings.GroupRoleMappings)
	})
}
=======
		assert.Empty(t, saved.ClaimMappings.Email, "the claim mappings sent replace the stored ones")
		assert.Equal(t, []iam.GroupRoleMapping{{Group: "admins", RoleID: "role-admin"}}, saved.ClaimMappings.GroupRoleMappings)
	})
}

// TestFederationGRPCCreateProviderSettingsFailClosed pins that the handler
// itself takes roles:assign for the provisioning settings, so a path that
// reaches it without the authorization interceptor cannot create or update
// a provider that grants roles.
func TestFederationGRPCCreateProviderSettingsFailClosed(t *testing.T) {
	settings := map[string]func(*iampb.CreateProviderRequest){
		"auto_provision": func(r *iampb.CreateProviderRequest) { r.AutoProvision = true },
		"allow_linking":  func(r *iampb.CreateProviderRequest) { r.AllowLinking = true },
		"default_roles":  func(r *iampb.CreateProviderRequest) { r.DefaultRoles = []string{"role-user"} },
	}
	for name, set := range settings {
		t.Run(name, func(t *testing.T) {
			srv, mgr := newTestFederationServer(t)
			req := &iampb.CreateProviderRequest{TenantId: "t1", Name: "idp", ClientId: "c"}
			set(req)
			_, err := srv.CreateProvider(callerContext("t1"), req)
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			mgr.AssertNotCalled(t, "RegisterProvider", mock.Anything, mock.Anything)
		})
	}

	t.Run("no settings", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("RegisterProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		_, err := srv.CreateProvider(callerContext("t1"), &iampb.CreateProviderRequest{TenantId: "t1", Name: "idp", ClientId: "c"})
		require.NoError(t, err)
	})

	t.Run("auto_provision through the interceptor with roles:assign", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("RegisterProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(nil)
		authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{"tenants:create": true, "roles:assign": true}}
		handler := func(ctx context.Context, r interface{}) (interface{}, error) {
			return srv.CreateProvider(ctx, r.(*iampb.CreateProviderRequest))
		}
		ctx := tenantctx.WithTenant(ctxWithBearer("tok"), "t1")
		req := &iampb.CreateProviderRequest{TenantId: "t1", Name: "idp", ClientId: "c", AutoProvision: true}
		_, err := UnaryAuthorizationInterceptor(authz)(ctx, req,
			&grpc.UnaryServerInfo{FullMethod: "/quicbaas.iam.v1.FederationService/CreateProvider"}, handler)
		require.NoError(t, err)
		mgr.AssertCalled(t, "RegisterProvider", mock.Anything, mock.Anything)
	})

	t.Run("update auto_provision", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(rebindStoredProvider(), nil)
		_, err := srv.UpdateProvider(callerContext("t1"), &iampb.UpdateProviderRequest{
			TenantId: "t1", ProviderId: "p1", Enabled: true, AutoProvision: true,
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "UpdateProvider", mock.Anything, mock.Anything)
	})
}
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
