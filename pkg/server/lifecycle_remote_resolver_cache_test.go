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

// lifecycle_remote_resolver_cache_test.go covers the backend cache in
// backendFor, which is keyed on BOTH axes that vary: the daemon host and the
// backend the caller asked for.
//
// The second axis is go-quicbaas#937. The cache used to key on the host alone,
// so the first request to a daemon decided which backend every later request to
// it would be served by: a session resolved for codex was handed the instance
// built for claude, which then asked the daemon for claude. It ran the wrong
// model family under the right name, and nothing reported the mismatch.

package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	proto "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// remoteDaemonReg builds a remote daemon registration with the given host and
// id, serving the backends its capability set names. The primary is the first
// one, exactly as a daemon's heartbeat reconciliation sets it (see
// orchestration.reconcileFleetNodeBackends).
func remoteDaemonReg(id, host string, backends ...string) *fleetregistry.FleetNode {
	if len(backends) == 0 {
		backends = []string{"ollama"}
	}
	return &fleetregistry.FleetNode{
		ID:           id,
		Name:         id,
		Host:         host,
		Backend:      backends[0],
		Capabilities: append([]string(nil), backends...),
		Kind:         fleetregistry.FleetNodeKindDaemon,
		Status:       fleetregistry.FleetNodeStatusIdle,
	}
}

// cachePool builds a pool over the given registrations with no embedded
// dialers, so every lookup takes the remote-daemon construction path.
func cachePool(regs ...*fleetregistry.FleetNode) *remoteBackendPool {
	return &remoteBackendPool{
		registry:    &strictMockRegistry{agents: regs},
		centralCred: &OrchestratorDaemonClient{ClientID: "id", ClientSecret: "sec"},
		tokenURL:    "https://127.0.0.1:19999/oauth2/token",
		logger:      strictNoopLogger{},
		entries:     map[string]*pooledDaemon{},
		nodeLinkTLS: constructionNodeLinkTLS,
	}
}

// cacheCtx is a tenant-scoped context; the pool reads the tenant on resolve.
func cacheCtx() context.Context {
	return orchestration.ContextWithTenant(context.Background(), "default")
}

// reRegister makes reg the registry's current record for its node id, as a
// re-enrolment does.
func reRegister(pool *remoteBackendPool, reg *fleetregistry.FleetNode) {
	registry := pool.registry.(*strictMockRegistry)
	for i, a := range registry.agents {
		if a.ID == reg.ID {
			registry.agents[i] = reg
			return
		}
	}
	registry.agents = append(registry.agents, reg)
}

// remoteBackendOrFail asserts backendFor succeeded and returns the concrete
// backend so the name it serves can be read off it.
func remoteBackendOrFail(
	t *testing.T,
	pool *remoteBackendPool,
	reg *fleetregistry.FleetNode,
	backend string,
) *orchestration.RemoteACPBackend {
	t.Helper()

	got, ok := pool.backendFor(cacheCtx(), reg, backend)
	if !ok || got == nil {
		t.Fatalf("backendFor(%s, %q) must construct a backend", reg.Host, backend)
	}
	remote, isRemote := got.(*orchestration.RemoteACPBackend)
	if !isRemote {
		t.Fatalf("backendFor must return a *RemoteACPBackend, got %T", got)
	}
	return remote
}

// TestBackendFor_CacheHit covers the cache-hit branch: a second backendFor call
// for the same host + registration id + backend must return the identical
// cached backend without constructing a new one.
func TestBackendFor_CacheHit(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-1", "10.0.0.9:9090")
	pool := cachePool(reg)

	first := remoteBackendOrFail(t, pool, reg, "ollama")
	second := remoteBackendOrFail(t, pool, reg, "ollama")
	if first != second {
		t.Fatal("backendFor must return the cached backend on a repeat lookup")
	}
}

// authWitnessDaemon is a daemon that records the authorization metadata its
// ListModels RPC arrives with.
type authWitnessDaemon struct {
	proto.UnimplementedFleetRuntimeServer

	mu   sync.Mutex
	auth []string
}

