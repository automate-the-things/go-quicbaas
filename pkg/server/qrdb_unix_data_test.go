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

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbserver "github.com/jeremyhahn/go-qrdb/pkg/server"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	unixtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport/unix"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// TestServer_QRDBServiceOnUnixSocket_ServesNodeData proves the qrdb.v1
// service registered on the Unix socket's gRPC server serves the embedded
// node's data services: a go-qrdb client over the socket writes and reads a
// key instead of getting Unimplemented.
func TestServer_QRDBServiceOnUnixSocket_ServesNodeData(t *testing.T) {
	ctx, cl := qrdbUnixDataClient(t, true)

	require.NoError(t, cl.KV().Put(ctx, "row1652/unix", []byte("v")))
	got, err := cl.KV().Get(ctx, "row1652/unix")
	require.NoError(t, err)
	require.Equal(t, "v", string(got))
}

// TestServer_QRDBServiceOnUnixSocket_HonoursDatabaseScope proves the Unix
// chain carries the client's x-qrdb-database selection to the data
// services: a client scoped to another database must not read the
// system database.
func TestServer_QRDBServiceOnUnixSocket_HonoursDatabaseScope(t *testing.T) {
	ctx, cl := qrdbUnixDataClient(t, true)

	require.NoError(t, cl.KV().Put(ctx, "row1652/scope", []byte("v")))
	scoped, err := cl.DatabaseScoped("nope1652")
	require.NoError(t, err)
	got, err := scoped.KV().Get(ctx, "row1652/scope")
	require.Error(t, err, "a client scoped to a missing database read %q from the system database", got)
}

// QRDBGRPCDataNode exports a node serving qrdb data over gRPC with TLS on a
// loopback address to the external test package (sdk/go imports
// pkg/server): it returns a context, the in-process data client, the
// address and a client TLS config that trusts the listener's certificate.
func QRDBGRPCDataNode(t *testing.T) (context.Context, *qrdbsdk.Client, string, *tls.Config) {
	t.Helper()
	serverTLS, clientTLS := loopbackTLSConfigs(t)
	srv, ctx, _, addr := qrdbUnixDataServerAt(t, true, serverTLS, true)
	emb, _ := qrdbEmbeddedDataClient(t, srv)
	return ctx, emb, addr, clientTLS
}

// QRDBGRPCDataNodeWith is QRDBGRPCDataNode with outer run around every unary
// call before the server's own interceptors, so a test can act on a call
// after the node has handled it, such as holding its reply.
func QRDBGRPCDataNodeWith(t *testing.T, outer ggrpc.UnaryServerInterceptor) (context.Context, *qrdbsdk.Client, string, *tls.Config) {
	t.Helper()
	ctx, _, emb, addr, clientTLS := QRDBGRPCDataNodeServerWith(t, outer)
	return ctx, emb, addr, clientTLS
}

// QRDBGRPCDataNodeServerWith is QRDBGRPCDataNodeWith that also returns the
// server, so a test can wire the SDK's embedded client to its servicers.
func QRDBGRPCDataNodeServerWith(t *testing.T, outer ggrpc.UnaryServerInterceptor) (context.Context, *Server, *qrdbsdk.Client, string, *tls.Config) {
	t.Helper()
	serverTLS, clientTLS := loopbackTLSConfigs(t)
	srv, ctx, _, addr := qrdbUnixDataServerAt(t, true, serverTLS, true, outer)
	emb, _ := qrdbEmbeddedDataClient(t, srv)
	return ctx, srv, emb, addr, clientTLS
}

// QRDBUnixTLSDataNode is QRDBGRPCDataNode on a Unix socket: the node's qrdb
// service is served with TLS on a socket, whose path it returns.
func QRDBUnixTLSDataNode(t *testing.T) (context.Context, *qrdbsdk.Client, string, *tls.Config) {
	t.Helper()
	serverTLS, clientTLS := loopbackTLSConfigs(t)
	srv, ctx, _, sock := qrdbUnixDataServerAt(t, true, serverTLS, false)
	emb, _ := qrdbEmbeddedDataClient(t, srv)
	return ctx, emb, sock, clientTLS
}

