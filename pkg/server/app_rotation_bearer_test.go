//go:build rest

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
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// TestAppRotation_LoginClaimDenyRefusesBearer: a policy that denies a value of
// a login claim refuses the rotation of an application that holds the denied
// permission, when the caller's signed bearer carries that value. The bearer
// arrives through the gRPC interceptor, the REST authenticator and the
// platform bearer authenticator. A bearer with another value rotates.
func TestAppRotation_LoginClaimDenyRefusesBearer(t *testing.T) {
	f := newAppRotationFixture(t)
	service := f.registerApp(t, "service", "kv:get").ClientID

	now := time.Unix(1_700_000_000, 0)
	issuer := newPlatformBearerTestIssuer(t, "platform-kid")
	validator, err := platformtoken.NewValidator(platformtoken.Options{
		Issuer:       "https://issuer.example",
		Audience:     "https://quicbaas.example",
		JWKS:         issuer.jwks(),
		Clock:        func() time.Time { return now },
		ModeResolver: func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOffline },
	})
	require.NoError(t, err)

	rotate := func(ctx context.Context) error {
		_, err := f.apps.RotateSecretInTenant(ctx, "acme", f.app.ClientID)
		return err
	}
	unary := grpcapi.UnaryAuthorizationInterceptor(validator,
		grpcapi.WithRBACAuthorizer(&qrdbGRPCRBACAuthorizer{server: f.s}))
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	restServer, err := rest.NewServer(testutil.NewMockQuicBaaS(), rest.DefaultConfig(), log)
	require.NoError(t, err)
	restServer.SetModuleTokenAuthorizer(validator)
	platform := &platformBearerAuthenticator{validator: validator}

	transports := map[string]func(authorization string) error{
		"grpc": func(authorization string) error {
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", authorization))
			_, err := unary(ctx, nil,
				&ggrpc.UnaryServerInfo{FullMethod: "/quicbaas.iam.v1.IAMService/RotateAppSecret"},
				func(ctx context.Context, _ any) (any, error) { return nil, rotate(ctx) })
			return err
		},
		"rest": func(authorization string) error {
			req := httptest.NewRequest("POST", "/api/v1/tenants/acme/apps/"+f.app.ClientID+"/rotate-secret", nil)
			req.Header.Set("Authorization", authorization)
			identity, err := restServer.AuthenticateHTTP(req)
			require.NoError(t, err)
			return rotate(qrdbsdk.WithIdentity(req.Context(), identity))
		},
		"platform bearer": func(authorization string) error {
			identity, err := platform.authenticateAuthorization(context.Background(), authorization)
			require.NoError(t, err)
			return rotate(qrdbsdk.WithIdentity(context.Background(), identity))
		},
	}

	for _, claim := range []struct{ name, denied, allowed string }{
		{"auth_method", "password", "mtls"},
		{"attest_level", "none", "hardware"},
	} {
		policy := abacTestPolicy("deny-login-claim", "acme", service, "kv", iam.EffectDeny)
		policy.Spec.Rules[0].When = []iam.Condition{{
			Expression: "subject.attrs." + claim.name + " == '" + claim.denied + "'",
		}}
		deny, err := policyToABAC(policy)
		require.NoError(t, err)
		require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{deny}))

		bearer := func(value string) string {
			return "Bearer " + issuer.sign(t, platformBearerTestClaims{
				issuer:   "https://issuer.example",
				audience: []string{"https://quicbaas.example"},
				subject:  service,
				tenant:   "acme",
				scopes:   []string{"tenants:update", "kv:get"},
				expires:  now.Add(10 * time.Minute),
				issued:   now,
				login:    map[string]any{claim.name: value},
			})
		}
		for name, call := range transports {
			t.Run(claim.name+"/"+name, func(t *testing.T) {
				require.ErrorIs(t, call(bearer(claim.denied)), iam.ErrScopeNotGrantable)
				require.NoError(t, call(bearer(claim.allowed)))
			})
		}
	}
}