func (d *authWitnessDaemon) ListModels(ctx context.Context, req *proto.ListModelsRequest) (*proto.ListModelsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	d.mu.Lock()
	d.auth = append([]string(nil), md.Get("authorization")...)
	d.mu.Unlock()
	return &proto.ListModelsResponse{Backend: req.GetBackend(), Models: []string{"m"}}, nil
}

func (d *authWitnessDaemon) authorization() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.auth
}

// TestRemoteBackendPool_NetworkBackendSendsTheBearerToken: no RPC goes out
// unauthenticated. A daemon reached over the network (no embedded listener)
// receives the central's bearer token on the RPC itself.
func TestRemoteBackendPool_NetworkBackendSendsTheBearerTokenOnlyOverVerifiedTLS(t *testing.T) {
	t.Parallel()

	tokenSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"central.jwt","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(tokenSrv.Close)
	// The CA chain the pool trusts holds the certificate the TLS daemon below
	// serves (httptest's, valid for 127.0.0.1).
	caPath := filepath.Join(t.TempDir(), "ca-chain.crt")
	if err := os.WriteFile(caPath,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tokenSrv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	serve := func(opts ...grpc.ServerOption) (*authWitnessDaemon, string) {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		daemon := &authWitnessDaemon{}
		grpcSrv := grpc.NewServer(opts...)
		proto.RegisterFleetRuntimeServer(grpcSrv, daemon)
		go func() { _ = grpcSrv.Serve(lis) }()
		t.Cleanup(grpcSrv.Stop)
		return daemon, lis.Addr().String()
	}
	call := func(addr string) error {
		reg := remoteDaemonReg("daemon-"+addr, addr)
		pool := cachePool(reg)
		pool.tokenURL = tokenSrv.URL + "/oauth2/token"
		pool.caCertPath = caPath
		// The node link verifies the daemon against the same CA and presents
		// the control plane's certificate (mutual TLS).
		roots := x509.NewCertPool()
		roots.AddCert(tokenSrv.Certificate())
		pool.nodeLinkTLS = func() *tls.Config {
			return &tls.Config{Certificates: tokenSrv.TLS.Certificates, RootCAs: roots, MinVersion: tls.VersionTLS12}
		}
		remote := remoteBackendOrFail(t, pool, reg, "ollama")
		t.Cleanup(func() { _ = remote.CloseAll() })
		_, err := remote.ListModels(cacheCtx())
		return err
	}

	// A plaintext daemon never sees the central bearer token: the pool dials
	// TLS, so the handshake fails before any request is written.
	plain, plainAddr := serve()
	if err := call(plainAddr); err == nil {
		t.Fatal("a remote backend completed an RPC against a plaintext daemon")
	}
	if got := plain.authorization(); len(got) != 0 {
		t.Fatalf("the plaintext daemon received authorization %q", got)
	}

	// A daemon whose certificate verifies against the CA chain receives it.
	secure, secureAddr := serve(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: tokenSrv.TLS.Certificates,
		MinVersion:   tls.VersionTLS12,
	})))
	if err := call(secureAddr); err != nil {
		t.Fatalf("ListModels over verified TLS: %v", err)
	}
	if got := secure.authorization(); len(got) != 1 || got[0] != "Bearer central.jwt" {
		t.Fatalf("the daemon RPC must carry the central bearer token, got authorization %q", got)
	}
}