// QRDBUnixTLSDataNodeNamed is QRDBUnixTLSDataNode with a server certificate
// whose only DNS name is name, as an operator certificate may be: it does
// not name localhost.
func QRDBUnixTLSDataNodeNamed(t *testing.T, name string) (context.Context, *qrdbsdk.Client, string, *tls.Config) {
	t.Helper()
	serverTLS, clientTLS := namedTLSConfigs(t, name)
	srv, ctx, _, sock := qrdbUnixDataServerAt(t, true, serverTLS, false)
	emb, _ := qrdbEmbeddedDataClient(t, srv)
	return ctx, emb, sock, clientTLS
}

// qrdbUnixDataClient serves the node's qrdb service on a Unix socket
// through the server's own gRPC interceptor chain and returns a qrdb SDK
// client connected to it.
func qrdbUnixDataClient(t *testing.T, bindTenant bool) (context.Context, *qrdbsdk.Client) {
	t.Helper()
	_, ctx, cl := qrdbUnixDataServer(t, bindTenant)
	return ctx, cl
}

// qrdbUnixDataServer is qrdbUnixDataClient that also returns the server, so
// a test can reach the same node through another transport.
func qrdbUnixDataServer(t *testing.T, bindTenant bool) (*Server, context.Context, *qrdbsdk.Client) {
	t.Helper()
	srv, ctx, cl, _ := qrdbUnixDataServerAt(t, bindTenant, nil, false)
	return srv, ctx, cl
}

// qrdbUnixDataServerAt is qrdbUnixDataServer that also returns the Unix
// socket path the node's qrdb data service listens on. With serverTLS set
// the service is served with TLS, as the server's gRPC listener is, and it
// returns a nil go-qrdb client (the go-qrdb Unix transport speaks
// plaintext); with overTCP it listens on a loopback TCP address instead of
// the socket and returns that address.
//
// outer, if given, run before every other unary interceptor.
func qrdbUnixDataServerAt(t *testing.T, bindTenant bool, serverTLS *tls.Config, overTCP bool, outer ...ggrpc.UnaryServerInterceptor) (*Server, context.Context, *qrdbsdk.Client, string) {
	t.Helper()
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode(), "initStandaloneQRDBNode")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.dataPlaneBarrierPending.Store(false)

	dir, err := os.MkdirTemp("", "qb1652")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	network, addr := "unix", filepath.Join(dir, "q.sock")
	if overTCP {
		network, addr = "tcp", "127.0.0.1:0"
	}
	lis, err := net.Listen(network, addr)
	require.NoError(t, err)
	sock := lis.Addr().String()
	u, st, err := srv.grpcServerInterceptors()
	require.NoError(t, err)
	if bindTenant {
		u = append([]ggrpc.UnaryServerInterceptor{
			func(ctx context.Context, req interface{}, _ *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (interface{}, error) {
				return handler(tenantctx.WithSystem(ctx), req)
			},
		}, u...)
		st = append([]ggrpc.StreamServerInterceptor{
			func(srv interface{}, ss ggrpc.ServerStream, _ *ggrpc.StreamServerInfo, handler ggrpc.StreamHandler) error {
				return handler(srv, &qrdbTenantBoundStream{ServerStream: ss, ctx: tenantctx.WithSystem(ss.Context())})
			},
		}, st...)
	}
	u = append(slices.Clone(outer), u...)
	opts := []ggrpc.ServerOption{ggrpc.ChainUnaryInterceptor(u...), ggrpc.ChainStreamInterceptor(st...)}
	if serverTLS != nil {
		opts = append(opts, ggrpc.Creds(credentials.NewTLS(serverTLS)))
	}
	gs := ggrpc.NewServer(opts...)
	srv.registerQRDBService(gs)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	if serverTLS != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		return srv, ctx, nil, sock
	}

	tr, err := unixtransport.New(qrdbtransport.WithAddress(sock))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	if err := tr.Connect(ctx); err != nil && !strings.Contains(err.Error(), "health check failed") {
		t.Fatal(err)
	}
	cl, err := qrdbsdk.NewClient(tr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cl.Close() })
	return srv, ctx, cl, sock
}

