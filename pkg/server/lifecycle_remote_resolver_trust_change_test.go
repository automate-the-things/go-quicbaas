//go:build !integration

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
	"bytes"
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// dropConns closes every connection the node accepted, so the next RPC on a
// backend dials, and handshakes, again.
func (n *linkNode) dropConns() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.conns {
		_ = c.Close()
	}
	n.conns = nil
}

// A backend built while only CA A was trusted, and kept in the pool when CA
// B joined (its link verified under A, still trusted), reconnects to the same
// registered node, with the same key, presenting a certificate B issued: the
// handshake verifies under the roots trusted at that moment.
func TestRemoteBackendPool_RetainedBackendReconnectsUnderANewlyTrustedCA(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA at build"), newTestCA(t, "member CA joined later")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caA, "agent-reissued", key))
	reg := linkNodeReg(t, "daemon-reissued", node.addr, "agent-reissued", key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA)
	trust.install(t, pool)

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the node under the CA trusted at build")

	trust.add(caB)
	if got, _, _, ok := pool.cachedBackend(reg, "codex"); !ok || got != b {
		t.Fatal("the backend verified under a CA still trusted left the pool when another CA joined")
	}
	reissued := issueNodeCert(t, caB, "agent-reissued", key)
	node.cert.Store(&reissued)
	node.dropConns()
	acceptLinkAfterRefusal(t, b, "the same node reconnecting under the CA that joined after the build")

	pool.mu.Lock()
	link := pool.links[b]
	pool.mu.Unlock()
	if link == nil || string(link.get()) != string(caB.cert.Raw) {
		t.Fatal("the reconnect did not record the CA it verified under")
	}
}

// When a CA is withdrawn, a connection verified only under it is closed as
// soon as the trust change is announced, with no later lookup of its host.
func TestRemoteBackendPool_WithdrawalClosesAnOpenLinkWithoutALookup(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA withdrawn"), newTestCA(t, "member CA kept")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caA, "agent-open", key))
	reg := linkNodeReg(t, "daemon-open", node.addr, "agent-open", key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)
	srv := &Server{}
	srv.onNodeLinkTrustChange(pool.revalidateLinks)

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the node under the CA about to be withdrawn")

	trust.remove(caA)
	srv.notifyNodeLinkTrustChange()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := b.ListModels(ctx)
	if err == nil || strings.Contains(err.Error(), "code = Unimplemented") {
		t.Fatalf("the open link under the withdrawn CA still carries calls: %v", err)
	}
	pool.mu.Lock()
	_, pooled := pool.entries[reg.Host].backends["codex"]
	pool.mu.Unlock()
	if pooled {
		t.Fatal("the backend verified under the withdrawn CA is still pooled")
	}
}

// linkCarriesCalls reports whether b's link still carries an RPC: the node
// answers Unimplemented.
func linkCarriesCalls(b *orchestration.RemoteACPBackend) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := b.ListModels(ctx)
	return err != nil && strings.Contains(err.Error(), "code = Unimplemented")
}