// TestBackendFor_BackendsOnOneHostDoNotCollide is the defect itself. One daemon
// serving claude, codex and opencode must yield three DISTINCT instances, each
// naming the backend it was asked for. Keyed on the host alone, all three
// lookups returned the first instance built — the one naming claude.
func TestBackendFor_BackendsOnOneHostDoNotCollide(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("agent-04-id", "198.51.100.91:9091", "claude", "codex", "opencode")
	pool := cachePool(reg)

	backends := []string{"claude", "codex", "opencode"}
	seen := make(map[string]*orchestration.RemoteACPBackend, len(backends))

	for _, backend := range backends {
		remote := remoteBackendOrFail(t, pool, reg, backend)
		if remote.Backend() != backend {
			t.Fatalf("backendFor(%q) returned an instance serving %q.\n"+
				"A daemon's non-primary backends are unreachable when the cache key omits the\n"+
				"requested backend: the request is silently served by the primary "+
				"(go-quicbaas#937).",
				backend, remote.Backend())
		}
		if remote.Registration().Host != reg.Host {
			t.Fatalf("backend %q routed to host %q, want %q",
				backend, remote.Registration().Host, reg.Host)
		}
		for prior, priorBackend := range seen {
			if priorBackend == remote {
				t.Fatalf("backends %q and %q share one instance; each must name its own backend",
					prior, backend)
			}
		}
		seen[backend] = remote
	}

	if len(seen) != len(backends) {
		t.Fatalf("expected %d cached instances, got %d", len(backends), len(seen))
	}
}

// TestBackendFor_RefusesUnservedBackend is the bad-input twin: a registration
// asked for a backend it does not serve is refused, not served by its primary.
// The refusal is the typed NoMatchingFleetNodeError the resolver already speaks,
// stashed on the context so the public API surfaces it rather than the request
// falling through to a local backend.
func TestBackendFor_RefusesUnservedBackend(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-serves-two", "10.0.0.11:9090", "claude", "codex")

	tests := map[string]string{
		"a backend the daemon does not serve": "gemini",
		"an empty backend name":               "",
	}

	for name, requested := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			pool := cachePool(reg)

			backend, ok := pool.backendFor(cacheCtx(), reg, requested)
			if ok || backend != nil {
				t.Fatalf("backendFor must refuse backend %q, which the registration does not serve",
					requested)
			}

			pool.mu.Lock()
			entry := pool.entries[reg.Host]
			pool.mu.Unlock()
			if entry != nil {
				if _, cached := entry.backends[requested]; cached {
					t.Fatal("a refused backend must not be cached")
				}
			}
		})
	}
}

// TestBackendFor_StashesTheTypedRefusal pins the surfacing half of the refusal:
// the caller gets the resolver's own NoMatchingFleetNodeError rather than a silent
// (nil, false) that the dispatcher would read as "fall through to a local
// backend" — which is how a wrongly-routed session used to start at all.
func TestBackendFor_StashesTheTypedRefusal(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-primary-only", "10.0.0.12:9090", "claude")
	pool := cachePool(reg)

	holder := orchestration.NewResolveErrorHolder()
	ctx := orchestration.WithResolveErrorHolder(cacheCtx(), holder)

	if _, ok := pool.backendFor(ctx, reg, "codex"); ok {
		t.Fatal("backendFor must refuse a backend the daemon does not serve")
	}

	stashed := holder.Err()
	if stashed == nil {
		t.Fatal("the refusal must be stashed so the API can surface it, not dropped")
	}
	var noMatch *orchestration.NoMatchingFleetNodeError
	if !errors.As(stashed, &noMatch) {
		t.Fatalf("stashed error must be *NoMatchingFleetNodeError, got %T: %v", stashed, stashed)
	}
	if noMatch.Constraint != "backend" {
		t.Errorf("constraint = %q, want %q", noMatch.Constraint, "backend")
	}
	if !errors.Is(stashed, orchestration.ErrNoMatchingFleetNode) {
		t.Error("the refusal must unwrap to ErrNoMatchingFleetNode for the API's error mapping")
	}
}