// TestServer_QRDBEmbeddedData_SharesKeyspaceWithUnix proves an embedded data
// call and a system-bound Unix data call of the same key meet in one
// keyspace: each transport reads what the other wrote, and the last write
// wins for both.
func TestServer_QRDBEmbeddedData_SharesKeyspaceWithUnix(t *testing.T) {
	srv, ctx, unix := qrdbUnixDataServer(t, true)
	emb, embCtx := qrdbEmbeddedDataClient(t, srv)

	require.NoError(t, emb.KV().Put(embCtx, "row1652/emb", []byte("from-embedded")))
	got, err := unix.KV().Get(ctx, "row1652/emb")
	require.NoError(t, err, "a Unix read of an embedded write")
	require.Equal(t, "from-embedded", string(got))

	require.NoError(t, unix.KV().Put(ctx, "row1652/unix-to-emb", []byte("from-unix")))
	got, err = emb.KV().Get(embCtx, "row1652/unix-to-emb")
	require.NoError(t, err, "an embedded read of a Unix write")
	require.Equal(t, "from-unix", string(got))

	require.NoError(t, unix.KV().Put(ctx, "row1652/same", []byte("u")))
	require.NoError(t, emb.KV().Put(embCtx, "row1652/same", []byte("e")))
	got, err = unix.KV().Get(ctx, "row1652/same")
	require.NoError(t, err)
	require.Equal(t, "e", string(got), "Unix read of a key both transports wrote")
	got, err = emb.KV().Get(embCtx, "row1652/same")
	require.NoError(t, err)
	require.Equal(t, "e", string(got), "embedded read of a key both transports wrote")
}

// TestServer_QRDBEmbeddedData_BatchSharesKeyspaceWithUnix proves an embedded
// batch write lands in the keyspace a system-bound Unix read sees.
func TestServer_QRDBEmbeddedData_BatchSharesKeyspaceWithUnix(t *testing.T) {
	srv, ctx, unix := qrdbUnixDataServer(t, true)
	emb, embCtx := qrdbEmbeddedDataClient(t, srv)

	_, err := emb.Batch().ExecuteBatch(embCtx, []qrdbtransport.Op{
		{Type: qrdbtransport.OpPut, Key: []byte("row1652/batch/a"), Value: []byte("va")},
		{Type: qrdbtransport.OpPut, Key: []byte("row1652/batch/b"), Value: []byte("vb")},
	})
	require.NoError(t, err)
	for key, want := range map[string]string{"row1652/batch/a": "va", "row1652/batch/b": "vb"} {
		got, err := unix.KV().Get(ctx, key)
		require.NoError(t, err, "a Unix read of embedded batch key %s", key)
		require.Equal(t, want, string(got), key)
	}
}

// TestServer_QRDBTransaction_ServedOnUnixAndEmbedded proves go-qrdb's
// transaction (the data model #1322 is served on: key-based compares) runs
// against the one node over the Unix socket and through the embedded data
// client, on one keyspace: a compare that holds applies the success ops, a
// stale compare applies the failure ops instead.
func TestServer_QRDBTransaction_ServedOnUnixAndEmbedded(t *testing.T) {
	srv, ctx, unix := qrdbUnixDataServer(t, true)
	emb, embCtx := qrdbEmbeddedDataClient(t, srv)

	key := []byte("row1652/txn/k")
	require.NoError(t, unix.KV().Put(ctx, string(key), []byte("v1")))

	cas := func(expect, next string) *qrdbtransport.TransactionRequest {
		return &qrdbtransport.TransactionRequest{
			Compares: []qrdbtransport.Compare{{
				Key: key, Target: qrdbtransport.CompareValue,
				Result: qrdbtransport.CompareEqual, Value: []byte(expect),
			}},
			SuccessOps: []qrdbtransport.Op{{Type: qrdbtransport.OpPut, Key: key, Value: []byte(next)}},
			FailureOps: []qrdbtransport.Op{{Type: qrdbtransport.OpPut, Key: []byte("row1652/txn/failed"), Value: []byte(expect)}},
		}
	}

	resp, err := unix.Transaction().ExecuteTransaction(ctx, cas("v1", "v2"))
	require.NoError(t, err, "Unix transaction")
	require.True(t, resp.Succeeded, "Unix compare on the current value must hold")

	resp, err = emb.Transaction().ExecuteTransaction(embCtx, cas("v2", "v3"))
	require.NoError(t, err, "embedded transaction")
	require.True(t, resp.Succeeded, "embedded compare must see the Unix write")

	resp, err = unix.Transaction().ExecuteTransaction(ctx, cas("v1", "lost"))
	require.NoError(t, err, "stale Unix transaction")
	require.False(t, resp.Succeeded, "a stale compare must not hold")

	got, err := unix.KV().Get(ctx, string(key))
	require.NoError(t, err)
	require.Equal(t, "v3", string(got), "a failed compare must not apply the success ops")
	got, err = emb.KV().Get(embCtx, "row1652/txn/failed")
	require.NoError(t, err, "a failed compare applies the failure ops")
	require.Equal(t, "v1", string(got))
}

