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

//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

// lifecycle_full_tt_test.go ports the broad initialize()+Shutdown() lifecycle
// tests from lifecycle_full_local_test.go to the full ("iam") tag set. The
// original file is gated `!iam`/`!rest`/`!quic`/`!mcp`, so under the production
// tag set the feature-rich startup + reverse-order Shutdown teardown branches
// (catalog/backend/worker/backup/messaging/watch-bridge/orchestration/
// embedded-agent/network-gRPC/unix-socket) were never exercised. These copies
// run the same composition path under the real build.

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// newTTGRPCServer returns a bare gRPC server for listener-wiring tests.
func newTTGRPCServer(t *testing.T) *ggrpc.Server {
	t.Helper()
	return ggrpc.NewServer()
}

// shortTTUnixSocketPath returns a per-test unix socket path under /tmp that
// stays within the platform's sockaddr_un length limit.
func shortTTUnixSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "qb")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "g.sock")
}

// requireNodeServesUnixSocket asserts the network-mode ownership of
// server.unix.socket: the embedded node's Unix listener serves it (behind the
// node's authentication middleware), and quicbaas's own grpcServer does not
// bind it.
func requireNodeServesUnixSocket(t *testing.T, srv *Server, socket string) {
	t.Helper()
	require.Nil(t, srv.grpcUnixListener,
		"quicbaas's own gRPC Unix listener must not bind the socket the node serves")
	conn, err := net.Dial("unix", socket)
	require.NoError(t, err, "the embedded node must be listening on server.unix.socket")
	_ = conn.Close()
}

// TestServer_InitializeAndShutdown_TT_NetworkGRPC drives a non-embedded
// initialize so the real gRPC listener body executes and binds, then a graceful
// Shutdown.
//
// gRPC network serving (server.grpc.enabled) runs exclusively on the embedded
// qrdb node's own unified-server listener now (lifecycle.go's
// startGRPCServer doc comment: "There is no TCP listener here anymore: the
// node already owns server.grpc.port") -- srv.grpcListener is set only
// during the sealed-window bootstrap phase, which this test never enters, so
// it asserted a listener that was never going to exist. The listener
// startGRPCServer itself still owns is the local Unix-domain-socket
// transport, so that's what this test binds and checks instead.
func TestServer_InitializeAndShutdown_TT_NetworkGRPC(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	socket := shortTTUnixSocketPath(t)
	srv.config.Server.Unix.Socket = socket

	require.NoError(t, srv.initialize(), "network initialize must succeed")
	require.NotNil(t, srv.grpcServer, "gRPC server must be constructed in network mode")
	requireNodeServesUnixSocket(t, srv, socket)

	grpcHealth := srv.GetHealthChecker().CheckGRPC()
	assert.Equal(t, HealthStatusHealthy, grpcHealth.Status,
		"gRPC must report healthy once the listener is bound")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "graceful shutdown must succeed")
}

// startTTNetworkNodeUnix initialises a network-serving server whose embedded
// node serves socket over the CA-backed TLS, and shuts it down when the test
// ends.
func startTTNetworkNodeUnix(t *testing.T, socket string, opts ...func(*Server)) *Server {
	t.Helper()
	saveAndRestoreSeams(t)
	// Boot on a fresh xkms registry: an earlier server in the process may
	// have left the global singleton bound to its closed KV or a
	// non-software default, which leaves the OIDC provider nil and the
	// RequireAuthz gate unable to start.
	dbxkms.Reset()
	t.Cleanup(dbxkms.Reset)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Security.TLSEnabled = true
	srv.config.Server.Unix.Socket = socket
	for _, opt := range opts {
		opt(srv)
	}
	require.NoError(t, srv.initialize(), "network initialize must succeed")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx), "graceful shutdown must succeed")
	})
	requireNodeServesUnixSocket(t, srv, socket)
	return srv
}

// withRequireAuthz turns on Security.RequireAuthz before initialize, so the
// node's interceptor chain enforces authentication and authorization.
func withRequireAuthz(srv *Server) { srv.config.Security.RequireAuthz = true }