// TestBackendFor_StaleEvictionOnNewRegistration covers the stale-cache eviction
// branch: a lookup for the same host but a DIFFERENT registration id (the daemon
// was replaced) must evict the stale entry and build a fresh backend — and must
// do so for EVERY backend the host had cached, not only the one being looked up.
func TestBackendFor_StaleEvictionOnNewRegistration(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.10:9090"
	old := remoteDaemonReg("daemon-old", host, "claude", "codex")
	replacement := remoteDaemonReg("daemon-new", host, "claude", "codex") // same host, new id

	pool := cachePool(old, replacement)

	oldClaude := remoteBackendOrFail(t, pool, old, "claude")
	oldCodex := remoteBackendOrFail(t, pool, old, "codex")

	newClaude := remoteBackendOrFail(t, pool, replacement, "claude")
	if oldClaude == newClaude {
		t.Fatal("a new registration id for the same host must evict the stale backend")
	}

	// The codex instance belonged to the replaced daemon too. Invalidation is
	// per HOST, so it must be gone even though the lookup that triggered the
	// eviction asked for claude.
	newCodex := remoteBackendOrFail(t, pool, replacement, "codex")
	if oldCodex == newCodex {
		t.Fatal("replacing the daemon must invalidate every backend cached for its host")
	}
	if newCodex.Backend() != "codex" {
		t.Fatalf("rebuilt instance serves %q, want %q", newCodex.Backend(), "codex")
	}
	if newCodex.Registration().ID != replacement.ID {
		t.Fatalf("rebuilt instance bound to registration %q, want %q",
			newCodex.Registration().ID, replacement.ID)
	}

	// The cache must now hold the replacement's registration id and both of
	// its freshly built backends.
	pool.mu.Lock()
	entry := pool.entries[host]
	pool.mu.Unlock()
	if entry == nil || entry.binding != pool.backendBinding(replacement) {
		t.Fatalf("cache must hold the replacement registration's binding, got %+v", entry)
	}
	if len(entry.backends) != 2 {
		t.Fatalf("cache must hold both rebuilt backends, got %d", len(entry.backends))
	}
}

// A daemon that enrols again under a new key keeps its registration id, but
// the backends dialed before pin the old key: every one is rebuilt.
func TestBackendFor_ReEnrolmentUnderANewKeyRebuilds(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.15:9090"
	reg := remoteDaemonReg("daemon-rekeyed", host, "claude", "codex")
	reg.Metadata = map[string]string{
		fleetregistry.FleetNodePrincipalMetadataKey:    "agent-rekeyed",
		fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-before",
	}
	pool := cachePool(reg)
	before := remoteBackendOrFail(t, pool, reg, "claude")
	beforeCodex := remoteBackendOrFail(t, pool, reg, "codex")
	if again := remoteBackendOrFail(t, pool, reg, "claude"); again != before {
		t.Fatal("an unchanged registration must reuse its backend")
	}

	rekeyed := *reg
	rekeyed.Metadata = map[string]string{
		fleetregistry.FleetNodePrincipalMetadataKey:    "agent-rekeyed",
		fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-after",
	}
	reRegister(pool, &rekeyed)
	after := remoteBackendOrFail(t, pool, &rekeyed, "claude")
	if after == before {
		t.Fatal("a re-enrolment under a new key must rebuild the backend that pins the old key")
	}
	if after.Registration().Metadata[fleetregistry.FleetNodePrincipalKeyMetadataKey] != "key-after" {
		t.Fatal("the rebuilt backend must be bound to the new key")
	}
	if codex := remoteBackendOrFail(t, pool, &rekeyed, "codex"); codex == beforeCodex {
		t.Fatal("every backend of the re-enrolled daemon must be rebuilt")
	}

	renamed := rekeyed
	renamed.Metadata = map[string]string{
		fleetregistry.FleetNodePrincipalMetadataKey:    "agent-renamed",
		fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-after",
	}
	reRegister(pool, &renamed)
	if got := remoteBackendOrFail(t, pool, &renamed, "claude"); got == after {
		t.Fatal("a registration under another principal must rebuild the backend")
	}
}

// A change of the CAs fleet nodes verify under retires the backends dialed
// under the old trust.
func TestBackendFor_TrustChangeRebuilds(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-trust", "10.0.0.16:9090", "claude")
	pool := cachePool(reg)
	var mu sync.Mutex
	generation := "trust-1"
	pool.trustGeneration = func() string {
		mu.Lock()
		defer mu.Unlock()
		return generation
	}
	before := remoteBackendOrFail(t, pool, reg, "claude")
	if again := remoteBackendOrFail(t, pool, reg, "claude"); again != before {
		t.Fatal("unchanged trust must reuse the backend")
	}
	mu.Lock()
	generation = "trust-2"
	mu.Unlock()
	if after := remoteBackendOrFail(t, pool, reg, "claude"); after == before {
		t.Fatal("a backend dialed under the old trust must be rebuilt")
	}
}

