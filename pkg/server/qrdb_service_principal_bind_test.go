//go:build !integration

package server

import (
	"context"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newServicePrincipalNode returns a server whose embedded node carries the
// service principal and refuses an anonymous call, as production builds it.
func newServicePrincipalNode(t *testing.T) (*Server, *qrdbnode.Node) {
	t.Helper()
	registerQuicbaasServicePrincipalGrant()
	srv := withTempServer(t)
	node := buildMemoryStandaloneNode(t,
		qrdbnode.WithServicePrincipal(quicbaasServicePrincipal),
		qrdbnode.WithContextBinder(refuseAnonymousCall),
	)
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	return srv, node
}

// requireAnonymousPutRefused asserts that a key-value write through the
// node's embedded client, carrying no identity, is refused and stores
// nothing.
func requireAnonymousPutRefused(t *testing.T, ctx context.Context) {
	t.Helper()
	srv, node := newServicePrincipalNode(t)
	require.Nil(t, qrdbsdk.IdentityFromContext(ctx))

	const key = "anonymous-refusal/key"
	err := node.Client().KV().Put(ctx, key, []byte("v"))
	var refused *AnonymousCallError
	require.ErrorAs(t, err, &refused, "a call with no identity ran on the embedded node")

	bound, err := nodeServiceContext(srv.getQRDBNode())(context.Background())
	require.NoError(t, err)
	exists, err := node.Client().KV().Exists(bound, key)
	require.NoError(t, err)
	require.False(t, exists, "a refused anonymous write stored its key")
}

func TestAnonymousCall_IsRefusedWithNoTenantBound(t *testing.T) {
	requireAnonymousPutRefused(t, context.Background())
}

func TestAnonymousCall_IsRefusedWithTheSystemTenantBound(t *testing.T) {
	requireAnonymousPutRefused(t, tenantctx.WithSystem(context.Background()))
}

func TestAnonymousCall_IsRefusedWithAnotherTenantBound(t *testing.T) {
	requireAnonymousPutRefused(t, tenantctx.WithTenant(context.Background(), "tenant-a"))
}

// TestPlatformTask_BindsTheServicePrincipalAndRuns runs platform work that
// binds the service principal at its entry point (nodeServiceContext): the
// write and the read succeed as the service principal.
func TestPlatformTask_BindsTheServicePrincipalAndRuns(t *testing.T) {
	srv, node := newServicePrincipalNode(t)

	ctx, err := nodeServiceContext(srv.getQRDBNode())(context.Background())
	require.NoError(t, err)
	identity := qrdbsdk.IdentityFromContext(ctx)
	require.NotNil(t, identity, "the platform task carries no identity")
	require.Equal(t, qrdbsdk.SystemTenantID, identity.TenantID)

	const key = "platform-task/key"
	require.Eventually(t, func() bool {
		return node.Client().KV().Put(ctx, key, []byte("v")) == nil
	}, 10*time.Second, 10*time.Millisecond, "the platform task's write was refused")
	got, err := node.Client().KV().Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
}

// TestPlatformTask_NodeServiceContextIsNilWithNoNode: with no embedded node
// there is no service principal to bind (a remote client carries its own).
func TestPlatformTask_NodeServiceContextIsNilWithNoNode(t *testing.T) {
	require.Nil(t, nodeServiceContext(nil))
}
