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

// server_coverage_iam2_test.go contains additional hermetic tests that lift
// iam-only coverage above 80%. Same constraints as the companion file —
// no Docker, no time.Sleep, in-memory backends and httptest only.

package server

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/test/bufconn"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// server.go — initialize() guard branches
//
// initialize() rejects re-entry when started or closed. The state check is
// behind the same shutdownOnce-guarded mutex as Shutdown. We construct a
// fresh server, manually mark it started, and confirm a follow-on initialize
// returns ServerStateError. Same for the closed case.
// =============================================================================

func TestServer_Initialize_RejectsWhenAlreadyStarted(t *testing.T) {
	srv := withTempServer(t)
	srv.mu.Lock()
	srv.started = true
	srv.mu.Unlock()

	err := srv.initialize()
	require.Error(t, err)
}

func TestServer_Initialize_RejectsWhenClosed(t *testing.T) {
	srv := withTempServer(t)
	srv.mu.Lock()
	srv.closed = true
	srv.mu.Unlock()

	err := srv.initialize()
	require.Error(t, err)
}

// =============================================================================
// server.go — GetEffectiveMode public accessor
// =============================================================================

func TestServer_GetEffectiveMode_DefaultsToStandalone(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Server.Mode = ""
	assert.Equal(t, config.ServerModeStandalone, srv.GetEffectiveMode())
}

func TestServer_GetEffectiveMode_ReturnsConfigured(t *testing.T) {
	srv := withTempServer(t)
	srv.config.Server.Mode = config.ServerModeCluster
	assert.Equal(t, config.ServerModeCluster, srv.GetEffectiveMode())
}

// =============================================================================
// server.go — validateFIPSMode happy path (Go FIPS disabled in test build)
// =============================================================================

func TestValidateFIPSMode_FIPSNotEnabled_DoesNotFailHard(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	// crypto/fips140.Enabled() is false in the default test toolchain; the
	// function falls through to the "warn and continue" branch and returns nil.
	assert.NoError(t, validateFIPSMode(log))
}

// =============================================================================
// lifecycle.go — installRemoteBackendResolver early returns
//
// Both early returns: no agent registry, agent service
// without SetRemoteBackendResolver. Hermetic: no agent service wired.
// =============================================================================

func TestServer_InstallRemoteBackendResolver_NoRegistryFallsThrough(t *testing.T) {
	srv := withTempServer(t)
	require.Nil(t, srv.fleetRegistry)

	// agentSvc is a do-nothing — the function exits before ever calling
	// SetRemoteBackendResolver because fleetRegistry is nil.
	assert.NotPanics(t, func() {
		srv.installRemoteBackendResolver(nil)
	})
}

// resolverRecordingAgentService records the resolver installed on it.
type resolverRecordingAgentService struct {
	orchestration.AgentService
	resolver orchestration.RemoteBackendResolver
}

func (r *resolverRecordingAgentService) SetRemoteBackendResolver(resolver orchestration.RemoteBackendResolver) {
	r.resolver = resolver
}

// A server holding a fleet registry and no OAuth2 client of its own installs
// the resolver: a fleet node is called with the node link's client certificate.
func TestServer_InstallRemoteBackendResolver_NeedsNoDaemonClient(t *testing.T) {
	srv := withTempServer(t)
	srv.fleetRegistry = orchestration.NewInMemoryFleetRegistry()

	agentSvc := &resolverRecordingAgentService{}
	srv.installRemoteBackendResolver(agentSvc)
	require.NotNil(t, agentSvc.resolver, "the remote backend resolver must be installed")
}

// =============================================================================
// embedded_fleet_node.go — installEmbeddedBackendDialer
//
// Wires a bufconn-backed dialer into the embedded backend dialer map. The
// dialer entry is registered against the agentID and (when an embedded dialer
// registry is present) the registration's Host. Confirms the dialer ends up
// callable.
// =============================================================================

func TestServer_InstallEmbeddedBackendDialer_RegistersInMap(t *testing.T) {
	srv := withTempServer(t)
	srv.embeddedDialerRegistry = NewEmbeddedDialerRegistry()

	bufListener := bufconn.Listen(1024 * 1024)
	t.Cleanup(func() { _ = bufListener.Close() })

	reg := &orchestration.FleetNode{
		ID:   "agent-1",
		Host: "agent-1-host",
	}
	srv.installEmbeddedBackendDialer("agent-1", reg, bufListener)

	dialer, ok := srv.embeddedBackendDialers["agent-1"]
	require.True(t, ok)
	require.NotNil(t, dialer)

	// The dialer's grpc.NewClient does not actually dial until the conn is
	// used. We exercise the lookup against the embedded registry to confirm
	// the bufconn dialer is present.
	lookup, ok := srv.embeddedDialerRegistry.Lookup(reg.Host)
	require.True(t, ok, "embedded dialer registry must contain the host's dialer")
	require.NotNil(t, lookup)
}

