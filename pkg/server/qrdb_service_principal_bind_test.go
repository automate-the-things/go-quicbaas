//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newBinderServer returns a server whose embedded node carries the service
// principal, as production builds it.
func newBinderServer(t *testing.T) *Server {
	t.Helper()
	srv := withTempServer(t)
	node := buildMemoryStandaloneNode(t,
		qrdbnode.WithServicePrincipal(quicbaasServicePrincipal),
		qrdbnode.WithContextBinder(srv.bindServicePrincipalWhenAnonymous),
	)
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	return srv
}

func TestBindServicePrincipalWhenAnonymous_RefusesAnAnonymousTenantCall(t *testing.T) {
	srv := newBinderServer(t)

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	got, err := srv.bindServicePrincipalWhenAnonymous(ctx)

	var refused *AnonymousTenantCallError
	require.True(t, errors.As(err, &refused), "got %v, want an AnonymousTenantCallError", err)
	require.Equal(t, "tenant-a", refused.TenantID)
	require.Nil(t, got)
}

func TestBindServicePrincipalWhenAnonymous_BindsTheServicePrincipalForTheSystemTenant(t *testing.T) {
	srv := newBinderServer(t)

	for name, ctx := range map[string]context.Context{
		"system tenant bound": tenantctx.WithSystem(context.Background()),
		"no tenant bound":     context.Background(),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := srv.bindServicePrincipalWhenAnonymous(ctx)
			require.NoError(t, err)
			identity := qrdbsdk.IdentityFromContext(got)
			require.NotNil(t, identity, "an anonymous platform call was not bound to the service principal")
			require.Equal(t, qrdbsdk.SystemTenantID, identity.TenantID)
		})
	}
}

func TestBindServicePrincipalWhenAnonymous_KeepsTheCallersIdentity(t *testing.T) {
	srv := newBinderServer(t)

	caller := &qrdbsdk.Identity{Subject: "alice", TenantID: "tenant-a"}
	ctx := tenantctx.WithTenant(qrdbsdk.WithIdentity(context.Background(), caller), "tenant-a")
	got, err := srv.bindServicePrincipalWhenAnonymous(ctx)
	require.NoError(t, err)
	require.Same(t, caller, qrdbsdk.IdentityFromContext(got))
}
