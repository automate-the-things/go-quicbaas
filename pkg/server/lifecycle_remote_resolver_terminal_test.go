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

// lifecycle_remote_resolver_terminal_test.go covers what happens when the
// fleet node a spawn was placed on cannot be used: the spawn fails with a
// typed error and never runs on a local backend. It also covers the binding a
// pooled backend is filed under, which is read with the pool entry under one
// lock.

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// noNodeLinkTLS is a pool's node-link credential that is unavailable.
func noNodeLinkTLS() *tls.Config { return nil }

// countingLocalBackend is a local backend that records every spawn it is
// asked for.
type countingLocalBackend struct {
	spawns atomic.Int32
}

func (b *countingLocalBackend) Spawn(_ context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	b.spawns.Add(1)
	return &orchestration.Session{
		ID:        "local-session",
		ProjectID: req.ProjectID,
		Backend:   "codex",
		Status:    orchestration.SessionStateActive,
		CreatedAt: time.Now().UnixNano(),
	}, nil
}

func (b *countingLocalBackend) Prompt(context.Context, *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{}, nil
}

func (b *countingLocalBackend) Status(context.Context, string) (*orchestration.SessionStatus, error) {
	return &orchestration.SessionStatus{}, nil
}

func (b *countingLocalBackend) Close(context.Context, string) error { return nil }

func (b *countingLocalBackend) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{}
}

func (b *countingLocalBackend) Type() string { return "codex" }

func (b *countingLocalBackend) ToolGuidance() string { return "" }

// requireUnusableNode asserts err is the typed refusal for reg.
func requireUnusableNode(t *testing.T, err error, reg *orchestration.FleetNode) {
	t.Helper()
	var unusable *orchestration.RemoteNodeUnusableError
	if !errors.As(err, &unusable) {
		t.Fatalf("error = %v, want a RemoteNodeUnusableError", err)
	}
	if unusable.NodeID != reg.ID || unusable.Host != reg.Host {
		t.Fatalf("refusal names node %q at %q, want %q at %q", unusable.NodeID, unusable.Host, reg.ID, reg.Host)
	}
	if !errors.Is(err, orchestration.ErrRemoteNodeUnusable) {
		t.Fatalf("error = %v, want it to match ErrRemoteNodeUnusable", err)
	}
	var tlsRequired *orchestration.RemoteBackendTLSRequiredError
	if !errors.As(err, &tlsRequired) {
		t.Fatalf("error = %v, want it to carry the node-link TLS failure", err)
	}
}

func TestBackendFor_SelectedNodeWithoutLinkCredentialIsTerminal(t *testing.T) {
	t.Parallel()
	reg := remoteDaemonReg("daemon-terminal", "10.0.0.21:9090", "codex")
	pool := cachePool(reg)
	pool.nodeLinkTLS = noNodeLinkTLS

	holder := orchestration.NewResolveErrorHolder()
	ctx := orchestration.WithResolveErrorHolder(cacheCtx(), holder)
	if backend, ok := pool.backendFor(ctx, reg, "codex"); ok || backend != nil {
		t.Fatalf("backendFor = (%v, %v), want no backend", backend, ok)
	}
	requireUnusableNode(t, holder.Err(), reg)
	if len(pool.entries) != 0 {
		t.Fatalf("pool holds %d entries, want none", len(pool.entries))
	}
}

func TestSpawn_SelectedNodeWithoutLinkCredentialNeverSpawnsLocally(t *testing.T) {
	t.Parallel()
	agent := seenAgo("agent-02", "vs02:9091", time.Second)
	pool := balancingPool(map[string]int{}, agent)
	pool.nodeLinkTLS = noNodeLinkTLS

	local := &countingLocalBackend{}
	svc, err := orchestration.NewAgentService(
		orchestration.NewInMemoryAgentStore(),
		map[string]orchestration.AgentBackend{"codex": local},
		logger.NewAdapter(newDrainTestLogger(t)),
	)
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	wirer, ok := svc.(interface {
		SetRemoteBackendResolver(orchestration.RemoteBackendResolver)
	})
	if !ok {
		t.Fatalf("%T cannot take a remote backend resolver", svc)
	}
	wirer.SetRemoteBackendResolver(pool.resolve)

	ctx := orchestration.ContextWithTenant(context.Background(), "tenant-a")
	resp, err := svc.SpawnSession(ctx, &orchestration.SpawnSessionRequest{Backend: "codex", ProjectID: "proj-1"})
	if err == nil {
		t.Fatalf("SpawnSession = %+v, want it refused", resp)
	}
	requireUnusableNode(t, err, agent)
	if n := local.spawns.Load(); n != 0 {
		t.Fatalf("the local backend was asked for %d spawns, want none", n)
	}
}

func TestStoreBackend_RefusesABackendBuiltForAnOldBinding(t *testing.T) {
	t.Parallel()
	reg := remoteDaemonReg("daemon-rebind", "10.0.0.22:9090", "codex")
	pool := cachePool(reg)
	var generation atomic.Value
	generation.Store("trust-1")
	pool.trustGeneration = func() string { return generation.Load().(string) }

	if _, _, ok := pool.cachedBackend(reg, "codex"); ok {
		t.Fatal("an empty pool reported a cached backend")
	}
	_, binding, _ := pool.cachedBackend(reg, "codex")
	built := newPooledRemoteBackend(t, reg, "codex")

	generation.Store("trust-2")
	if got, ok := pool.storeBackend(reg, "codex", binding, built); ok || got != nil {
		t.Fatalf("storeBackend = (%p, %v), want the old binding's backend refused", got, ok)
	}
	if len(pool.entries) != 0 {
		t.Fatalf("pool holds %d entries, want none", len(pool.entries))
	}
}

func TestBackendFor_RebindingDuringBuildReturnsTheCurrentBinding(t *testing.T) {
	t.Parallel()
	reg := remoteDaemonReg("daemon-rebuild", "10.0.0.23:9090", "codex")
	pool := cachePool(reg)
	var generation atomic.Value
	generation.Store("trust-1")
	pool.trustGeneration = func() string { return generation.Load().(string) }
	var once sync.Once
	pool.nodeLinkTLS = func() *tls.Config {
		// The trust changes while the first backend is being built.
		once.Do(func() { generation.Store("trust-2") })
		return constructionNodeLinkTLS()
	}

	first := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = first.CloseAll() })

	pool.mu.Lock()
	entry, ok := pool.entries[reg.Host]
	current := pool.backendBinding(reg)
	pool.mu.Unlock()
	if !ok || entry.binding != current {
		t.Fatal("the pooled backend is not filed under the node's current binding")
	}
	if entry.backends["codex"] != first {
		t.Fatal("backendFor returned a backend the pool does not hold")
	}
	if again := remoteBackendOrFail(t, pool, reg, "codex"); again != first {
		t.Fatal("a second lookup under the same binding built a new backend")
	}
}
