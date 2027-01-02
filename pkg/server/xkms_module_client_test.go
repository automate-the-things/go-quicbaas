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
	"crypto/sha256"
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/user"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// newEnforcingNode boots an embedded node that authorizes every call, as the
// daemon runs it, and wires the server's client to it.
func newEnforcingNode(t *testing.T) *Server {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Security.RequireAuthz = true
	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init")
	t.Cleanup(func() { assert.NoError(t, srv.stopQRDBNode(), "stopping the qrdb node") })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	return srv
}

// bindCertHolder stores a user holding a certificate in tenant and returns
// the user's id and the certificate's thumbprint.
func bindCertHolder(t *testing.T, srv *Server, tenant string) (uint64, string) {
	t.Helper()
	ctx := qrdbsdk.ContextWithTenant(context.Background(), tenant)
	users := srv.GetQRDBUserServicer()
	require.NotNil(t, users)
	u, err := users.CreateUser(ctx, &qrdbsdk.CreateUserRequest{
		Username:  "holder",
		Email:     "holder@" + tenant + ".test",
		TenantID:  tenant,
		Lifecycle: qrdbsdk.LifecycleActive,
	})
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(tenant))
	thumbprint := base64.RawURLEncoding.EncodeToString(sum[:])
	_, err = users.AddCertBinding(ctx, u.ID, thumbprint, time.Now().Add(time.Hour).Unix())
	require.NoError(t, err)
	return u.ID, thumbprint
}

// TestXKMSModuleQRDBClient_CertHolderLookup proves the module's client finds
// a certificate's holder without a caller in the tenant the call binds and in
// no other, and lifts nothing else.
func TestXKMSModuleQRDBClient_CertHolderLookup(t *testing.T) {
	const tenantA, tenantB = "holder-a", "holder-b"
	srv := newEnforcingNode(t)
	id, thumbprint := bindCertHolder(t, srv, tenantA)
	users := srv.xkmsModuleQRDBClient().Users()
	inA := qrdbsdk.ContextWithTenant(context.Background(), tenantA)
	inB := qrdbsdk.ContextWithTenant(context.Background(), tenantB)

	t.Run("found in the holder's tenant", func(t *testing.T) {
		u, err := users.GetUserByCertThumbprint(inA, thumbprint)
		require.NoError(t, err)
		require.Equal(t, id, u.ID)
		require.Equal(t, tenantA, u.TenantID)
	})
	t.Run("not found in another tenant", func(t *testing.T) {
		u, err := users.GetUserByCertThumbprint(inB, thumbprint)
		var notFound *user.UserNotFoundError
		require.ErrorAs(t, err, &notFound)
		require.Nil(t, u)
	})
	t.Run("a principal of another tenant is refused", func(t *testing.T) {
		ctx := qrdbsdk.WithIdentity(inA, &qrdbsdk.Identity{Subject: "admin-b", TenantID: tenantB})
		u, err := users.GetUserByCertThumbprint(ctx, thumbprint)
		var denied *qrdbsdk.PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		require.Nil(t, u)
	})
	t.Run("no tenant bound takes the node's client", func(t *testing.T) {
		_, want := srv.GetQRDBNodeClient().Users().GetUserByCertThumbprint(context.Background(), thumbprint)
		require.Error(t, want)
		u, err := users.GetUserByCertThumbprint(context.Background(), thumbprint)
		require.Equal(t, want, err)
		require.Nil(t, u)
	})
	t.Run("another user call without a caller is refused", func(t *testing.T) {
		u, err := users.GetUser(inA, id)
		var denied *qrdbsdk.PermissionDeniedError
		require.ErrorAs(t, err, &denied)
		require.Nil(t, u)
	})
}

// TestXKMSModuleQRDBClient_NoTenantBoundNeverReachesTheInProcessLookup proves
// the routing itself: only a call with a tenant and no principal is answered
// by the in-process lookup.
func TestXKMSModuleQRDBClient_NoTenantBoundNeverReachesTheInProcessLookup(t *testing.T) {
	srv := newEnforcingNode(t)
	tr, ok := srv.xkmsModuleQRDBClient().Users().(*xkmsModuleTransport)
	require.True(t, ok, "the module's client carries its own transport")
	spy := &spyCertHolders{}
	tr.holders = spy

	_, _ = tr.GetUserByCertThumbprint(context.Background(), "tp")
	require.Zero(t, spy.calls)
	bound := qrdbsdk.ContextWithTenant(context.Background(), "holder-a")
	_, _ = tr.GetUserByCertThumbprint(qrdbsdk.WithIdentity(bound, &qrdbsdk.Identity{Subject: "u", TenantID: "holder-a"}), "tp")
	require.Zero(t, spy.calls)
	_, err := tr.GetUserByCertThumbprint(bound, "tp")
	require.NoError(t, err)
	require.Equal(t, 1, spy.calls)
}

// TestXKMSModuleQRDBClient_FollowsTheNode proves the client is nil without a
// node and serves the current one after it returns.
func TestXKMSModuleQRDBClient_FollowsTheNode(t *testing.T) {
	srv := newEnforcingNode(t)
	node := srv.getQRDBNode()
	srv.setQRDBNode(nil)
	require.Nil(t, srv.xkmsModuleQRDBClient())
	srv.setQRDBNode(node)

	_, thumbprint := bindCertHolder(t, srv, "holder-a")
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "holder-a")
	_, err := srv.xkmsModuleQRDBClient().Users().GetUserByCertThumbprint(ctx, thumbprint)
	require.NoError(t, err)
}

// TestXKMSModuleServiceContext proves the module's own storage calls run in
// the system tenant when no caller is behind them, and that a caller's
// principal and tenant are left as they are.
func TestXKMSModuleServiceContext(t *testing.T) {
	bound := qrdbsdk.ContextWithTenant(context.Background(), "holder-a")
	for name, ctx := range map[string]context.Context{"unbound": context.Background(), "bound": bound} {
		t.Run(name, func(t *testing.T) {
			got, err := xkmsModuleServiceContext(ctx)
			require.NoError(t, err)
			tenant, ok := qrdbsdk.TenantFromContext(got)
			require.True(t, ok)
			require.Equal(t, qrdbsdk.SystemTenantID, tenant)
			require.Nil(t, qrdbsdk.IdentityFromContext(got))
		})
	}

	id := &qrdbsdk.Identity{Subject: "u", TenantID: "holder-a"}
	got, err := xkmsModuleServiceContext(qrdbsdk.WithIdentity(bound, id))
	require.NoError(t, err)
	tenant, _ := qrdbsdk.TenantFromContext(got)
	require.Equal(t, "holder-a", tenant)
	require.Same(t, id, qrdbsdk.IdentityFromContext(got))
}

// spyCertHolders counts the lookups that reach the in-process user service.
type spyCertHolders struct{ calls int }

func (s *spyCertHolders) GetUserByCertThumbprint(context.Context, string) (*transport.User, error) {
	s.calls++
	return nil, nil
}
