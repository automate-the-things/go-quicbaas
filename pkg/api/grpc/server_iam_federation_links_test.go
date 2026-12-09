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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/authzmap"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const deleteProviderMethod = "/quicbaas.iam.v1.FederationService/DeleteProvider"

// failingProviderLinks is a link store whose provider-wide lookup fails.
type failingProviderLinks struct {
	*iam.MemoryFederationStorage
}

func (failingProviderLinks) HasLinksForProvider(context.Context, string, string) (bool, error) {
	return false, stderrors.New("store unavailable")
}

// newProviderDeleteServer builds a federation server over a real federation
// manager holding provider p1 in tenant t1, linked to an account when linked
// is set.
func newProviderDeleteServer(t *testing.T, links iam.FederationStorage, linked bool) (*FederationServer, *iam.MemoryProviderStorage) {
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
	require.NoError(t, providers.CreateProvider(ctx, &iam.ExternalProvider{
		ID: "p1", TenantID: "t1", Name: "idp", Type: iam.ProviderTypeOIDC,
		Enabled: true, ClientID: "client", IssuerURL: "https://idp.example.com",
	}))
	if linked {
		require.NoError(t, links.CreateLink(ctx, &iam.FederatedIdentity{
			ID: "link-1", UserID: 501, TenantID: "t1", ProviderID: "p1", ExternalID: "ext-1", LastLogin: time.Now(),
		}))
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	return NewFederationServer(mgr, log), providers
}

// runProviderDelete sends a delete of provider p1 in tenant t1 through the
// unary authorization interceptor with a token granted the given permissions.
// It reports whether the provider was deleted.
func runProviderDelete(t *testing.T, links iam.FederationStorage, linked bool, granted []string) (bool, error) {
	t.Helper()
	srv, providers := newProviderDeleteServer(t, links, linked)

	authz := &grantSetAuthorizer{token: "tok", granted: map[string]bool{}}
	for _, p := range granted {
		authz.granted[p] = true
	}
	handler := func(ctx context.Context, r interface{}) (interface{}, error) {
		return srv.DeleteProvider(ctx, r.(*iampb.DeleteProviderRequest))
	}
	ctx := tenantctx.WithTenant(ctxWithBearer("tok"), "t1")
	req := &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"}
	_, err := UnaryAuthorizationInterceptor(authz, WithRBACAuthorizer(allowRBAC{}))(ctx, req, &grpc.UnaryServerInfo{FullMethod: deleteProviderMethod}, handler)
	_, getErr := providers.GetProvider(context.Background(), "t1", "p1")
	return getErr != nil, err
}

// TestFederationGRPCDeleteProviderWithLinksRequiresRolesAssign pins that a
// gRPC delete of a provider with linked accounts takes roles:assign on top of
// the method's grant, decided by the federation manager with the interceptor's
// grant checker, and that a delete of a provider without links does not.
func TestFederationGRPCDeleteProviderWithLinksRequiresRolesAssign(t *testing.T) {
	deleteGrant := federationOpGrant(t, authzmap.ProviderDelete)
	deleteOnly := []string{deleteGrant}
	withAssign := []string{deleteGrant, "roles:assign"}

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
			deleted, err := runProviderDelete(t, iam.NewMemoryFederationStorage(), tc.linked, tc.granted)
			if tc.allowed {
				require.NoError(t, err)
				assert.True(t, deleted)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.False(t, deleted, "a refused delete keeps the provider")
		})
	}
}

// TestFederationGRPCDeleteProviderFailsClosed pins that the delete is refused
// when the link question errors or no grant checker is bound.
func TestFederationGRPCDeleteProviderFailsClosed(t *testing.T) {
	t.Run("link lookup error", func(t *testing.T) {
		deleted, err := runProviderDelete(t, failingProviderLinks{iam.NewMemoryFederationStorage()}, false,
			[]string{federationOpGrant(t, authzmap.ProviderDelete), "roles:assign"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.NotContains(t, status.Convert(err).Message(), "store unavailable")
		assert.False(t, deleted)
	})

	t.Run("no grant checker bound", func(t *testing.T) {
		srv, providers := newProviderDeleteServer(t, iam.NewMemoryFederationStorage(), true)

		_, err := srv.DeleteProvider(callerContext("t1"), &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		_, getErr := providers.GetProvider(context.Background(), "t1", "p1")
		assert.NoError(t, getErr, "a refused delete keeps the provider")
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
