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

// lifecycle_remote_resolver_rebind_test.go covers registry changes that land
// while a backend is being bound: a re-enrolment, a disable or a removal
// committed between selection, construction and publication.

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/measure"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// replaceAgent swaps the registry's record for next.ID with next.
func replaceAgent(reg *strictMockRegistry, next *fleetregistry.FleetNode) {
	for i, a := range reg.agents {
		if a.ID == next.ID {
			reg.agents[i] = next
		}
	}
}

// TestBackendFor_ReenrolmentDuringBuildIsNotPublished pins that a key change
// the registry commits while the backend is being built, with no resolver
// installing the new key meanwhile, is caught at publication: the backend
// pinned to the superseded key is never filed nor returned.
func TestBackendFor_ReenrolmentDuringBuildIsNotPublished(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.31:9090"
	regA := remoteDaemonReg("daemon-reenrolled", host, "claude")
	regA.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	regB := remoteDaemonReg("daemon-reenrolled", host, "claude")
	regB.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-b"}
	pool := cachePool(regA)
	registry := pool.registry.(*strictMockRegistry)
	var once sync.Once
	pool.nodeLinkTLS = func() *tls.Config {
		once.Do(func() { replaceAgent(registry, regB) })
		return constructionNodeLinkTLS()
	}

	holder := orchestration.NewResolveErrorHolder()
	ctx := orchestration.WithResolveErrorHolder(cacheCtx(), holder)
	if got, ok := pool.backendFor(ctx, regA, "claude"); ok || got != nil {
		t.Fatalf("backendFor(superseded key) = (%v, %v), want it refused", got, ok)
	}
	if !errors.Is(holder.Err(), errRemoteBindingChanged) {
		t.Fatalf("resolve error = %v, want the binding-changed refusal", holder.Err())
	}
	pool.mu.Lock()
	n := len(pool.entries)
	pool.mu.Unlock()
	if n != 0 {
		t.Fatalf("pool holds %d entries, want the superseded key's backend never published", n)
	}
}

// TestResolve_DisableDuringARetriedBindingIsNotDispatchedTo pins that a node
// disabled (its key unchanged) while a trust change makes the binding retry
// is not sent the call: selection runs again, finds no eligible node, the
// reservation is released and the spawn fails with a terminal refusal.
func TestResolve_DisableDuringARetriedBindingIsNotDispatchedTo(t *testing.T) {
	t.Parallel()

	agent := seenAgo("agent-disabled", "vs21:9091", time.Second)
	pool := balancingPool(map[string]int{}, agent)
	registry := pool.registry.(*strictMockRegistry)
	var generation atomic.Value
	generation.Store("trust-1")
	pool.trustGeneration = func() string { return generation.Load().(string) }
	disabled := *agent
	disabled.Status = fleetregistry.FleetNodeStatusDisabled
	var once sync.Once
	pool.nodeLinkTLS = func() *tls.Config {
		once.Do(func() {
			generation.Store("trust-2")
			replaceAgent(registry, &disabled)
		})
		return constructionNodeLinkTLS()
	}

	holder := orchestration.NewResolveErrorHolder()
	ctx := orchestration.WithResolveErrorHolder(
		orchestration.WithSpawnPlacement(orchestration.ContextWithTenant(context.Background(), "tenant-a")), holder)
	if backend, ok := pool.resolve(ctx, "codex", ""); ok || backend != nil {
		t.Fatalf("resolve = (%v, %v), want the disabled node refused", backend, ok)
	}
	var unusable *orchestration.RemoteNodeUnusableError
	if !errors.As(holder.Err(), &unusable) || unusable.NodeID != agent.ID {
		t.Fatalf("resolve error = %v, want a RemoteNodeUnusableError naming %s", holder.Err(), agent.ID)
	}
	pool.mu.Lock()
	n := len(pool.entries)
	pool.mu.Unlock()
	if n != 0 {
		t.Fatalf("pool holds %d entries, want none", n)
	}
	pool.placeMu.Lock()
	placed := len(pool.placements[agent.Host])
	pool.placeMu.Unlock()
	if placed != 0 {
		t.Fatalf("%d placements still reserved on %s, want the reservation released", placed, agent.Host)
	}
}

