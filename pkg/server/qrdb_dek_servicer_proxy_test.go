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
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dekKeyDir returns a directory holding a 32-byte random key file for each
// tenant, named by the tenant ID: the key reference the node's DEK keyring
// uses by default for the software key-wrap provider.
func dekKeyDir(t *testing.T, tenants ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, tenant := range tenants {
		key := make([]byte, 32)
		_, err := rand.Read(key)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, tenant), key, 0o600))
	}
	return dir
}

// bindTenantInterceptor binds tenant to every call's context, standing in
// for the authenticated tenant the listener's auth chain would bind.
func bindTenantInterceptor(tenant string) ggrpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, _ *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (interface{}, error) {
		return handler(tenantctx.WithTenant(ctx, tenant), req)
	}
}

// serveQRDBDEKGuarded serves QuicBaaS's QRDBService behind the production
// qrdb data tenant guard, after the given binding interceptors.
func serveQRDBDEKGuarded(t *testing.T, srv *Server, bind ...ggrpc.UnaryServerInterceptor) qrdbv1.QRDBServiceClient {
	t.Helper()
	return serveQuicBaaSQRDBOverTCPWith(t, srv, append(bind, grpcapi.UnaryQRDBDataTenantInterceptor())...)
}

// TestQRDBDEKOverQuicBaaSGRPC_ServesNodeKeyring drives the TenantDEK RPCs on
// QuicBaaS's own gRPC listener, behind the tenant guard with a bound tenant,
// and checks they reach the embedded node's keyring: a rotate is visible to
// the following status.
func TestQRDBDEKOverQuicBaaSGRPC_ServesNodeKeyring(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Storage.DEKKeyDir = dekKeyDir(t, "acme")
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	// startService publishes the data-plane barrier; with none, the server
	// is unsealed once the pending window closes.
	srv.dataPlaneBarrierPending.Store(false)
	require.NotNil(t, srv.GetQRDBDEKServicer(), "the embedded node must expose its DEK service")

	client := serveQRDBDEKGuarded(t, srv, bindTenantInterceptor("acme"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	before, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err, "TenantDEKStatus must reach the node's DEK service")

	_, err = client.TenantDEKRotate(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err, "TenantDEKRotate must reach the node's DEK service")

	after, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, before.GetCurrentVersion()+1, after.GetCurrentVersion(),
		"a rotate must advance the current version by one")
}

// TestQRDBDEKOverQuicBaaSGRPC_UnboundTenantRefused checks a TenantDEK call
// with no bound tenant is refused before it dispatches: go-qrdb would read
// the absent binding as the system keyring.
func TestQRDBDEKOverQuicBaaSGRPC_UnboundTenantRefused(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	// startService publishes the data-plane barrier; with none, the server
	// is unsealed once the pending window closes.
	srv.dataPlaneBarrierPending.Store(false)

	unbound := serveQRDBDEKGuarded(t, srv)
	system := serveQRDBDEKGuarded(t, srv, func(ctx context.Context, req interface{}, _ *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (interface{}, error) {
		return handler(tenantctx.WithSystem(ctx), req)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	before, err := system.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err)

	_, err = unbound.TenantDEKRotate(ctx, &qrdbv1.TenantDEKRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "want PermissionDenied: %v", err)

	after, err := system.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, before.GetCurrentVersion(), after.GetCurrentVersion(),
		"a refused rotate must leave the system keyring's version unchanged")
}

// TestQRDBDEKServicer_RefusesAfterSealing checks the proxy the embedded CLI
// holds consults the server's seal state on every call: sealing after the
// proxy was taken refuses Status and Rotate as go-qrdb's
// ServiceNotConfiguredError (answered as Unimplemented), and unsealing
// restores service.
func TestQRDBDEKServicer_RefusesAfterSealing(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	// startService publishes the data-plane barrier; with none, the server
	// is unsealed once the pending window closes.
	srv.dataPlaneBarrierPending.Store(false)

	p := srv.QRDBDEKServicer()
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := p.Status(ctx, "acme")
	require.NoError(t, err)

	srv.dataPlaneBarrierPending.Store(true)
	var notConfigured *qrdbgrpc.ServiceNotConfiguredError
	_, err = p.Status(ctx, "acme")
	require.Error(t, err)
	assert.True(t, errors.As(err, &notConfigured), "Status while sealed: %v", err)
	_, err = p.Rotate(ctx, "acme")
	require.Error(t, err)
	assert.True(t, errors.As(err, &notConfigured), "Rotate while sealed: %v", err)

	srv.dataPlaneBarrierPending.Store(false)
	_, err = p.Status(ctx, "acme")
	require.NoError(t, err)
}

// TestQRDBDEKOverQuicBaaSGRPC_UnimplementedWithoutNode checks the TenantDEK
// RPCs fail closed as Unimplemented while no node is present.
func TestQRDBDEKOverQuicBaaSGRPC_UnimplementedWithoutNode(t *testing.T) {
	srv := withTempServer(t)
	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.TenantDEKStatus(ctx, &qrdbv1.TenantDEKRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "want Unimplemented, not Internal: %v", err)
}