// TestServer_QRDBEmbeddedData_GuardedWritesThroughRegistry proves the guarded
// KV writes of the embedded data client (PutIfAbsent, CompareAndSwap,
// CompareAndDelete) decide against the node's registry: each outcome is the
// one a system-bound Unix read of the same key sees.
func TestServer_QRDBEmbeddedData_GuardedWritesThroughRegistry(t *testing.T) {
	srv, ctx, unix := qrdbUnixDataServer(t, true)
	emb, embCtx := qrdbEmbeddedDataClient(t, srv)

	g, ok := emb.KV().(qrdbtransport.GuardedKVClient)
	require.True(t, ok, "the embedded KV client must carry the guarded write verbs")
	const key = "row1652/guarded"

	stored, err := g.PutIfAbsent(embCtx, key, []byte("v1"))
	require.NoError(t, err)
	require.True(t, stored, "PutIfAbsent of an absent key")
	stored, err = g.PutIfAbsent(embCtx, key, []byte("v2"))
	require.NoError(t, err)
	require.False(t, stored, "PutIfAbsent of a present key")
	got, err := unix.KV().Get(ctx, key)
	require.NoError(t, err, "a Unix read of an embedded PutIfAbsent")
	require.Equal(t, "v1", string(got))

	swapped, err := g.CompareAndSwap(embCtx, key, []byte("wrong"), []byte("v2"))
	require.NoError(t, err)
	require.False(t, swapped, "CompareAndSwap with a stale expected value")
	got, err = unix.KV().Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "v1", string(got), "a refused swap left the value")

	swapped, err = g.CompareAndSwap(embCtx, key, []byte("v1"), []byte("v2"))
	require.NoError(t, err)
	require.True(t, swapped, "CompareAndSwap with the stored value")
	got, err = unix.KV().Get(ctx, key)
	require.NoError(t, err, "a Unix read of an embedded CompareAndSwap")
	require.Equal(t, "v2", string(got))

	deleted, err := g.CompareAndDelete(embCtx, key, []byte("v2"))
	require.NoError(t, err)
	require.True(t, deleted, "CompareAndDelete with the stored value")
	got, err = unix.KV().Get(ctx, key)
	require.Error(t, err, "a Unix read of a key an embedded CompareAndDelete removed returned %q", got)
}