// startTTNetworkNodeUnixAuthz is startTTNetworkNodeUnix with
// Security.RequireAuthz on.
func startTTNetworkNodeUnixAuthz(t *testing.T, socket string) *Server {
	t.Helper()
	return startTTNetworkNodeUnix(t, socket, withRequireAuthz)
}

// dialTTNodeUnix dials the node's Unix socket over verified TLS 1.3 with
// srv's CA bundle, without credentials.
func dialTTNodeUnix(t *testing.T, srv *Server, socket string) *ggrpc.ClientConn {
	t.Helper()
	bundle, err := srv.xkmsCA.CABundle()
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(bundle), "srv's CA bundle holds a certificate")
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost"}
	conn, err := ggrpc.NewClient("unix://"+socket, ggrpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// TestServer_TT_NetworkGRPC_UnixSocketServesIAM pins that IAMService, which
// the legacy Unix listener served, stays on the socket when the node serves
// it: an authenticated RPC is refused by the node's authentication, not
// answered Unimplemented, and the public GetInvite reaches the handler.
func TestServer_TT_NetworkGRPC_UnixSocketServesIAM(t *testing.T) {
	socket := shortTTUnixSocketPath(t)
	srv := startTTNetworkNodeUnixAuthz(t, socket)

	// The node's Unix server speaks verified TLS 1.3 with srv's certificate.
	client := iampb.NewIAMServiceClient(dialTTNodeUnix(t, srv, socket))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := client.ListWebAuthnCredentials(ctx, &iampb.ListWebAuthnCredentialsRequest{})
	assert.Equal(t, codes.Unauthenticated, status.Code(err),
		"an unauthenticated ListWebAuthnCredentials must be refused Unauthenticated: %v", err)

	// GetInvite is public: with no TenantId it reaches the handler, whose
	// tenant check answers InvalidArgument.
	_, err = client.GetInvite(ctx, &iampb.GetInviteRequest{Token: "bogus-invite-token"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err),
		"GetInvite must reach the handler on the socket: %v", err)
}

// TestServer_TT_NetworkGRPC_UnixSocketServesLegacyXKMSWrappers asserts the
// node serves the Unix SDK's legacy Crypto, CertificateService, TrustService
// and PIVService wire names on its Unix socket: an unauthenticated call is
// refused Unauthenticated when the capability is composed, Unavailable when
// it is not, and never Unimplemented.
func TestServer_TT_NetworkGRPC_UnixSocketServesLegacyXKMSWrappers(t *testing.T) {
	socket := shortTTUnixSocketPath(t)
	srv := startTTNetworkNodeUnixAuthz(t, socket)
	conn := dialTTNodeUnix(t, srv, socket)

	expect := func(name string, enabled bool) codes.Code {
		if enabled {
			t.Logf("%s: capability composed, expecting Unauthenticated", name)
			return codes.Unauthenticated
		}
		t.Logf("%s: capability not composed, expecting Unavailable", name)
		return codes.Unavailable
	}
	svc := srv.quicBaaSService

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := pb.NewCryptoClient(conn).Encrypt(ctx, &pb.CryptoEncryptRequest{})
	assert.Equal(t, expect("Crypto", svc.Crypto() != nil), status.Code(err), "Crypto/Encrypt: %v", err)

	_, err = pb.NewCertificateServiceClient(conn).GetCACertificate(ctx, &pb.GetCACertificateRequest{})
	assert.Equal(t, expect("CertificateService", svc.Certificate() != nil), status.Code(err),
		"CertificateService/GetCACertificate: %v", err)

	_, err = pb.NewTrustServiceClient(conn).CrossSignedRootPool(ctx, &pb.CrossSignedRootPoolRequest{})
	assert.Equal(t, expect("TrustService", svc.Trust() != nil), status.Code(err),
		"TrustService/CrossSignedRootPool: %v", err)

	_, err = pb.NewPIVServiceClient(conn).ListPIVSlots(ctx, &pb.PIVListSlotsRequest{})
	assert.Equal(t, expect("PIVService", true), status.Code(err), "PIVService/ListPIVSlots: %v", err)
}

// TestServer_TT_NetworkGRPC_UnixSocketModes pins that the node's socket keeps
// the legacy listener's modes: the socket 0660 and a directory the node has
// to create 0750.
func TestServer_TT_NetworkGRPC_UnixSocketModes(t *testing.T) {
	dir := filepath.Join(filepath.Dir(shortTTUnixSocketPath(t)), "sub")
	socket := filepath.Join(dir, "g.sock")
	startTTNetworkNodeUnix(t, socket)

	info, err := os.Stat(socket)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o660), info.Mode().Perm(), "socket mode")

	info, err = os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o750), info.Mode().Perm(), "socket directory mode")
}