// newPooledRemoteBackend builds a RemoteACPBackend outside the pool, standing
// in for the instance a concurrent caller constructed before the pool's own
// store landed.
func newPooledRemoteBackend(
	t *testing.T,
	reg *fleetregistry.FleetNode,
	backend string,
) *orchestration.RemoteACPBackend {
	t.Helper()

	built, err := orchestration.NewRemoteACPBackend(orchestration.RemoteACPBackendDeps{
		Registration:    reg,
		Backend:         backend,
		Logger:          strictNoopLogger{},
		TokenSource:     cachePool().newTokenSource(),
		ClientTLSConfig: constructionNodeLinkTLS(),
	})
	if err != nil {
		t.Fatalf("NewRemoteACPBackend(backend=%q): %v", backend, err)
	}
	t.Cleanup(func() { _ = built.CloseAll() })
	return built
}

// TestStoreBackend_FirstWriterWinsForOnePair pins the loser's path of the
// construct-then-store race: two callers can both miss the cache and both
// build, and the pool must hand both of them the SAME instance so one
// (daemon, backend) pair keeps one gRPC conn pool.
func TestStoreBackend_FirstWriterWinsForOnePair(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-store", "10.0.0.13:9090", "claude", "codex")
	pool := cachePool(reg)

	first := remoteBackendOrFail(t, pool, reg, "claude")
	loser := newPooledRemoteBackend(t, reg, "claude")

	if got, ok := pool.storeBackend(reg, "claude", pool.backendBinding(reg), nil, loser); !ok || got != first {
		t.Fatal("storeBackend must return the instance already cached for the pair")
	}

	// A different backend on the same host is stored BESIDE it, not over it.
	codex := newPooledRemoteBackend(t, reg, "codex")
	if got, ok := pool.storeBackend(reg, "codex", pool.backendBinding(reg), nil, codex); !ok || got != codex {
		t.Fatal("a second backend on one host must be stored, not collapsed onto the first")
	}
	if cached := remoteBackendOrFail(t, pool, reg, "claude"); cached != first {
		t.Fatal("storing a second backend must not disturb the first")
	}
}

// TestStoreBackend_StaleEntryIsReplaced is the bad-input twin: storing against
// a registration id the host's entry does not hold means the daemon was
// replaced, so the entry is rebuilt rather than the new instance being filed
// under the dead daemon's id.
func TestStoreBackend_StaleEntryIsReplaced(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.14:9090"
	old := remoteDaemonReg("daemon-gone", host, "claude")
	replacement := remoteDaemonReg("daemon-fresh", host, "claude")

	pool := cachePool(old)
	stale := remoteBackendOrFail(t, pool, old, "claude")

	// The replacement's lookup finds the entry under the old binding.
	_, _, observed, ok := pool.cachedBackend(replacement, "claude")
	if ok {
		t.Fatal("the replacement must not be served the old daemon's instance")
	}
	fresh := newPooledRemoteBackend(t, replacement, "claude")
	if got, ok := pool.storeBackend(replacement, "claude", pool.backendBinding(replacement), observed, fresh); !ok || got != fresh {
		t.Fatal("a store under a new registration id must not return the stale instance")
	}

	pool.mu.Lock()
	entry := pool.entries[host]
	pool.mu.Unlock()
	if entry == nil || entry.binding != pool.backendBinding(replacement) {
		t.Fatalf("entry must be rebuilt for the replacement, got %+v", entry)
	}
	if len(entry.backends) != 1 {
		t.Fatalf("the rebuilt entry must hold only the fresh instance, got %d", len(entry.backends))
	}
	if entry.backends["claude"] == stale {
		t.Fatal("the stale instance must not survive the rebuild")
	}
}

