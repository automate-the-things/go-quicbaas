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
	"os"
	"path/filepath"
	"testing"
	"time"

	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbdek "github.com/jeremyhahn/go-qrdb/pkg/dek"
	"github.com/jeremyhahn/go-qrdb/pkg/keywrap"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture/dekkeys"
)

// dekKeyDir returns a directory holding a key file for each tenant, from the
// writer that prepares the integration cluster's nodes.
func dekKeyDir(t *testing.T, tenants ...string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, dekkeys.Write(dir, tenants...))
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

// startDEKNode starts srv's embedded node with keyDir as storage.dek_key_dir
// and returns its DEK servicer and a context bound to tenant acme.
func startDEKNode(t *testing.T, keyDir string) (context.Context, qrdbservice.DEKServicer) {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Storage.DEKKeyDir = keyDir
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	// startService publishes the data-plane barrier; with none, the server
	// is unsealed once the pending window closes.
	srv.dataPlaneBarrierPending.Store(false)
	return tenantctx.WithTenant(context.Background(), "acme"), srv.QRDBDEKServicer()
}

// TestQRDBDEKKeyFile_ReadOnEachUse checks what an operator is told of a
// tenant's key file: without one the tenant's status answers and a rotate is
// refused with a typed error, a file added while the node runs serves at the
// next call, and a file removed or of another length refuses the keyring.
func TestQRDBDEKKeyFile_ReadOnEachUse(t *testing.T) {
	dir := dekKeyDir(t, "other")
	ctx, dek := startDEKNode(t, dir)
	refused := func(why string) {
		t.Helper()
		_, err := dek.Rotate(ctx, "acme")
		var wrap *qrdbdek.KeyWrapFailedError
		require.ErrorAs(t, err, &wrap, why)
		assert.Equal(t, "acme", wrap.TenantID)
		var access *keywrap.KeyAccessError
		require.ErrorAs(t, err, &access, why)
	}

	refused("no key file")
	st, err := dek.Status(ctx, "acme")
	require.NoError(t, err, "status needs no key file")
	assert.Zero(t, st.Current, "a refused rotate creates no version")

	require.NoError(t, dekkeys.Write(dir, "acme"))
	st, err = dek.Rotate(ctx, "acme")
	require.NoError(t, err, "a key file added to a running node serves at the next call")
	assert.Equal(t, uint64(1), st.Current)

	path := filepath.Join(dir, "acme")
	require.NoError(t, os.WriteFile(path, make([]byte, dekkeys.Length+1), 0o600))
	refused("a key file of 33 bytes")
	require.NoError(t, os.Remove(path))
	refused("a removed key file")
}

// TestQRDBDEKKeyFile_ReplacedKeyOpensNothing checks that the key of a tenant
// must be kept, and be the same on every node: under another key the versions
// the tenant holds do not open.
func TestQRDBDEKKeyFile_ReplacedKeyOpensNothing(t *testing.T) {
	dir := dekKeyDir(t, "acme")
	ctx, dek := startDEKNode(t, dir)
	sealed, err := dek.Encrypt(ctx, "acme", []byte("record"), nil)
	require.NoError(t, err)

	require.NoError(t, dekkeys.Write(dir, "acme"))
	_, err = dek.Decrypt(ctx, "acme", sealed.Ciphertext, nil)
	var wrap *qrdbdek.KeyWrapFailedError
	require.ErrorAs(t, err, &wrap)
}

// TestQRDBDEKKeyDir_Refusals checks the two states of the directory itself:
// with no storage.dek_key_dir the keyring is refused with a typed error, and
// a directory missing at the first use stays refused until a restart.
func TestQRDBDEKKeyDir_Refusals(t *testing.T) {
	t.Run("not set", func(t *testing.T) {
		ctx, dek := startDEKNode(t, "")
		_, err := dek.Rotate(ctx, "acme")
		var notSet *qrdbdek.KeyDirNotConfiguredError
		require.ErrorAs(t, err, &notSet)
	})
	t.Run("missing at the first use", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "dek")
		ctx, dek := startDEKNode(t, dir)
		var missing *keywrap.KeyDirectoryError
		_, err := dek.Rotate(ctx, "acme")
		require.ErrorAs(t, err, &missing)
		require.NoError(t, dekkeys.Write(dir, "acme"))
		_, err = dek.Rotate(ctx, "acme")
		require.ErrorAs(t, err, &missing, "the directory is opened once")
	})
}

// TestQRDBDEKOverQuicBaaSGRPC_NoKeyFileRefused checks what a caller of the
// gRPC listener gets for a tenant with no key file.
func TestQRDBDEKOverQuicBaaSGRPC_NoKeyFileRefused(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Storage.DEKKeyDir = dekKeyDir(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	// startService publishes the data-plane barrier; with none, the server
	// is unsealed once the pending window closes.
	srv.dataPlaneBarrierPending.Store(false)
	client := serveQRDBDEKGuarded(t, srv, bindTenantInterceptor("acme"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.TenantDEKRotate(ctx, &qrdbv1.TenantDEKRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "rotate with no key file: %v", err)
	assert.Contains(t, err.Error(), "key reference could not be resolved to a usable key")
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