// TestServer_InitializeAndShutdown_TT_WithObjectStorageAndKMS brings up the
// catalog/backend/worker stack plus KMS and backup, then exercises the
// reverse-order teardown of every one of those managers in Shutdown.
func TestServer_InitializeAndShutdown_TT_WithObjectStorageAndKMS(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true

	srv.config.ObjectStorage.Enabled = true
	srv.config.KMS.Enabled = true
	srv.config.Backup.Enabled = true
	srv.config.Backup.EncryptionKey = testBackupEncryptionKey()

	require.NoError(t, srv.initialize(), "feature-rich initialize must succeed")
	require.NotNil(t, srv.catalogManager, "catalog manager must be started")
	require.NotNil(t, srv.backendManager, "backend manager must be started")
	require.NotNil(t, srv.workerManager, "worker manager must be started")
	require.NotNil(t, srv.backupManager, "backup manager must be started")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "graceful shutdown of the full stack must succeed")

	assert.Nil(t, srv.catalogManager, "catalog manager must be released after Shutdown")
	assert.Nil(t, srv.backendManager, "backend manager must be released after Shutdown")
	assert.Nil(t, srv.workerManager, "worker manager must be released after Shutdown")
}

// TestServer_InitializeAndShutdown_TT_WithMessagingAndOrchestration brings up the
// messaging subsystem, its watch bridge, and the agent orchestration service,
// then tears them all down via Shutdown.
func TestServer_InitializeAndShutdown_TT_WithMessagingAndOrchestration(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true

	srv.config.Messaging.Enabled = true
	srv.config.Messaging.WatchBridge.Enabled = true
	srv.config.Orchestration.Enabled = true
	srv.config.Vector.Enabled = true
	srv.config.TimeSeries.Enabled = true

	require.NoError(t, srv.initialize(), "messaging+orchestration initialize must succeed")
	require.NotNil(t, srv.messagingService, "messaging service must be started")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "graceful shutdown must succeed")
}

// TestServer_InitializeAndShutdown_TT_FullStackNetworkGRPC drives the broadest
// hermetic lifecycle: a non-embedded server with object storage, KMS, backup,
// messaging + watch bridge, orchestration, and the embedded agent all enabled.
// The real gRPC listener body runs (the Unix-domain-socket transport --
// startGRPCServer no longer owns a TCP listener; see the doc comment on
// TestServer_InitializeAndShutdown_TT_NetworkGRPC) and the subsequent
// Shutdown walks the full reverse-order teardown with each subsystem present.
func TestServer_InitializeAndShutdown_TT_FullStackNetworkGRPC(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	socket := shortTTUnixSocketPath(t)
	srv.config.Server.Unix.Socket = socket

	srv.config.ObjectStorage.Enabled = true
	srv.config.KMS.Enabled = true
	srv.config.Backup.Enabled = true
	srv.config.Backup.EncryptionKey = testBackupEncryptionKey()
	srv.config.Messaging.Enabled = true
	srv.config.Messaging.WatchBridge.Enabled = true
	srv.config.Orchestration.Enabled = true

	srv.config.Server.EmbeddedFleetNode.Enabled = true
	srv.config.Server.EmbeddedFleetNode.Backends = []string{"ollama"}
	srv.config.Server.EmbeddedFleetNode.DataDir = t.TempDir()

	require.NoError(t, srv.initialize(), "full-stack network initialize must succeed")
	require.NotNil(t, srv.embeddedFleetNodeState, "embedded agent must be started")
	require.NotNil(t, srv.grpcServer, "gRPC server must be constructed in network mode")
	requireNodeServesUnixSocket(t, srv, socket)
	require.NotNil(t, srv.catalogManager)
	require.NotNil(t, srv.backupManager)
	require.NotNil(t, srv.messagingService)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "full-stack shutdown must succeed")
}

