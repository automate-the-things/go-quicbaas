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

package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/kmstenant"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// signOutComponents are the IAM parts a sign-out reads; any other part is nil.
type signOutComponents struct {
	service.IAMComponents
	provider *iam.OIDCProvider
	users    *iam.IdentityStore
	sessions iam.SessionManager
}

func (c *signOutComponents) GetOIDCProvider() *iam.OIDCProvider    { return c.provider }
func (c *signOutComponents) GetIdentityStore() *iam.IdentityStore  { return c.users }
func (c *signOutComponents) GetSessionManager() iam.SessionManager { return c.sessions }

// signOutService is the real service facade over the provider, the accounts and
// the session records of the fixture.
func (f *sessionEndFixture) signOutService() service.QuicBaaS {
	f.t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "fatal", Format: "console", Output: "stdout"})
	require.NoError(f.t, err)
	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(log)).
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&unusedRaftNode{}).
		WithKMSManager(kmstenant.NewManager()).
		Build()
	require.NoError(f.t, err)
	f.t.Cleanup(func() { require.NoError(f.t, svc.Close()) })
	setter, ok := svc.(interface{ SetIAMProvider(service.IAMComponents) })
	require.True(f.t, ok, "%T", svc)
	setter.SetIAMProvider(&signOutComponents{
		provider: f.provider,
		users:    iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: f.tokens, RoleStorage: f.tokens}),
		sessions: f.mgr,
	})
	return svc
}

func (f *sessionEndFixture) signOutTransport() *Transport {
	f.t.Helper()
	tr, err := New(f.signOutService())
	require.NoError(f.t, err)
	return tr
}

func signOut(ctx context.Context, tr *Transport, tokens *endTokens) error {
	_, err := tr.Request(ctx, authServiceName, "Logout", &service.LogoutRequest{AccessToken: tokens.access})
	return err
}

// A caller that the process names only by its identity signs out: both
// credentials of that login end and another account's stand.
func TestLogout_IdentitySignsOut(t *testing.T) {
	f := newSessionEndFixture(t)
	own, foreign := f.login(endUserID, "sid-a"), f.login(10002, "sid-o")

	require.NoError(t, signOut(userRoleContext(), f.signOutTransport(), own))
	f.requireEnded("sign-out", own)
	f.requireLive("another account", foreign)
}

// An identity does not sign another account out.
func TestLogout_IdentityOfAnotherAccountRefused(t *testing.T) {
	f := newSessionEndFixture(t)
	foreign := f.login(10002, "sid-o")

	require.Error(t, signOut(userRoleContext(), f.signOutTransport(), foreign))
	f.requireLive("another account", foreign)
}

// An identity and a Subject that name different callers are refused before the
// service is asked, whichever of them owns the login.
func TestLogout_DifferentCallersRefused(t *testing.T) {
	for name, second := range map[string]*qrdbsdk.Identity{
		"another account": {Subject: "bob", TenantID: endTenant},
		"another tenant":  {Subject: "alice", TenantID: "t-2"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSessionEndFixture(t)
			own, foreign := f.login(endUserID, "sid-a"), f.login(10002, "sid-o")
			svc := f.signOutService()
			tr, err := New(svc)
			require.NoError(t, err)
			ctx := auth.SubjectIntoContext(userRoleContext(), auth.SubjectFromIdentity(second))
			for _, tokens := range []*endTokens{own, foreign} {
				_, err := handleLogout(ctx, svc, &service.LogoutRequest{AccessToken: tokens.access})
				requireDenied(t, err)
				err = signOut(ctx, tr, tokens)
				require.Error(t, err)
				assert.Equal(t, sdkerrors.CodeForbidden, sdkerrors.Code(err))
			}
			f.requireLive("own login", own)
			f.requireLive("another account", foreign)
		})
	}
}

// A call without a caller, or with one that is not authenticated, is refused.
func TestLogout_WithoutCallerRefused(t *testing.T) {
	f := newSessionEndFixture(t)
	own := f.login(endUserID, "sid-a")
	tr := f.signOutTransport()

	err := signOut(context.Background(), tr, own)
	require.Error(t, err)
	assert.Equal(t, sdkerrors.CodeUnauthorized, sdkerrors.Code(err))
	f.requireLive("no caller", own)

	require.Error(t, signOut(auth.SubjectIntoContext(context.Background(),
		interfaces.Subject{ID: "alice", TenantID: endTenant}), tr, own))
	f.requireLive("unauthenticated caller", own)
}

// contextLogout records the context the service is called with.
type contextLogout struct {
	*mockQuicBaaS
	ctx context.Context
}

func (c *contextLogout) Logout(ctx context.Context, _ *service.LogoutRequest) (*service.LogoutResponse, error) {
	c.ctx = ctx
	return &service.LogoutResponse{}, nil
}

// The service sees the caller of the identity as the Subject and still sees the
// identity; a Subject that is already there stays as it is.
func TestLogout_ContextOfTheService(t *testing.T) {
	svc := &contextLogout{mockQuicBaaS: &mockQuicBaaS{}}
	_, err := handleLogout(userRoleContext(), svc, &service.LogoutRequest{})
	require.NoError(t, err)
	subject, ok := auth.SubjectFromContext(svc.ctx)
	require.True(t, ok)
	assert.Equal(t, auth.SubjectFromIdentity(qrdbsdk.IdentityFromContext(userRoleContext())), subject)
	assert.Equal(t, qrdbsdk.IdentityFromContext(userRoleContext()), qrdbsdk.IdentityFromContext(svc.ctx))

	own := interfaces.Subject{ID: "alice", TenantID: endTenant, Authenticated: true, Roles: []string{"auditor"}}
	_, err = handleLogout(auth.SubjectIntoContext(userRoleContext(), own), svc, &service.LogoutRequest{})
	require.NoError(t, err)
	subject, ok = auth.SubjectFromContext(svc.ctx)
	require.True(t, ok)
	assert.Equal(t, own, subject)
}
