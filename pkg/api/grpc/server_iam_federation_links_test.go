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
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const deleteProviderMethod = "/quicbaas.iam.v1.FederationService/DeleteProvider"

// runProviderDelete sends a delete of provider p1 in tenant t1 through the
// unary authorization interceptor with a token granted the given permissions.
// It reports whether the manager was asked to delete the provider.
func runProviderDelete(t *testing.T, linked bool, linkErr error, granted []string) (bool, error) {
	t.Helper()
	srv, mgr := newTestFederationServer(t)
	mgr.linkedProviders = map[string]bool{"p1": linked}
	mgr.hasLinksErr = linkErr

	deleted := false
	mgr.On("DeleteProvider", mock.Anything, "t1", "p1").
		Run(func(mock.Arguments) { deleted = true }).
		Return(nil).Maybe()

	authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
	for _, p := range granted {
		authz.granted[p] = true
	}
	handler := func(ctx context.Context, r interface{}) (interface{}, error) {
		return srv.DeleteProvider(ctx, r.(*iampb.DeleteProviderRequest))
	}
	ctx := tenantctx.WithTenant(ctxWithBearer("tok"), "t1")
	req := &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"}
	_, err := UnaryAuthorizationInterceptor(authz)(ctx, req, &grpc.UnaryServerInfo{FullMethod: deleteProviderMethod}, handler)
	return deleted, err
}

// TestFederationGRPCDeleteProviderWithLinksRequiresRolesAssign pins that a
// gRPC delete of a provider with linked accounts takes roles:assign on top of
// tenants:delete, and that a delete of a provider without links does not.
func TestFederationGRPCDeleteProviderWithLinksRequiresRolesAssign(t *testing.T) {
	deleteOnly := []string{"tenants:delete"}
	withAssign := []string{"tenants:delete", "roles:assign"}

	cases := []struct {
		name    string
		linked  bool
		granted []string
		allowed bool
	}{
		{"linked without roles:assign", true, deleteOnly, false},
		{"linked with roles:assign", true, withAssign, true},
		{"unlinked without roles:assign", false, deleteOnly, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deleted, err := runProviderDelete(t, tc.linked, nil, tc.granted)
			if tc.allowed {
				require.NoError(t, err)
				assert.True(t, deleted)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, deleted, "a refused delete must not reach the manager")
		})
	}
}

// TestFederationGRPCDeleteProviderFailsClosed pins that the delete is refused
// when the link question errors or no grant checker is bound.
func TestFederationGRPCDeleteProviderFailsClosed(t *testing.T) {
	t.Run("link lookup error", func(t *testing.T) {
		deleted, err := runProviderDelete(t, false, stderrors.New("store unavailable"),
			[]string{"tenants:delete", "roles:assign"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, deleted)
	})

	t.Run("no grant checker bound", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.linkedProviders = map[string]bool{"p1": true}

		_, err := srv.DeleteProvider(callerContext("t1"), &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		mgr.AssertNotCalled(t, "DeleteProvider", mock.Anything, mock.Anything, mock.Anything)
	})
}

// TestFederationServer_CreateProvider_SurvivingLinksRefused pins that a
// registration the manager refuses because links still name the provider ID
// is reported as a failed precondition.
func TestFederationServer_CreateProvider_SurvivingLinksRefused(t *testing.T) {
	for _, undecided := range []bool{false, true} {
		srv, mgr := newTestFederationServer(t)
		mgr.On("RegisterProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).Return(&dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   "iam.federation.register",
			Err:  &iam.ProviderLinksRemainError{ProviderID: "p1", Undecided: undecided},
		})

		_, err := srv.CreateProvider(callerContext("t1"), &iampb.CreateProviderRequest{
			Id: "p1", TenantId: "t1", Name: "idp", ClientId: "client",
			Type: iampb.ProviderType_PROVIDER_TYPE_OIDC, IssuerUrl: "https://idp.example.com",
		})
		require.Error(t, err)
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
		assert.Contains(t, status.Convert(err).Message(), "p1")
	}
}