// TestServer_StartUnixSocketListener_TT_HappyPath verifies the Unix-socket gRPC
// listener is created, permissioned, and recorded on the server, including the
// stale-socket-removal-and-rebind path.
func TestServer_StartUnixSocketListener_TT_HappyPath(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	socketPath := filepath.Join(t.TempDir(), "quicbaas.sock")
	srv.config.Server.Unix.Socket = socketPath

	grpcServer := newTTGRPCServer(t)
	require.NoError(t, srv.startUnixSocketListener(grpcServer),
		"unix socket listener must start cleanly")
	require.NotNil(t, srv.grpcUnixListener, "the unix listener must be recorded on the server")

	grpcServer2 := newTTGRPCServer(t)
	require.NoError(t, srv.startUnixSocketListener(grpcServer2),
		"binding over an existing socket file must succeed after removal")

	grpcServer.Stop()
	grpcServer2.Stop()
}

// TestServer_StartUnixSocketListener_TT_MkdirFailure verifies the typed error
// path when the socket directory cannot be created.
func TestServer_StartUnixSocketListener_TT_MkdirFailure(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Unix.Socket = "/proc/quicbaas-no-such/sub/quicbaas.sock"

	grpcServer := newTTGRPCServer(t)
	t.Cleanup(grpcServer.Stop)

	err := srv.startUnixSocketListener(grpcServer)
	require.Error(t, err, "an uncreatable socket directory must produce an error")
}

// TestServer_StartGRPCServer_TT_NoUnixSocketConfigured_Succeeds covers what
// used to be a guard rejecting a gRPC start when neither a Unix socket nor a
// TCP listener was configured. That guard is gone along with the TCP
// listener itself (lifecycle.go's startGRPCServer doc comment: "There is no
// TCP listener here anymore: the node already owns server.grpc.port") --
// network-only serving with no local Unix-socket IPC is now a legitimate
// deployment shape (the embedded qrdb node's unified-server listener still
// serves gRPC over the network regardless of this function), so
// startGRPCServer constructing an unbound *grpc.Server and returning nil is
// correct, not a silently-swallowed error. This proves that behavior stays
// intentional rather than a future edit reintroducing a stale guard against
// a listener startGRPCServer no longer owns.
func TestServer_StartGRPCServer_TT_NoUnixSocketConfigured_Succeeds(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Server.Unix.Socket = ""
	srv.config.Server.GRPC.Enabled = false

	require.NoError(t, srv.initStandaloneQRDBNode(), "qrdb node init must succeed")
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NoError(t, srv.startService())

	err := srv.startGRPCServer()
	require.NoError(t, err, "startGRPCServer must succeed with no Unix socket configured -- network gRPC serving is owned by the qrdb node, not this function")
	require.NotNil(t, srv.grpcServer, "the *grpc.Server is still constructed for the local Unix-socket transport, just left unbound")
	require.Nil(t, srv.grpcUnixListener, "no Unix listener should be created when Unix.Socket is empty")
}

