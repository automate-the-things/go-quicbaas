//go:build !integration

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

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

func TestQRDBGRPCRBACAuthorizer_NoNodeFailsClosed(t *testing.T) {
	err := (&qrdbGRPCRBACAuthorizer{server: &Server{}}).Authorize(
		context.Background(), &qrdbtransport.Identity{Subject: "alice", TenantID: "t1"}, "kv", "put")

	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, err, &unavailable)
}

func TestQRDBGRPCRBACAuthorizer_DelegatesToQRDB(t *testing.T) {
	const tenant = "acme"
	s, node := newABACTestServer(t, true)
	grant, err := policyToABAC(abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow))
	require.NoError(t, err)
	require.NoError(t, node.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{grant}))
	rbac := &qrdbGRPCRBACAuthorizer{server: s}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)

	require.NoError(t, rbac.Authorize(ctx, &qrdbtransport.Identity{Subject: "alice", TenantID: tenant}, "kv/orders", "read"),
		"a granted identity is allowed")

	err = rbac.Authorize(ctx, &qrdbtransport.Identity{Subject: "bob", TenantID: tenant}, "kv/orders", "read")
	require.Error(t, err, "an ungranted identity is denied")
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	assert.True(t, errors.As(err, &rbacDenied) || errors.As(err, &abacDenied),
		"the denial is go-qrdb's typed denial, which the gate maps to PermissionDenied: %v", err)
}

// TestGRPCAuthorizationInterceptors_InstallsQRDBAuthorizer runs the gate the
// server builds under RequireAuthz on a mapped method, on a Server with no
// qrdb node: an unaccepted token is refused before go-qrdb is asked, and no
// call reaches the handler.
func TestGRPCAuthorizationInterceptors_InstallsQRDBAuthorizer(t *testing.T) {
	provider := newTestOIDCProvider(t)
	s := &Server{
		logger:          newGRPCAuthzTestLogger(t),
		config:          &config.Config{Security: config.SecurityConfig{RequireAuthz: true}},
		quicBaaSService: &grpcOIDCGetterService{provider: provider},
	}
	unary, stream, err := s.grpcAuthorizationInterceptors()
	require.NoError(t, err)
	require.NotNil(t, unary)
	require.NotNil(t, stream)

	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.New(map[string]string{"authorization": "Bearer tok-test"}))
	reached := false
	_, err = unary(ctx, nil, &ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
		func(context.Context, interface{}) (interface{}, error) {
			reached = true
			return "ok", nil
		})
	require.Error(t, err)
	assert.False(t, reached, "the handler is not reached")
	assert.Contains(t, []codes.Code{codes.Unauthenticated, codes.Unavailable}, status.Code(err))
}

// scopedTokenValidator stands in for the platform-token Validator: it
// approves a roleless client-credentials app token ("tok-app") for kv:put and
// returns the scopes it was given as the token's verified scp.
type scopedTokenValidator struct{ scopes []string }

var _ grpcapi.GRPCValidatorAuthorizer = (*scopedTokenValidator)(nil)

func (v *scopedTokenValidator) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	if token != "tok-app" || requiredPerm != "kv:put" {
		return nil, errors.New("scopedTokenValidator: token refused")
	}
	return &platformtoken.AuthorizedContext{Subject: "app-1", TenantID: "acme", Scopes: v.scopes}, nil
}

// TestGRPCGate_RolelessScopedAppTokenWithRealAuthorizer: a roleless app token
// carries its permissions only in scp. The gRPC gate must hand those verified
// scopes to go-qrdb's real authorizer, which decides on them.
func TestGRPCGate_RolelessScopedAppTokenWithRealAuthorizer(t *testing.T) {
	s, _ := newABACTestServer(t, false)
	require.NotNil(t, s.capturedNodeAuthorizer())

	call := func(scopes []string) (bool, error) {
		unary := grpcapi.UnaryAuthorizationInterceptor(&scopedTokenValidator{scopes: scopes},
			grpcapi.WithRBACAuthorizer(&qrdbGRPCRBACAuthorizer{server: s}))
		ctx := metadata.NewIncomingContext(context.Background(),
			metadata.New(map[string]string{"authorization": "Bearer tok-app"}))
		reached := false
		_, err := unary(ctx, nil, &ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.v1.QuicBaaS/Put"},
			func(context.Context, interface{}) (interface{}, error) {
				reached = true
				return "ok", nil
			})
		return reached, err
	}

	t.Run("scoped app token is allowed", func(t *testing.T) {
		reached, err := call([]string{"kv:put"})
		require.NoError(t, err)
		assert.True(t, reached, "the handler is reached")
	})

	t.Run("scope the token lacks is refused by go-qrdb", func(t *testing.T) {
		reached, err := call([]string{"kv:get"})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.False(t, reached, "the handler is not reached")
	})
}