// qrdbEmbeddedDataClient returns srv's embedded data client and a context
// with no tenant bound, as the SDK's embedded QRDBData path calls it.
func qrdbEmbeddedDataClient(t *testing.T, srv *Server) (*qrdbsdk.Client, context.Context) {
	t.Helper()
	emb, err := srv.QRDBDataClient()
	require.NoError(t, err)
	require.NotNil(t, emb)
	// Close only marks this client's transport closed; the node is untouched.
	t.Cleanup(func() { _ = emb.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return emb, ctx
}

// qrdbTenantBoundStream carries a context with a bound tenant into a stream
// handler.
type qrdbTenantBoundStream struct {
	ggrpc.ServerStream
	ctx context.Context
}

// Context returns the tenant-bound context.
func (s *qrdbTenantBoundStream) Context() context.Context { return s.ctx }

// qrdbTenantTokenAuthorizer maps a bearer token to its tenant ID. It is a
// stand-in for the platform-token validator: it authenticates each known
// bearer as its tenant and grants the permission asked for, so the test
// exercises tenant scoping, not scope decisions.
type qrdbTenantTokenAuthorizer map[string]string

var _ grpcapi.GRPCValidatorAuthorizer = qrdbTenantTokenAuthorizer(nil)

// Authorize authenticates a known token as its tenant, granting requiredPerm.
func (a qrdbTenantTokenAuthorizer) Authorize(_ context.Context, token, requiredPerm, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	tenantID, ok := a[token]
	if !ok {
		return nil, &platformtoken.InvalidTokenError{Detail: "unknown token"}
	}
	return &platformtoken.AuthorizedContext{
		Subject:  "row1652-" + token,
		Username: token,
		TenantID: tenantID,
		Scopes:   []string{requiredPerm},
	}, nil
}

// qrdbUnixAllowRBAC: the test checks tenant isolation, so RBAC allows every call.
type qrdbUnixAllowRBAC struct{}

func (qrdbUnixAllowRBAC) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	return nil
}

// qrdbUnixAuthedDataServer serves the node's qrdb service on a Unix socket
// through the server's own gRPC interceptor chain with the authorization gate
// installed and no tenant injected, creates the named prefix-isolated
// tenants, and returns a qrdb SDK client connected to it.
func qrdbUnixAuthedDataServer(t *testing.T, tokens grpcapi.GRPCValidatorAuthorizer, tenants ...string) (context.Context, *qrdbsdk.Client) {
	t.Helper()
	ctx, cl, _ := qrdbUnixAuthedDataSocket(t, tokens, tenants...)
	return ctx, cl
}

// qrdbUnixAuthedDataSocket is qrdbUnixAuthedDataServer that also returns the
// socket path, for tests that call the service's methods directly.
func qrdbUnixAuthedDataSocket(t *testing.T, tokens grpcapi.GRPCValidatorAuthorizer, tenants ...string) (context.Context, *qrdbsdk.Client, string) {
	t.Helper()
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode(), "initStandaloneQRDBNode")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	srv.dataPlaneBarrierPending.Store(false)
	for _, id := range tenants {
		_, err := srv.getQRDBNode().Services().Tenant.CreateTenant(context.Background(), id, id, tenant.IsolationPrefix, fixtureFirstAdmin())
		require.NoError(t, err, "create tenant %s", id)
	}

	dir, err := os.MkdirTemp("", "qb1652")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "q.sock")
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)
	u, st, err := srv.grpcServerInterceptors()
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(u), 2)
	require.GreaterOrEqual(t, len(st), 2)
	// This is where grpcServerInterceptors installs the authorization gate
	// when RequireAuthz is on: after the sealed-window and SO PIN gates,
	// before the data-tenant guard and the database-scope interceptor.
	u = slices.Insert(u, len(u)-2, grpcapi.UnaryAuthorizationInterceptor(tokens, grpcapi.WithRBACAuthorizer(qrdbUnixAllowRBAC{})))
	st = slices.Insert(st, len(st)-2, grpcapi.StreamAuthorizationInterceptor(tokens, grpcapi.WithRBACAuthorizer(qrdbUnixAllowRBAC{})))
	gs := ggrpc.NewServer(ggrpc.ChainUnaryInterceptor(u...), ggrpc.ChainStreamInterceptor(st...))
	srv.registerQRDBService(gs)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	tr, err := unixtransport.New(qrdbtransport.WithAddress(sock))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	if err := tr.Connect(ctx); err != nil && !strings.Contains(err.Error(), "health check failed") {
		t.Fatal(err)
	}
	cl, err := qrdbsdk.NewClient(tr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cl.Close() })
	return ctx, cl, sock
}

// fixtureFirstAdmin is the first-admin binder of a tenant a data-plane
// fixture creates on the engine directly: go-qrdb creates a tenant only with
// a binder, and these fixtures test data scoping, not the tenant's
// identities, so it binds no account.
func fixtureFirstAdmin() tenant.CreateTenantOption {
	return tenant.WithFirstAdmin(tenant.FirstAdminBinderFunc(func(context.Context, *tenant.TenantInfo) error {
		return nil
	}))
}