// TestServer_InitializeAndShutdown_TT_AllTransports enables the REST and
// MCP transports alongside gRPC in non-embedded mode so each transport's start
// branch (and the matching Shutdown teardown branch) executes. Free loopback
// ports are allocated per-transport so nothing outside the sandbox is touched.
func TestServer_InitializeAndShutdown_TT_AllTransports(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false

	srv.config.Server.REST.Enabled = true
	srv.config.Server.REST.Port = getFreePort(t)
	srv.config.Server.MCP.Enabled = true
	srv.config.Server.MCP.Port = getFreePort(t)

	require.NoError(t, srv.initialize(), "all-transports initialize must succeed")
	require.NotNil(t, srv.restServer, "REST server must be started")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx), "graceful shutdown of all transports must succeed")
}

// TestServer_InitializeAndShutdown_TT_TLSEnabled drives initialize with TLS
// enabled so the internal certificate-authority bootstrap (initializeCA) runs:
// it builds the file-backed key/cert stores, the PKCS#8 + xkms backends, the
// cert store, and the TrustedCA hierarchy, then issues the server's own TLS
// certificate. TLS is disabled in the default test config, leaving this whole
// path uncovered; enabling it (in a temp data dir) keeps the run hermetic.
func TestServer_InitializeAndShutdown_TT_TLSEnabled(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Security.TLSEnabled = true

	require.NoError(t, srv.initialize(), "TLS-enabled initialize must bootstrap the CA")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))
}

// TestServer_InitializeAndShutdown_TT_TLSNetworkAllTransports drives a
// non-embedded, TLS-enabled server with every transport enabled. This covers
// the TLS branches of the REST/MCP/gRPC start paths (TLS config cloning,
// listener TLS wrapping) plus the CA bootstrap, all in one hermetic run.
func TestServer_InitializeAndShutdown_TT_TLSNetworkAllTransports(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Security.TLSEnabled = true

	srv.config.Server.REST.Enabled = true
	srv.config.Server.REST.Port = getFreePort(t)
	srv.config.Server.MCP.Enabled = true
	srv.config.Server.MCP.Port = getFreePort(t)

	require.NoError(t, srv.initialize(), "TLS network initialize must succeed")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))
}

// TestServer_InitializeCA_TT_P384Curve covers the P-384 curve branch of the
// ECDSA key configuration in initializeCA.
func TestServer_InitializeCA_TT_P384Curve(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Security.TLSEnabled = true
	srv.config.CA.RootKeyCurve = "P-384"

	require.NoError(t, srv.initialize(), "P-384 CA bootstrap must succeed")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))
}

// TestServer_Shutdown_TT_StopFailuresCollected drives Shutdown with every
// transport's stop seam (and the backup-manager close seam) injected to fail.
// Shutdown must collect each error, continue tearing down the remaining
// subsystems, and return an aggregate ShutdownError. This covers the
// error-append branches of the REST/MCP/backup teardown stages that the
// happy-path Shutdown leaves uncovered.
func TestServer_Shutdown_TT_StopFailuresCollected(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Backup.Enabled = true
	srv.config.Backup.EncryptionKey = testBackupEncryptionKey()
	srv.config.Server.REST.Enabled = true
	srv.config.Server.REST.Port = getFreePort(t)

	require.NoError(t, srv.initialize(), "full-transport initialize must succeed")
	require.NotNil(t, srv.restServer)
	require.NotNil(t, srv.backupManager)

	// Inject stop failures into the transport and backup teardown seams.
	sentinel := errors.New("stop refused")
	restShutdownFn = func(_ *restapi.Server, _ context.Context) error { return sentinel }
	closeBackupMgrFn = func(_ *backup.BackupManager) error { return sentinel }

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	require.Error(t, err, "Shutdown must surface an aggregate error when teardown seams fail")
}

