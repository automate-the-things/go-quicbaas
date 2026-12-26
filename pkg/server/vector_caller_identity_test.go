//go:build !integration && raft && local && timeseries && vector

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestStartVector_TenantUsersCallKeepsTheUsersIdentity drives a vector call
// (namespace info) through the client startVector installs, as a tenant
// user bound to that tenant, and asserts go-qrdb's client receives the user's
// identity rather than the platform's service principal.
func TestStartVector_TenantUsersCallKeepsTheUsersIdentity(t *testing.T) {
	srv := withTempServer(t)
	rec := &identityRecorder{}
	node := buildMemoryStandaloneNode(t,
		qrdbnode.WithServicePrincipal(quicbaasServicePrincipal),
		rec.binder(srv.bindServicePrincipalWhenAnonymous),
	)
	t.Cleanup(func() { require.NoError(t, node.Close()) })
	srv.setQRDBNode(node)
	srv.config.Vector.Enabled = true

	require.NoError(t, srv.startVector())
	require.NotNil(t, srv.vectorService)
	// startVector's own boot-time loads are anonymous platform work; only
	// the user's call below is under test.
	rec.reset()

	const tenantID = "tenant-a"
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "alice",
		TenantID: tenantID,
	})
	ctx = tenantctx.WithTenant(ctx, tenantID)

	// The outcome of the call is go-qrdb's to decide; the identity it
	// decides for is what this test pins.
	_, _ = srv.vectorService.GetNamespaceInfo(ctx, &service.GetNamespaceInfoRequest{Namespace: "docs"})

	subjects, tenants := rec.seen()
	require.NotEmpty(t, subjects, "the vector call never reached go-qrdb's client")
	for i, subject := range subjects {
		require.Equal(t, "alice", subject,
			"a tenant user's vector call reached go-qrdb's client as another identity")
		require.Equal(t, tenantID, tenants[i])
	}
}


// startVectorOnEnforcingNode starts the vector service over a node that
// decides every call, with the namespace "docs" created by a user of
// aliceTenant, and returns the server and the role that may read it.
func startVectorOnEnforcingNode(t *testing.T) (*Server, string) {
	t.Helper()
	srv := newEnforcingNode(t)
	srv.config.Vector.Enabled = true
	require.NoError(t, srv.startVector(), "the start load runs as the service principal")
	setter, ok := srv.vectorService.(service.VectorSDKProviderSetter)
	require.True(t, ok)
	setter.SetSDKProvider(srv.qrdbClient)
	role := defineRole(t, srv, aliceTenant, "vector:namespace_create", "vector:namespace_info")
	_, err := srv.vectorService.CreateNamespace(callerIn(aliceTenant, role), &service.CreateNamespaceRequest{
		Namespace: "docs", Dimension: 3, DistanceMetric: "L2", IndexType: "FLAT",
	})
	require.NoError(t, err, "a user holding the permission creates a namespace")
	return srv, role
}

// TestVectorService_CallsNeedTheUsersOwnPermission proves a vector call is
// decided for the user that makes it: the service principal holds
// vector:namespace_info, and a user that does not is refused.
func TestVectorService_CallsNeedTheUsersOwnPermission(t *testing.T) {
	srv, role := startVectorOnEnforcingNode(t)
	info := &service.GetNamespaceInfoRequest{Namespace: "docs"}

	_, err := srv.vectorService.GetNamespaceInfo(callerIn(aliceTenant, role), info)
	require.NoError(t, err, "a user holding the permission is allowed")

	_, err = srv.vectorService.GetNamespaceInfo(callerIn(aliceTenant), info)
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, err, &denied, "a user without the permission is refused")
}

// TestVectorService_UserOfAnotherTenantIsRefused proves a user of another
// tenant reaches no namespace of this one: not by its own tenant, where it
// holds the permission, and not by naming the tenant that owns it.
func TestVectorService_UserOfAnotherTenantIsRefused(t *testing.T) {
	const otherTenant = "tenant-b"
	srv, _ := startVectorOnEnforcingNode(t)
	role := defineRole(t, srv, otherTenant, "vector:namespace_info")
	info := &service.GetNamespaceInfoRequest{Namespace: "docs"}
	other := callerIn(otherTenant, role)

	_, err := srv.vectorService.GetNamespaceInfo(other, info)
	require.Error(t, err, "the namespace belongs to another tenant")

	_, err = srv.vectorService.GetNamespaceInfo(tenantctx.WithTenant(other, aliceTenant), info)
	var denied *qrdbsdk.PermissionDeniedError
	require.ErrorAs(t, err, &denied, "a user of another tenant is refused in this one")
}

// TestStartVector_LoadsTheIndexesAsTheServicePrincipal proves the load at
// start, which has no caller, still reads the stored namespaces and vectors
// with the grants the service principal keeps.
func TestStartVector_LoadsTheIndexesAsTheServicePrincipal(t *testing.T) {
	srv := newEnforcingNode(t)
	srv.config.Vector.Enabled = true
	storage := newNodeVectorStorage(srv.getQRDBNode().Client())
	scanner, ok := storage.(*nodeVectorStorage)
	require.True(t, ok)
	ctx := tenantctx.WithSystem(context.Background())
	require.NoError(t, storage.CreateNamespace(ctx, &interfaces.VectorNamespaceInfo{
		Name: "docs", Dimension: 3, DistanceMetric: "L2", IndexType: "FLAT",
	}))
	require.NoError(t, storage.UpsertVector(ctx, "docs", &interfaces.VectorValue{ID: 1, Embedding: []float32{1, 2, 3}}))

	require.NoError(t, srv.startVector())

	namespaces, err := storage.ListNamespaces(ctx)
	require.NoError(t, err)
	require.Len(t, namespaces, 1)
	vectors, err := scanner.ScanAllVectors(ctx, "docs", &interfaces.VectorScanOptions{IncludeVectors: true})
	require.NoError(t, err)
	require.Len(t, vectors, 1)
}
