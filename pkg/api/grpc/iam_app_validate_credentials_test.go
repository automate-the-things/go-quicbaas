// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// newAppCredentialsServer returns an IAMServer over a real AppManager, with
// one app registered in t1 and one in t2.
func newAppCredentialsServer(t *testing.T) (srv *IAMServer, mine, foreign *iam.Application) {
	t.Helper()
	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil)
	register := func(tenantID string) *iam.Application {
		app, err := apps.RegisterApp(context.Background(), tenantID, iam.RegisterAppOptions{
			Name: "app of " + tenantID, RedirectURIs: []string{"https://app.example/callback"},
		})
		require.NoError(t, err)
		return app
	}
	mine, foreign = register("t1"), register("t2")
	return NewIAMServer(NewIAMServiceAdapter(nil, nil, nil, apps, nil, nil), newTestLogger()), mine, foreign
}

func TestIAMServer_ValidateAppCredentials_FollowsRotation(t *testing.T) {
	srv, mine, _ := newAppCredentialsServer(t)
	ctx := callerContext("t1")
	check := func(secret string) bool {
		t.Helper()
		resp, err := srv.ValidateAppCredentials(ctx, &iampb.ValidateAppCredentialsRequest{TenantId: "t1", ClientId: mine.ClientID, ClientSecret: secret})
		require.NoError(t, err)
		return resp.Valid
	}
	require.True(t, check(mine.ClientSecret), "the registered secret")

	rotated, err := srv.RotateAppSecret(ctx, &iampb.RotateAppSecretRequest{TenantId: "t1", ClientId: mine.ClientID})
	require.NoError(t, err)
	assert.True(t, check(rotated.ClientSecret), "the new secret")
	assert.False(t, check(mine.ClientSecret), "the replaced secret")
}

func TestIAMServer_ValidateAppCredentials_RefusalsAreOneAnswer(t *testing.T) {
	srv, mine, foreign := newAppCredentialsServer(t)
	for name, pair := range map[string][2]string{
		"wrong secret":             {mine.ClientID, "sk_guess"},
		"unknown client":           {"app_t1_absent", mine.ClientSecret},
		"client of another tenant": {foreign.ClientID, foreign.ClientSecret},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := srv.ValidateAppCredentials(callerContext("t1"),
				&iampb.ValidateAppCredentialsRequest{TenantId: "t1", ClientId: pair[0], ClientSecret: pair[1]})
			require.NoError(t, err)
			assert.False(t, resp.Valid)
		})
	}
}

func TestIAMServer_ValidateAppCredentials_NamingAnotherTenantIsRefused(t *testing.T) {
	srv, _, foreign := newAppCredentialsServer(t)
	_, err := srv.ValidateAppCredentials(callerContext("t1"),
		&iampb.ValidateAppCredentialsRequest{TenantId: "t2", ClientId: foreign.ClientID, ClientSecret: foreign.ClientSecret})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
}
