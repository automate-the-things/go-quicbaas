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

// lifecycle_remote_resolver_publication_test.go covers the link records of
// backends whose publication was refused or whose replacement could not be
// built.

package server

import (
	"crypto/tls"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// A backend built for a key superseded during its construction is never
// published, and leaves no link record behind.
func TestBackendFor_RefusedPublicationLeavesNoLinkRecord(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.41:9090"
	regA := remoteDaemonReg("daemon-unpublished", host, "claude")
	regA.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	regB := remoteDaemonReg("daemon-unpublished", host, "claude")
	regB.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-b"}
	pool := cachePool(regA)
	registry := pool.registry.(*strictMockRegistry)
	var once sync.Once
	pool.nodeLinkTLS = func() *tls.Config {
		once.Do(func() { replaceAgent(registry, regB) })
		return constructionNodeLinkTLS()
	}

	if got, ok := pool.backendFor(cacheCtx(), regA, "claude"); ok || got != nil {
		t.Fatalf("backendFor(superseded key) = (%v, %v), want it refused", got, ok)
	}
	pool.mu.Lock()
	n := len(pool.links)
	pool.mu.Unlock()
	if n != 0 {
		t.Fatalf("pool holds %d link records, want none for the unpublished backend", n)
	}
}

// A build that fails after only the trust changed leaves the node's backend
// whose link is still verified in place: it is neither retired nor unfiled.
func TestBackendFor_FailedBuildAfterATrustChangeKeepsAVerifiedBackend(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.42:9090"
	reg := remoteDaemonReg("daemon-trust-changed", host, "claude")
	reg.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	pool := cachePool(reg)
	var genMu sync.Mutex
	generation := "trust-1"
	pool.trustGeneration = func() string {
		genMu.Lock()
		defer genMu.Unlock()
		return generation
	}
	pool.trustsCA = func([]byte) bool { return true }
	first := remoteBackendOrFail(t, pool, reg, "claude")
	t.Cleanup(func() { _ = first.CloseAll() })
	pool.mu.Lock()
	link := pool.links[first]
	pool.mu.Unlock()
	if link == nil {
		t.Fatal("the bound backend has no link record")
	}
	link.set([]byte("member CA still trusted"))

	// The trust changes while the next backend is being built, and the
	// build then fails.
	pool.nodeLinkTLS = func() *tls.Config {
		genMu.Lock()
		generation = "trust-2"
		genMu.Unlock()
		pool.revalidateLinks()
		return noNodeLinkTLS()
	}
	if got, ok := pool.backendFor(cacheCtx(), reg, "codex"); ok || got != nil {
		t.Fatalf("backendFor(no link credential) = (%v, %v), want it refused", got, ok)
	}
	if first.PoolClosed() {
		t.Fatal("the backend whose link is still verified was retired after a trust change alone")
	}
	pool.mu.Lock()
	entry := pool.entries[host]
	var filed *orchestration.RemoteACPBackend
	if entry != nil {
		filed = entry.backends["claude"]
	}
	pool.mu.Unlock()
	if filed != first {
		t.Fatal("the backend whose link is still verified is no longer filed for its host")
	}
}

// When the replacement for a re-keyed node cannot be built, the old key's
// backend is detached: it keeps its link record, so a later withdrawal of its
// CA still closes it.
func TestBackendFor_FailedRekeyedBuildDetachesTheRecordedBackend(t *testing.T) {
	t.Parallel()

	const host = "10.0.0.43:9090"
	regA := remoteDaemonReg("daemon-rekeyed", host, "claude")
	regA.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-a"}
	regB := remoteDaemonReg("daemon-rekeyed", host, "claude")
	regB.Metadata = map[string]string{fleetregistry.FleetNodePrincipalKeyMetadataKey: "key-b"}
	pool := cachePool(regA)
	pool.trustsCA = func([]byte) bool { return true }
	old := remoteBackendOrFail(t, pool, regA, "claude")
	pool.mu.Lock()
	link := pool.links[old]
	pool.mu.Unlock()
	if link == nil {
		t.Fatal("the bound backend has no link record")
	}
	link.set([]byte("member CA trusted"))

	replaceAgent(pool.registry.(*strictMockRegistry), regB)
	pool.nodeLinkTLS = noNodeLinkTLS
	if got, ok := pool.backendFor(cacheCtx(), regB, "claude"); ok || got != nil {
		t.Fatalf("backendFor(no link credential) = (%v, %v), want it refused", got, ok)
	}
	if !old.PoolClosed() {
		t.Fatal("the superseded backend still holds its pool open; it must be retired")
	}
	pool.mu.Lock()
	_, detached := pool.detached[old]
	kept := pool.links[old]
	_, cached := pool.entries[host]
	pool.mu.Unlock()
	if cached {
		t.Fatal("the superseded binding is still filed for the host")
	}
	if !detached {
		t.Fatal("the retired backend is not detached")
	}
	if kept != link {
		t.Fatal("the retired backend lost its link record")
	}
}