// TestServer_Initialize_TT_RESTConstructorFailure injects a REST-server
// construction failure so the startRESTServer error return — and the
// corresponding error propagation inside initialize — both run.
func TestServer_Initialize_TT_RESTConstructorFailure(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Server.REST.Enabled = true
	srv.config.Server.REST.Port = getFreePort(t)

	sentinel := errors.New("rest construction refused")
	newREST = func(_ service.QuicBaaS, _ *restapi.Config, _ *logger.Logger) (*restapi.Server, error) {
		return nil, sentinel
	}

	err := srv.initialize()
	require.Error(t, err, "a REST construction failure must abort initialize")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// TestServer_InitializeCA_TT_KeyStorageFailure covers the key-storage
// construction error branch of initializeCA: an uncreatable keys directory
// (under /proc) makes NewFileStorageBackend fail, aborting CA bootstrap with a
// wrapped operation-failed error.
func TestServer_InitializeCA_TT_KeyStorageFailure(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = true
	srv.config.Security.TLSEnabled = true
	// A keys directory under /proc cannot be created.
	srv.config.CA.KeysDir = "/proc/quicbaas-no-such/keys"

	err := srv.initialize()
	require.Error(t, err, "an uncreatable CA keys directory must abort initialize")
}

// TestServer_StartEmbeddedAgent_TT_NoRegistry covers the no-registry guard:
// starting the embedded agent without an agent registry returns the typed
// ErrEmbeddedFleetNodeNoRegistry.
func TestServer_StartEmbeddedAgent_TT_NoRegistry(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.fleetRegistry = nil

	err := srv.startEmbeddedFleetNode()
	require.Error(t, err, "starting the embedded agent without a registry must fail")
}

// TestServer_StartEmbeddedAgent_TT_AlreadyStarted covers the already-started
// guard: a second start with a populated embeddedFleetNodeState returns the typed
// already-started error.
func TestServer_StartEmbeddedAgent_TT_AlreadyStarted(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Server.EmbeddedFleetNode.Enabled = true
	srv.config.Server.EmbeddedFleetNode.Backends = []string{"ollama"}
	srv.config.Server.EmbeddedFleetNode.DataDir = t.TempDir()

	require.NoError(t, srv.initialize())
	require.NotNil(t, srv.embeddedFleetNodeState, "the first start must establish the agent state")

	err := srv.startEmbeddedFleetNode()
	require.Error(t, err, "a second embedded-fleet-node start must be rejected")
	var alreadyErr *EmbeddedFleetNodeAlreadyStartedError
	require.ErrorAs(t, err, &alreadyErr)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// TestServer_StartEmbeddedAgent_TT_WithTLSIdentity covers the CA-backed mTLS
// identity issuance branch of startEmbeddedFleetNode: with TLS enabled the local CA
// issues the agent's mTLS certificate during startup.
func TestServer_StartEmbeddedAgent_TT_WithTLSIdentity(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)
	srv.config.Server.Embedded = false
	srv.config.Security.TLSEnabled = true
	srv.config.Server.EmbeddedFleetNode.Enabled = true
	srv.config.Server.EmbeddedFleetNode.Backends = []string{"ollama"}
	srv.config.Server.EmbeddedFleetNode.DataDir = t.TempDir()

	require.NoError(t, srv.initialize(), "TLS-enabled embedded-fleet-node start must succeed")
	require.NotNil(t, srv.embeddedFleetNodeState)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))
}

// TestServer_StartUnixSocketListener_TT_RemoveExistingFails covers the
// remove-existing-socket error branch: when the socket path is a NON-empty
// directory, os.Remove fails with a non-ENOENT error (ENOTEMPTY) and
// startUnixSocketListener aborts with a typed operation-failed error.
func TestServer_StartUnixSocketListener_TT_RemoveExistingFails(t *testing.T) {
	saveAndRestoreSeams(t)
	srv := withTempServer(t)

	// socketPath is a directory containing a file, so os.Remove(socketPath)
	// fails with ENOTEMPTY (neither nil nor IsNotExist).
	base := t.TempDir()
	socketPath := filepath.Join(base, "quicbaas.sock")
	require.NoError(t, os.Mkdir(socketPath, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(socketPath, "occupant"), []byte("x"), 0o600))
	srv.config.Server.Unix.Socket = socketPath

	grpcServer := newTTGRPCServer(t)
	t.Cleanup(grpcServer.Stop)

	err := srv.startUnixSocketListener(grpcServer)
	require.Error(t, err, "removing a non-empty directory at the socket path must fail")
}