// TestServer_QRDBServiceOnUnixSocket_IsolatesAuthenticatedTenants proves two
// authenticated non-system tenants reach their own registry scope through the
// production Unix chain: identical keys and collection names never read or
// overwrite the other tenant's records.
func TestServer_QRDBServiceOnUnixSocket_IsolatesAuthenticatedTenants(t *testing.T) {
	tokens := qrdbTenantTokenAuthorizer{"tok-acme": "row1652-acme", "tok-globex": "row1652-globex", "tok-notenant": ""}
	ctx, cl := qrdbUnixAuthedDataServer(t, tokens, "row1652-acme", "row1652-globex")
	as := func(tok string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tok)
	}
	acme, globex := as("tok-acme"), as("tok-globex")
	db := tenant.DefaultDatabase

	t.Run("kv", func(t *testing.T) {
		require.NoError(t, cl.KV().Put(acme, "row1652/iso", []byte("from-acme")))
		got, err := cl.KV().Get(globex, "row1652/iso")
		if err == nil {
			require.NotEqual(t, "from-acme", string(got), "globex read acme's key")
		}
		require.NoError(t, cl.KV().Put(globex, "row1652/iso", []byte("from-globex")))
		got, err = cl.KV().Get(acme, "row1652/iso")
		require.NoError(t, err)
		require.Equal(t, "from-acme", string(got), "globex overwrote acme's key")
		got, err = cl.KV().Get(globex, "row1652/iso")
		require.NoError(t, err)
		require.Equal(t, "from-globex", string(got))
	})

	t.Run("batch", func(t *testing.T) {
		_, err := cl.Batch().ExecuteBatch(globex, []qrdbtransport.Op{
			{Type: qrdbtransport.OpPut, Key: []byte("row1652/iso-batch"), Value: []byte("from-globex")},
		})
		require.NoError(t, err)
		got, err := cl.KV().Get(acme, "row1652/iso-batch")
		if err == nil {
			require.NotEqual(t, "from-globex", string(got), "acme read globex's batch key")
		}
	})

	t.Run("collections", func(t *testing.T) {
		coll := "row1652iso"
		_, err := cl.Collections().CreateCollection(acme, qrdbtransport.CreateCollectionRequest{Database: db, Name: coll})
		require.NoError(t, err, "acme create collection")
		_, err = cl.Collections().CreateCollection(globex, qrdbtransport.CreateCollectionRequest{Database: db, Name: coll})
		require.NoError(t, err, "globex create collection of the same name")

		ins, err := cl.Collections().InsertDocument(acme, qrdbtransport.InsertDocumentRequest{
			Database: db, Collection: coll, Document: map[string]interface{}{"owner": "acme"},
		})
		require.NoError(t, err)
		id := ins.ID

		doc, err := cl.Collections().GetDocument(globex, db, coll, id)
		if err == nil && doc != nil {
			require.NotEqual(t, "acme", doc.Document["owner"], "globex read acme's document")
		}
		list, err := cl.Collections().ListDocuments(globex, qrdbtransport.ListDocumentsRequest{Database: db, Collection: coll})
		if err == nil && list != nil {
			for _, d := range list.Documents {
				require.NotEqual(t, "acme", d.Document["owner"], "globex listed acme's document")
			}
		}
		_ = cl.Collections().UpdateDocument(globex, qrdbtransport.UpdateDocumentRequest{
			Database: db, Collection: coll, ID: id, Document: map[string]interface{}{"owner": "globex"},
		})
		_ = cl.Collections().DeleteDocument(globex, db, coll, id)

		doc, err = cl.Collections().GetDocument(acme, db, coll, id)
		require.NoError(t, err)
		require.NotNil(t, doc)
		require.Equal(t, "acme", doc.Document["owner"], "globex changed acme's document")
	})

	t.Run("unauthenticated", func(t *testing.T) {
		err := cl.KV().Put(as("tok-nobody"), "row1652/iso-anon", []byte("v"))
		require.Error(t, err)
		require.Equal(t, codes.Unauthenticated, status.Code(err), "%v", err)
		err = cl.KV().Put(as("tok-notenant"), "row1652/iso-anon", []byte("v"))
		require.Error(t, err)
		require.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	})
}

// TestServer_QRDBServiceOnUnixSocket_RefusesUnboundTenant pins that a
// certless caller with no tenant bound is refused before qrdb's handlers run:
// they would read the absent tenant as the system tenant.
func TestServer_QRDBServiceOnUnixSocket_RefusesUnboundTenant(t *testing.T) {
	ctx, cl := qrdbUnixDataClient(t, false)
	err := cl.KV().Put(ctx, "row1652/unbound", []byte("v"))
	require.Error(t, err)
	require.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
}