func TestServer_InstallEmbeddedBackendDialer_InitializesNilMap(t *testing.T) {
	srv := withTempServer(t)
	require.Nil(t, srv.embeddedBackendDialers)

	bufListener := bufconn.Listen(1024 * 1024)
	t.Cleanup(func() { _ = bufListener.Close() })

	srv.installEmbeddedBackendDialer("agent-2", &orchestration.FleetNode{
		ID:   "agent-2",
		Host: "agent-2-host",
	}, bufListener)

	require.NotNil(t, srv.embeddedBackendDialers, "the dialer map must be lazily initialized")
}

// =============================================================================
// lifecycle_remote_resolver.go — backendFor cache hit
//
// backendFor caches a constructed RemoteACPBackend keyed by Host. A second
// call with the same registration must return the same instance.
// =============================================================================

func TestRemoteBackendPool_BackendFor_CachesBackend(t *testing.T) {
	pool := newRemoteBackendPool(nil, config.SchedulerHostAffinityConfig{}, logger.NewAdapter(mustCreateLogger()))

	// Register a bufconn dialer so the backend can be built without
	// touching the network.
	pool.embeddedDialers = NewEmbeddedDialerRegistry()
	bufListener := bufconn.Listen(1024 * 1024)
	t.Cleanup(func() { _ = bufListener.Close() })
	pool.embeddedDialers.Register("agent-host-1", bufListener)

	reg := &orchestration.FleetNode{
		ID:      "reg-1",
		Backend: "claude",
		Host:    "agent-host-1",
		Kind:    orchestration.FleetNodeKindDaemon,
	}

	b1, ok := pool.backendFor(context.Background(), reg, "claude")
	require.True(t, ok)
	require.NotNil(t, b1)

	b2, ok := pool.backendFor(context.Background(), reg, "claude")
	require.True(t, ok)
	assert.Same(t, b1, b2, "cached backend must be reused on identical registration")
}

// =============================================================================
// kvstore.Store (qrdb memory engine) basic round trip
// =============================================================================

func TestMemoryKVStore_RoundTrip(t *testing.T) {
	store := kvstore.NewMemory()
	ctx := context.Background()

	require.NoError(t, store.Put(ctx, "a/1", []byte("v1")))
	require.NoError(t, store.Put(ctx, "a/2", []byte("v2")))
	require.NoError(t, store.Put(ctx, "b/3", []byte("v3")))

	got, err := store.Get(ctx, "a/1")
	require.NoError(t, err)
	assert.Equal(t, []byte("v1"), got)

	ok, err := store.Exists(ctx, "a/1")
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = store.Exists(ctx, "missing")
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = store.Get(ctx, "missing")
	require.Error(t, err)

	keys, err := store.List(ctx, "a/")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a/1", "a/2"}, keys)

	var scanned []string
	require.NoError(t, store.Scan(ctx, "a/", func(k string, v []byte) error {
		scanned = append(scanned, k)
		return nil
	}))
	assert.ElementsMatch(t, []string{"a/1", "a/2"}, scanned)

	require.NoError(t, store.Delete(ctx, "a/1"))
	_, err = store.Get(ctx, "a/1")
	require.Error(t, err)
}

func TestMemoryKVStore_ScanCallbackErrorAborts(t *testing.T) {
	store := kvstore.NewMemory()
	ctx := context.Background()
	require.NoError(t, store.Put(ctx, "a", []byte("v")))
	require.NoError(t, store.Put(ctx, "b", []byte("v")))

	sentinel := errors.New("stop")
	err := store.Scan(ctx, "", func(string, []byte) error {
		return sentinel
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinel)
}

// =============================================================================
// sharded_client.go — closed-after-Close error paths
// =============================================================================

func TestShardedClient_ClosedReturnsTypedError(t *testing.T) {
	sc := newDetachedShardedClient()
	require.NoError(t, sc.Close())

	t.Run("ForShard", func(t *testing.T) {
		_, err := sc.ForShard(1)
		require.Error(t, err)
		var typedErr *ShardedClientClosedError
		assert.ErrorAs(t, err, &typedErr)
	})

	t.Run("double-Close is a no-op", func(t *testing.T) {
		assert.NoError(t, sc.Close())
	})
}

// =============================================================================
// signals.go — SIGINT delivery path
// =============================================================================

func TestSetupSignalHandlers_HandlesSIGINT(t *testing.T) {
	shutdown := make(chan struct{})
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)

	var once sync.Once
	setupSignalHandlers(func() { once.Do(func() { close(shutdown) }) }, log)

	proc, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	require.NoError(t, proc.Signal(os.Interrupt))

	awaitSignal(t, shutdown, "setupSignalHandlers handling SIGINT")
}

// =============================================================================
// helpers
// =============================================================================