// TestSpawn_SupersededNodeWithoutReplacementNeverSpawnsLocally pins, through
// the service, that a spawn whose selected node was rekeyed and disabled
// while binding, and for which reselection finds no other node, fails with a
// terminal refusal instead of running on the local backend of the same name.
func TestSpawn_SupersededNodeWithoutReplacementNeverSpawnsLocally(t *testing.T) {
	t.Parallel()

	agent := seenAgo("agent-gone", "vs22:9091", time.Second)
	pool := balancingPool(map[string]int{}, agent)
	pool.nodeLinkTLS = constructionNodeLinkTLS
	disabled := *agent
	disabled.Status = fleetregistry.FleetNodeStatusDisabled
	disabled.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "rekeyed"}
	pool.registry = &disablingRegistry{strictMockRegistry: pool.registry.(*strictMockRegistry), next: &disabled}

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
	var unusable *orchestration.RemoteNodeUnusableError
	if !errors.As(err, &unusable) || !errors.Is(err, orchestration.ErrRemoteNodeUnusable) {
		t.Fatalf("SpawnSession error = %v, want a RemoteNodeUnusableError", err)
	}
	if n := local.spawns.Load(); n != 0 {
		t.Fatalf("the local backend was asked for %d spawns, want none", n)
	}
}

// TestBackendFor_FailedReplacementBuildRetiresTheSupersededBackend pins that
// once the registry confirms the node's new binding, the backend cached under
// the old one stops taking operations even when the replacement cannot be
// built.
func TestBackendFor_FailedReplacementBuildRetiresTheSupersededBackend(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.32:9090"
	regA := remoteDaemonReg("daemon-rebuilt", host, "claude")
	regA.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	regB := remoteDaemonReg("daemon-rebuilt", host, "claude")
	regB.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-b"}
	pool := cachePool(regA)
	old := remoteBackendOrFail(t, pool, regA, "claude")

	replaceAgent(pool.registry.(*strictMockRegistry), regB)
	pool.nodeLinkTLS = noNodeLinkTLS
	if got, ok := pool.backendFor(cacheCtx(), regB, "claude"); ok || got != nil {
		t.Fatalf("backendFor(no link credential) = (%v, %v), want it refused", got, ok)
	}
	if !old.PoolClosed() {
		t.Fatal("the superseded backend still holds its pool open; it must be retired")
	}
	pool.mu.Lock()
	_, cached := pool.entries[host]
	pool.mu.Unlock()
	if cached {
		t.Fatal("the superseded binding is still filed for the host")
	}
}

// removingRegistry answers the first GetFleetNode as the production registry
// does for a node removed since selection: the node is gone from the list and
// the read fails with FleetNodeNotFoundError.
type removingRegistry struct {
	*strictMockRegistry
	once    sync.Once
	removed string
}

func (r *removingRegistry) GetFleetNode(ctx context.Context, tenantID, nodeID string) (*fleetregistry.FleetNode, error) {
	gone := false
	r.once.Do(func() {
		r.removed = nodeID
		kept := r.agents[:0]
		for _, a := range r.agents {
			if a.ID != nodeID {
				kept = append(kept, a)
			}
		}
		r.agents = kept
		gone = true
	})
	if gone {
		return nil, &fleetregistry.FleetNodeNotFoundError{TenantID: tenantID, NodeID: nodeID}
	}
	return r.strictMockRegistry.GetFleetNode(ctx, tenantID, nodeID)
}