// TestQRDBDataRegistryProxy_RefusesOutOfRowServices pins that the registry
// proxy refuses the watch, lease, lock, vector, table, sequence and privilege
// services: they are outside the data-services surface, so the Unix socket
// never serves them, whether or not authorization is on. Time-series is served through the scoped registry
// holder, which fails closed while there is no node.
func TestQRDBDataRegistryProxy_RefusesOutOfRowServices(t *testing.T) {
	p := newQRDBDataRegistryProxy(&Server{})
	var unsupported *qrdbservice.CapabilityUnsupportedError

	watch, err := p.WatchService("system", "system")
	require.Nil(t, watch)
	require.True(t, errors.As(err, &unsupported), "watch: %v", err)

	lease, err := p.LeaseService("system", "system")
	require.Nil(t, lease)
	require.True(t, errors.As(err, &unsupported), "lease: %v", err)

	lock, err := p.LockService("system", "system")
	require.Nil(t, lock)
	require.True(t, errors.As(err, &unsupported), "lock: %v", err)

	ts, err := p.TimeSeriesService("acme", tenant.DefaultDatabase)
	require.Nil(t, ts)
	var unavailable *QRDBUserServiceUnavailableError
	require.True(t, errors.As(err, &unavailable), "time-series: %v", err)

	table, err := p.TableService("system", "system")
	require.Nil(t, table)
	require.True(t, errors.As(err, &unsupported), "table: %v", err)

	sequence, err := p.SequenceService("system", "system")
	require.Nil(t, sequence)
	require.True(t, errors.As(err, &unsupported), "sequence: %v", err)

	privilege, err := p.PrivilegeService("system", "system")
	require.Nil(t, privilege)
	require.True(t, errors.As(err, &unsupported), "privilege: %v", err)
}

// TestQRDBDataRegistryProxy_VectorFailsClosedWithoutNode proves the vector
// service is refused, naming its own surface, while the node is absent.
func TestQRDBDataRegistryProxy_VectorFailsClosedWithoutNode(t *testing.T) {
	vec, err := newQRDBDataRegistryProxy(&Server{}).VectorService("acme", tenant.DefaultDatabase)
	require.Nil(t, vec)
	var unavailable *QRDBUserServiceUnavailableError
	require.True(t, errors.As(err, &unavailable), "vector: %v", err)
	require.Equal(t, qrdbVectorSurface, unavailable.Surface)
}

// TestQRDBDataRegistryProxy_ColdCacheBuildsOneRegistry pins that concurrent
// first requests share one registry: each registry owns stateful collection
// caches and ID generators, so two would let concurrent inserts collide.
func TestQRDBDataRegistryProxy_ColdCacheBuildsOneRegistry(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode(), "initStandaloneQRDBNode")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })

	race := func(t *testing.T, p *qrdbDataRegistryProxy) []qrdbservice.Registry {
		t.Helper()
		const callers = 16
		start := make(chan struct{})
		regs := make([]qrdbservice.Registry, callers)
		errs := make([]error, callers)
		var wg sync.WaitGroup
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				regs[i], errs[i] = p.current()
			}(i)
		}
		close(start)
		wg.Wait()
		for i := range regs {
			require.NoError(t, errs[i], "caller %d", i)
			require.NotNil(t, regs[i], "caller %d", i)
			require.True(t, regs[i] == regs[0], "caller %d got a different registry", i)
		}
		return regs
	}

	t.Run("RealBuild", func(t *testing.T) {
		race(t, newQRDBDataRegistryProxy(srv))
	})

	t.Run("CountedBuild", func(t *testing.T) {
		var builds atomic.Int32
		p := newQRDBDataRegistryProxy(srv)
		p.build = func(s *qrdbserver.Server) qrdbservice.Registry {
			builds.Add(1)
			time.Sleep(20 * time.Millisecond)
			return s.ServiceRegistry()
		}
		race(t, p)
		require.Equal(t, int32(1), builds.Load(), "registries built for one server")
	})
}