// Finding 2: a reconnect checks its CA is trusted and the withdrawal of that
// CA, with its revalidation, runs before the handshake records it. The
// revalidation must not pass the backend on the CA recorded before the
// reconnect: the backend is closed, never left open under the withdrawn CA.
func TestRemoteBackendPool_ReconnectRacingAWithdrawalIsClosed(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA withdrawn mid-handshake"), newTestCA(t, "member CA kept")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caB, "agent-race", key))
	reg := linkNodeReg(t, "daemon-race", node.addr, "agent-race", key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)
	srv := &Server{}
	srv.onNodeLinkTrustChange(pool.revalidateLinks)

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the node under the kept CA")

	var armed atomic.Bool
	revalidated := make(chan struct{})
	inner := pool.trustsCA
	pool.trustsCA = func(der []byte) bool {
		ok := inner(der)
		if bytes.Equal(der, caA.cert.Raw) && armed.CompareAndSwap(true, false) {
			// The check has read the trust; the withdrawal lands now.
			trust.remove(caA)
			go func() {
				srv.notifyNodeLinkTrustChange()
				close(revalidated)
			}()
			select {
			case <-revalidated:
			case <-time.After(500 * time.Millisecond):
			}
		}
		return ok
	}
	armed.Store(true)
	node.serve(issueNodeCert(t, caA, "agent-race", key))
	// gRPC redials with backoff after the node dropped the link: call until
	// a reconnect has reached the check.
	deadline := time.After(20 * time.Second)
	for waiting := true; waiting; {
		_ = linkCarriesCalls(b)
		select {
		case <-revalidated:
			waiting = false
		case <-deadline:
			t.Fatal("the reconnect never checked the CA about to be withdrawn")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if linkCarriesCalls(b) {
		t.Fatal("the link reconnected under the withdrawn CA still carries calls")
	}
	pool.mu.Lock()
	_, pooled := pool.entries[reg.Host].backends["codex"]
	pool.mu.Unlock()
	if pooled {
		t.Fatal("the backend that reconnected under the withdrawn CA is still pooled")
	}
}

// Finding 3: a re-enrollment retires the host's backends, and one an
// operation still uses keeps its pool open until it ends. A withdrawal of the
// CA such a backend's link verified under closes it at once.
func TestRemoteBackendPool_WithdrawalClosesABackendAReEnrollmentDropped(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA withdrawn after re-enrollment"), newTestCA(t, "member CA kept")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caA, "agent-reenroll", key))
	reg := linkNodeReg(t, "daemon-before", node.addr, "agent-reenroll", key)
	again := linkNodeReg(t, "daemon-after", node.addr, "agent-reenroll", key)
	pool := cachePool(reg, again)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)
	srv := &Server{}
	srv.onNodeLinkTrustChange(pool.revalidateLinks)

	held := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = held.CloseAll() })
	acceptLink(t, held, "the node before its re-enrollment")

	// An operation on the backend is in flight across the re-enrollment:
	// the replaced backend is retired, and keeps its pool open for it.
	node.holding.Store(true)
	inFlight := make(chan error, 1)
	go func() {
		_, err := held.ListModels(context.Background())
		inFlight <- err
	}()
	select {
	case <-node.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("the operation on the held backend never reached the node")
	}

	fresh := remoteBackendOrFail(t, pool, again, "codex")
	t.Cleanup(func() { _ = fresh.CloseAll() })
	if fresh == held {
		t.Fatal("the re-enrollment kept the old backend pooled")
	}
	if held.PoolClosed() {
		t.Fatal("the re-enrollment closed a backend an operation still uses")
	}

	trust.remove(caA)
	srv.notifyNodeLinkTrustChange()

	if !held.PoolClosed() {
		t.Fatal("the dropped backend's link under the withdrawn CA is still open")
	}
	select {
	case err := <-inFlight:
		if err == nil {
			t.Fatal("the operation under the withdrawn CA succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the operation under the withdrawn CA was not ended")
	}
	pool.mu.Lock()
	_, tracked := pool.links[held]
	pool.mu.Unlock()
	if tracked {
		t.Fatal("the closed backend is still tracked")
	}
}

// An embedded agent's in-process link has no CA to revalidate: a change of
// the trusted CAs neither evicts nor closes its backend.
func TestRemoteBackendPool_TrustChangeLeavesEmbeddedLinks(t *testing.T) {
	t.Parallel()
	caA := newTestCA(t, "member CA withdrawn")
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	plain := ggrpc.NewServer()
	go func() { _ = plain.Serve(lis) }()
	t.Cleanup(plain.Stop)

	reg := linkNodeReg(t, "daemon-embedded", lis.Addr().String(), "agent-embedded", newNodeKey(t))
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA)
	trust.install(t, pool)
	pool.embeddedDialers = NewEmbeddedDialerRegistry()
	pool.embeddedDialers.Register(reg.Host, func(context.Context, string) (*ggrpc.ClientConn, error) {
		return ggrpc.NewClient(lis.Addr().String(), ggrpc.WithTransportCredentials(insecure.NewCredentials()))
	})

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the embedded agent")

	trust.remove(caA)
	pool.revalidateLinks()
	if got, _, _, ok := pool.cachedBackend(reg, "codex"); !ok || got != b {
		t.Fatal("a trust change dropped the embedded agent's backend")
	}
	acceptLink(t, b, "the embedded agent after a trust change")
}
