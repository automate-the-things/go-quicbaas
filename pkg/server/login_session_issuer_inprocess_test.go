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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

var (
	errNoFactorInTenant = errors.New("no such factor in this tenant")
	errFactorRefused    = errors.New("factor read refused")
)

// tenantFactorService answers like the node's in-process auth-factor
// service: it finds a factor only in the tenant the context binds. It
// records the principal each read carried.
type tenantFactorService struct {
	factors map[string]map[string]*qrdbsdk.AuthFactor
	callers []*qrdbsdk.Identity
}

func (s *tenantFactorService) Get(ctx context.Context, factorID string) (*qrdbsdk.AuthFactor, error) {
	s.callers = append(s.callers, qrdbsdk.IdentityFromContext(ctx))
	tenantID, _ := qrdbsdk.TenantFromContext(ctx)
	if factor := s.factors[tenantID][factorID]; factor != nil {
		return factor, nil
	}
	return nil, errNoFactorInTenant
}

// refusingFactorClient refuses every read, as the node's client refuses the
// service principal in a tenant that is not its own, and records the caller.
type refusingFactorClient struct {
	qrdbtransport.UserAuthFactorClient
	callers []*qrdbsdk.Identity
}

func (c *refusingFactorClient) GetAuthFactor(ctx context.Context, _ *qrdbtransport.AuthFactorGetRequest) (*qrdbtransport.AuthFactorGetResponse, error) {
	c.callers = append(c.callers, qrdbsdk.IdentityFromContext(ctx))
	return nil, errFactorRefused
}

// anonymousNodeContext is the context go-qrdb hands a callback of a call that
// carried no principal: the node's binder put the service principal on it.
func anonymousNodeContext(ctx context.Context) context.Context {
	service := &qrdbsdk.Identity{Subject: "qrdb-service:quicbaas", TenantID: tenantctx.SystemTenantID}
	return context.WithValue(qrdbsdk.WithIdentity(ctx, service), anonymousCallKey{}, service)
}

func TestOIDCSessionIssuer_AnonymousLoginReadsTheFactorOwnerInProcess(t *testing.T) {
	provider, users := newTestOIDCProviderWithUsers(t)
	seedSessionUser(t, users, "acme", "user-42", []string{"admin"})
	owner, err := users.GetUserByUsername(context.Background(), "acme", "user-42")
	require.NoError(t, err)

	inProcess := &tenantFactorService{factors: map[string]map[string]*qrdbsdk.AuthFactor{
		"acme": {"factor-1": {ID: "factor-1", UserID: owner.ID}},
	}}
	nodeClient := &refusingFactorClient{}
	issuer := newOIDCSessionIssuer()
	issuer.SetProvider(provider)
	issuer.SetAuthFactorClient(nodeClient)
	issuer.SetInProcessAuthFactors(inProcess)

	token, _, err := issuer.Issue(anonymousNodeContext(context.Background()), passkeyUsernameIdentity("factor-1"))
	require.NoError(t, err)
	claims, err := provider.ValidateAccessToken(context.Background(), token)
	require.NoError(t, err)
	assert.Equal(t, owner.ID, claims.UserID)
	assert.Equal(t, []*qrdbsdk.Identity{nil}, inProcess.callers, "nobody is behind the read")
	assert.Empty(t, nodeClient.callers)
}

func TestOIDCSessionIssuer_CallerReadsTheFactorAsItself(t *testing.T) {
	provider, users := newTestOIDCProviderWithUsers(t)
	seedSessionUser(t, users, "acme", "user-42", []string{"admin"})

	inProcess := &tenantFactorService{factors: map[string]map[string]*qrdbsdk.AuthFactor{
		"acme": {"factor-1": {ID: "factor-1", UserID: 1}},
	}}
	nodeClient := &refusingFactorClient{}
	issuer := newOIDCSessionIssuer()
	issuer.SetProvider(provider)
	issuer.SetAuthFactorClient(nodeClient)
	issuer.SetInProcessAuthFactors(inProcess)

	caller := &qrdbsdk.Identity{Subject: "mallory", TenantID: "globex"}
	_, _, err := issuer.Issue(qrdbsdk.WithIdentity(context.Background(), caller), passkeyUsernameIdentity("factor-1"))
	require.ErrorIs(t, err, errFactorRefused)
	require.Len(t, nodeClient.callers, 1)
	assert.Same(t, caller, nodeClient.callers[0])
	assert.Empty(t, inProcess.callers, "a call with a principal never runs unchecked")
}

func TestOIDCSessionIssuer_AnonymousLoginWithAFactorOfAnotherTenantFails(t *testing.T) {
	provider, users := newTestOIDCProviderWithUsers(t)
	seedSessionUser(t, users, "acme", "user-42", []string{"admin"})
	owner, err := users.GetUserByUsername(context.Background(), "acme", "user-42")
	require.NoError(t, err)

	issuer := newOIDCSessionIssuer()
	issuer.SetProvider(provider)
	issuer.SetAuthFactorClient(&refusingFactorClient{})
	issuer.SetInProcessAuthFactors(&tenantFactorService{factors: map[string]map[string]*qrdbsdk.AuthFactor{
		"globex": {"factor-1": {ID: "factor-1", UserID: owner.ID}},
	}})

	_, _, err = issuer.Issue(anonymousNodeContext(context.Background()), passkeyUsernameIdentity("factor-1"))
	require.ErrorIs(t, err, errNoFactorInTenant)
	var unresolved *FactorOwnerUnresolvedError
	require.ErrorAs(t, err, &unresolved)
	assert.Equal(t, "factor-1", unresolved.FactorID)
}

func TestTokenRBACClient_AnonymousNodeCallResolvesAsTheSubject(t *testing.T) {
	inner := &recordingRBAC{perms: []qrdbtransport.PermissionInfo{{Name: "audit:query"}}}
	subject := &qrdbtransport.Identity{Subject: "alice", TenantID: "acme", Roles: []string{"role-1"}}

	perms, err := (&tokenRBACClient{RBACClient: inner}).ListPermissions(anonymousNodeContext(context.Background()), subject)
	require.NoError(t, err)
	assert.Equal(t, inner.perms, perms)
	require.Len(t, inner.calls, 1)
	assert.Equal(t, "ListOwnPermissions", inner.calls[0].method)
	assert.Equal(t, &qrdbsdk.Identity{Subject: "alice", TenantID: "acme", Roles: []string{"role-1"}}, inner.calls[0].caller)
}

func TestWithoutAnonymousPrincipal_RemovesOnlyTheServicePrincipalTheNodeBound(t *testing.T) {
	user := &qrdbsdk.Identity{Subject: "alice", TenantID: "acme"}
	service := &qrdbsdk.Identity{Subject: "qrdb-service:quicbaas", TenantID: tenantctx.SystemTenantID}
	tests := []struct {
		name string
		ctx  context.Context
		want *qrdbsdk.Identity
	}{
		{"no principal", context.Background(), nil},
		{"the principal the node bound", anonymousNodeContext(context.Background()), nil},
		{"a user", qrdbsdk.WithIdentity(context.Background(), user), user},
		{"a user set after the node bound the service principal", qrdbsdk.WithIdentity(anonymousNodeContext(context.Background()), user), user},
		{"a service principal the call carried itself", qrdbsdk.WithIdentity(context.Background(), service), service},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Same(t, tt.want, qrdbsdk.IdentityFromContext(withoutAnonymousPrincipal(tt.ctx)))
		})
	}
}