// TestResolve_NodeRemovedBeforeBindingSelectsAnother pins that a selected
// node removed before it is bound is a superseded registration, recognised
// by the fleet registry's own not-found error: selection runs again and the
// spawn lands on the other eligible node.
func TestResolve_NodeRemovedBeforeBindingSelectsAnother(t *testing.T) {
	t.Parallel()

	first := seenAgo("agent-r1", "vs23:9091", time.Second)
	second := seenAgo("agent-r2", "vs24:9091", time.Second)
	pool := balancingPool(map[string]int{}, first, second)
	pool.nodeLinkTLS = constructionNodeLinkTLS
	registry := &removingRegistry{strictMockRegistry: pool.registry.(*strictMockRegistry)}
	pool.registry = registry

	holder := orchestration.NewResolveErrorHolder()
	ctx := orchestration.WithResolveErrorHolder(
		orchestration.WithSpawnPlacement(orchestration.ContextWithTenant(context.Background(), "tenant-a")), holder)
	backend, ok := pool.resolve(ctx, "codex", "")
	if !ok || backend == nil {
		t.Fatalf("resolve = (%v, %v), err %v; want the remaining node bound", backend, ok, holder.Err())
	}
	if remote, isRemote := backend.(*orchestration.RemoteACPBackend); isRemote {
		t.Cleanup(func() { _ = remote.CloseAll() })
	}
	remaining := first.Host
	if registry.removed == first.ID {
		remaining = second.Host
	}
	pool.mu.Lock()
	_, bound := pool.entries[remaining]
	n := len(pool.entries)
	pool.mu.Unlock()
	if !bound || n != 1 {
		t.Fatalf("pool entries = %d (remaining node bound: %v), want only %s", n, bound, remaining)
	}
}

// TestSpawn_RetiredSpawnRetryOnAOneSlotNodeIsNotReadmitted pins, with the
// production placement logic, that a spawn whose instance is retired between
// its placement and its RPC rebinds on the same node without being admitted
// again: on a node with room for exactly one spawn, the retry is not refused
// for the slot its own first lookup reserved, and one placement is recorded.
func TestSpawn_RetiredSpawnRetryOnAOneSlotNodeIsNotReadmitted(t *testing.T) {
	t.Parallel()

	// Never dialled successfully: the RPC fails fast, after the retry.
	agent := seenAgo("agent-oneslot", "127.0.0.1:19998", time.Second)
	agent.HostMetrics.CPUCount = measure.Measured(2) // (0.90-0.25)*2 cores: room for one
	pool := balancingPool(map[string]int{}, agent)
	pool.nodeLinkTLS = constructionNodeLinkTLS
	var generation atomic.Value
	generation.Store("trust-1")
	pool.trustGeneration = func() string { return generation.Load().(string) }
	admission, err := pool.admissionLocked()
	if err != nil {
		t.Fatalf("admission: %v", err)
	}
	if room := admission.MeasuredRoom(agent.HostMetrics); room != 1 {
		t.Fatalf("measured room = %d, want a node with room for one spawn", room)
	}

	var mu sync.Mutex
	var placing []bool
	var once sync.Once
	resolve := func(ctx context.Context, backend, projectID string) (orchestration.AgentBackend, bool) {
		mu.Lock()
		placing = append(placing, orchestration.SpawnPlacementFromContext(ctx))
		mu.Unlock()
		got, ok := pool.resolve(ctx, backend, projectID)
		if remote, isRemote := got.(*orchestration.RemoteACPBackend); ok && isRemote {
			// The node's trust changes after the placement: the instance
			// handed out is retired before the spawn RPC is sent.
			once.Do(func() {
				generation.Store("trust-2")
				remote.Retire()
			})
		}
		return got, ok
	}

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
	wirer.SetRemoteBackendResolver(resolve)

	ctx := orchestration.ContextWithTenant(context.Background(), "tenant-a")
	_, err = svc.SpawnSession(ctx, &orchestration.SpawnSessionRequest{Backend: "codex", ProjectID: "proj-1"})
	var refused *orchestration.FleetCapacityRefusedError
	if errors.As(err, &refused) {
		t.Fatalf("the retry was refused for capacity its own placement reserved: %v", err)
	}
	if n := local.spawns.Load(); n != 0 {
		t.Fatalf("the local backend was asked for %d spawns, want none", n)
	}
	mu.Lock()
	lookups := append([]bool(nil), placing...)
	mu.Unlock()
	if len(lookups) != 2 || !lookups[0] || lookups[1] {
		t.Fatalf("lookups placing = %v, want one placement and one rebinding", lookups)
	}
	pool.placeMu.Lock()
	placed := len(pool.placements[agent.Host])
	pool.placeMu.Unlock()
	if placed != 1 {
		t.Fatalf("%d placements recorded for one spawn, want 1", placed)
	}
}