// TestCachedBackend_TrustChangeRetiresAndClosesDroppedBackends proves that a
// binding change (a re-enrolment or a trust change) does not leak the conn
// pools of the backends it drops: every dropped instance is retired, and an
// idle one closes its pool at once.
func TestCachedBackend_TrustChangeRetiresAndClosesDroppedBackends(t *testing.T) {
	t.Parallel()

	reg := remoteDaemonReg("daemon-trust", "10.0.0.15:9090", "claude", "codex")
	pool := cachePool(reg)
	var gen atomic.Value
	gen.Store("trust-1")
	pool.trustGeneration = func() string { return gen.Load().(string) }

	claude := remoteBackendOrFail(t, pool, reg, "claude")
	codex := remoteBackendOrFail(t, pool, reg, "codex")
	if claude.PoolClosed() || codex.PoolClosed() {
		t.Fatal("a cached backend's pool must stay open while its binding holds")
	}

	gen.Store("trust-2")
	fresh := remoteBackendOrFail(t, pool, reg, "claude")
	if fresh == claude {
		t.Fatal("a trust change must not reuse the backend dialed under the old trust")
	}
	if !claude.PoolClosed() || !codex.PoolClosed() {
		t.Fatal("every backend dropped by the trust change must have its pool closed")
	}
	if fresh.PoolClosed() {
		t.Fatal("the backend built under the new trust must keep its pool open")
	}
}

// TestStoreBackend_ReplacedEntryRetiresItsBackends covers the store path of
// the same leak: an entry storeBackend replaces retires its instances.
func TestStoreBackend_ReplacedEntryRetiresItsBackends(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.16:9090"
	old := remoteDaemonReg("daemon-old", host, "claude")
	replacement := remoteDaemonReg("daemon-new", host, "claude")

	pool := cachePool(old)
	stale := remoteBackendOrFail(t, pool, old, "claude")

	// The replacement's lookup finds the entry under the old binding.
	_, _, observed, ok := pool.cachedBackend(replacement, "claude")
	if ok {
		t.Fatal("the replacement must not be served the old daemon's instance")
	}
	fresh := newPooledRemoteBackend(t, replacement, "claude")
	if got, ok := pool.storeBackend(replacement, "claude", pool.backendBinding(replacement), observed, fresh); !ok || got != fresh {
		t.Fatal("storeBackend must store the replacement's instance")
	}
	if !stale.PoolClosed() {
		t.Fatal("the replaced entry's idle backend must have its pool closed")
	}
}

// TestStoreBackend_OlderSnapshotDoesNotRetireTheNewerBinding pins that a
// build for an older registration snapshot (key A) that finishes after the
// backend for the node's current key (B) was installed for the same host
// neither replaces nor retires B, and A is not published.
func TestStoreBackend_OlderSnapshotDoesNotRetireTheNewerBinding(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.17:9090"
	regA := remoteDaemonReg("daemon-rekeyed", host, "claude")
	regA.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	regB := remoteDaemonReg("daemon-rekeyed", host, "claude")
	regB.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-b"}
	pool := cachePool(regB)

	// The build for A starts from a lookup that found nothing...
	_, _, observedA, ok := pool.cachedBackend(regA, "claude")
	if ok {
		t.Fatal("nothing is cached before the first build")
	}
	bindingA := pool.backendBinding(regA)
	// ...and B is installed while it runs.
	current := remoteBackendOrFail(t, pool, regB, "claude")

	builtA := newPooledRemoteBackend(t, regA, "claude")
	if got, ok := pool.storeBackend(regA, "claude", bindingA, observedA, builtA); ok || got != nil {
		t.Fatal("a build for an older snapshot must not be published once another binding was installed")
	}

	pool.mu.Lock()
	entry := pool.entries[host]
	pool.mu.Unlock()
	if entry == nil || entry.binding != pool.backendBinding(regB) {
		t.Fatalf("the entry must keep the current binding, got %+v", entry)
	}
	if entry.backends["claude"] != current {
		t.Fatal("the current binding's backend must stay cached")
	}
	if current.PoolClosed() {
		t.Fatal("the current binding's backend must keep its pool open")
	}

	// The caller resolves the registration again and is served B.
	if got := remoteBackendOrFail(t, pool, regB, "claude"); got != current {
		t.Fatal("a resolution of the current registration must reuse its backend")
	}
}
