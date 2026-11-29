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
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A server that enforces no authorization (RequireAuthz false) installs
// UnaryAuthorizationDisabledInterceptor: a tenant-scoped caller without a
// bearer token rebinds a linked provider and deletes a linked provider, as
// every other RPC on that server is admitted.
func TestAuthorizationDisabled_ProviderRebindAndLinkedDelete(t *testing.T) {
	disabled := UnaryAuthorizationDisabledInterceptor()

	t.Run("rebind of a linked, role-granting provider", func(t *testing.T) {
		srv, mgr := newTestFederationServer(t)
		mgr.linkedProviders = map[string]bool{"p1": true}
		var saved *iam.ExternalProvider
		mgr.On("GetProvider", mock.Anything, "t1", "p1").Return(rebindStoredProvider(), nil)
		mgr.On("UpdateProvider", mock.Anything, mock.AnythingOfType("*iam.ExternalProvider")).
			Run(func(args mock.Arguments) { saved = args.Get(1).(*iam.ExternalProvider) }).
			Return(nil)

		req := &iampb.UpdateProviderRequest{
			TenantId: "t1", ProviderId: "p1", Enabled: true, IssuerUrl: "https://other.example.com",
		}
		handler := func(ctx context.Context, r interface{}) (interface{}, error) {
			return srv.UpdateProvider(ctx, r.(*iampb.UpdateProviderRequest))
		}
		ctx := tenantctx.WithTenant(context.Background(), "t1")
		_, err := disabled(ctx, req, &grpc.UnaryServerInfo{FullMethod: updateProviderMethod}, handler)
		require.NoError(t, err)
		require.NotNil(t, saved)
		assert.Equal(t, "https://other.example.com", saved.IssuerURL)
	})

	t.Run("delete of a linked provider", func(t *testing.T) {
		links := iam.NewMemoryFederationStorage()
		srv, providers := newProviderDeleteServer(t, links, true)
		handler := func(ctx context.Context, r interface{}) (interface{}, error) {
			return srv.DeleteProvider(ctx, r.(*iampb.DeleteProviderRequest))
		}
		ctx := tenantctx.WithTenant(context.Background(), "t1")
		req := &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"}
		_, err := disabled(ctx, req, &grpc.UnaryServerInfo{FullMethod: deleteProviderMethod}, handler)
		require.NoError(t, err)
		_, getErr := providers.GetProvider(context.Background(), "t1", "p1")
		assert.Error(t, getErr, "the provider is deleted")
		_, linkErr := links.GetLink(context.Background(), "link-1")
		assert.Error(t, linkErr, "its links go with it")
	})

	t.Run("enforcing server still refuses without the grant", func(t *testing.T) {
		removed, err := runProviderDelete(t, iam.NewMemoryFederationStorage(), true, []string{"tenants:delete"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, removed)
	})
}
