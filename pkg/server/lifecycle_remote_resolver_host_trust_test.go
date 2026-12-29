//go:build !integration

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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// linkNode is a fleet node's node-link listener: a gRPC server with no
// services, so an RPC that passes the TLS handshake is answered
// Unimplemented. The certificate it serves can be switched, and dropConns
// closes every open connection so the control plane's next RPC reconnects.
type linkNode struct {
	addr  string
	cert  atomic.Pointer[tls.Certificate]
	mu    sync.Mutex
	conns []net.Conn
	// holding makes every RPC stay open until its context ends, after a
	// send on calls, so an operation on a backend stays in flight.
	holding atomic.Bool
	calls   chan struct{}
}

func (n *linkNode) Accept(l net.Listener) (net.Conn, error) {
	c, err := l.Accept()
	if err == nil {
		n.mu.Lock()
		n.conns = append(n.conns, c)
		n.mu.Unlock()
	}
	return c, err
}

type linkNodeListener struct {
	net.Listener
	node *linkNode
}

func (l linkNodeListener) Accept() (net.Conn, error) { return l.node.Accept(l.Listener) }

func startLinkNode(t *testing.T, cert tls.Certificate) *linkNode {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &linkNode{addr: lis.Addr().String(), calls: make(chan struct{}, 8)}
	n.cert.Store(&cert)
	srv := ggrpc.NewServer(ggrpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return n.cert.Load(), nil
		},
	})), ggrpc.UnknownServiceHandler(n.handleUnknown))
	go func() { _ = srv.Serve(linkNodeListener{Listener: lis, node: n}) }()
	t.Cleanup(srv.Stop)
	return n
}

// handleUnknown answers every RPC Unimplemented, as a server with no
// services does; while holding is set it reports the call on calls and
// keeps it open until its context ends.
func (n *linkNode) handleUnknown(_ any, stream ggrpc.ServerStream) error {
	if !n.holding.Load() {
		return status.Error(codes.Unimplemented, "unknown service")
	}
	select {
	case n.calls <- struct{}{}:
	default:
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

// serve switches the node's certificate and closes its open connections.
func (n *linkNode) serve(cert tls.Certificate) {
	n.cert.Store(&cert)
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, c := range n.conns {
		_ = c.Close()
	}
	n.conns = nil
}

// issueNodeCert issues, under ca, a node-link server certificate naming name
// for key.
func issueNodeCert(t *testing.T, ca *testCA, name string, key *ecdsa.PrivateKey) tls.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(testSerial.Add(1)),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func newNodeKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// linkNodeReg registers the node at addr under principal, pinned to key.
func linkNodeReg(t *testing.T, id, addr, principal string, key *ecdsa.PrivateKey) *fleetregistry.FleetNode {
	t.Helper()
	probe := issueNodeCert(t, newTestCA(t, "thumbprint probe"), principal, key)
	reg := remoteDaemonReg(id, addr, "claude", "codex")
	reg.Metadata = map[string]string{
		fleetregistry.FleetNodePrincipalMetadataKey:    principal,
		fleetregistry.FleetNodePrincipalKeyMetadataKey: qrdbsdk.ComputeSPKIThumbprint(probe.Leaf),
	}
	return reg
}

// switchableTrust is the control plane's node-link trust: the CAs it
// verifies fleet nodes against, which the test changes.
type switchableTrust struct {
	mu         sync.Mutex
	generation int
	cas        map[string]*x509.Certificate
}

func newSwitchableTrust(cas ...*testCA) *switchableTrust {
	tr := &switchableTrust{cas: map[string]*x509.Certificate{}}
	for _, ca := range cas {
		tr.cas[string(ca.cert.Raw)] = ca.cert
	}
	return tr
}

func (tr *switchableTrust) remove(ca *testCA) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	delete(tr.cas, string(ca.cert.Raw))
	tr.generation++
}

func (tr *switchableTrust) install(t *testing.T, pool *remoteBackendPool) {
	t.Helper()
	tokenURL, certFile := operatorTokenServer(t)
	pool.tokenURL = tokenURL
	pool.tokenURLIsOwn = true
	pool.caCertPath = certFile
	pool.trustGeneration = func() string {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return "trust-" + string(rune('0'+tr.generation))
	}
	pool.trustsCA = func(der []byte) bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return tr.cas[string(der)] != nil
	}
	pool.nodeLinkTLS = func() *tls.Config {
		return &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{{Certificate: [][]byte{{0x01}}}},
			RootCAs:      tr.roots(),
		}
	}
	pool.nodeLinkRoots = tr.roots
}

// roots is the pool of the CAs trusted now.
func (tr *switchableTrust) roots() *x509.CertPool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	roots := x509.NewCertPool()
	for _, c := range tr.cas {
		roots.AddCert(c)
	}
	return roots
}

// add trusts ca from now on.
func (tr *switchableTrust) add(ca *testCA) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.cas[string(ca.cert.Raw)] = ca.cert
	tr.generation++
}

const handshakeRefusedText = "authentication handshake failed"

// linkRPC sends one RPC through b until its connection is settled: nil when
// the node link's handshake was accepted (the node answers Unimplemented),
// the error when the handshake was refused.
func linkRPC(t *testing.T, b *orchestration.RemoteACPBackend) error {
	t.Helper()
	var last error
	for range 100 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := b.ListModels(ctx)
		cancel()
		switch {
		case err == nil:
			t.Fatal("the node answered an RPC it does not serve")
		case strings.Contains(err.Error(), "code = Unimplemented"):
			return nil
		case strings.Contains(err.Error(), handshakeRefusedText):
			return err
		}
		last = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the node link never settled: %v", last)
	return nil
}

func acceptLink(t *testing.T, b *orchestration.RemoteACPBackend, what string) {
	t.Helper()
	if err := linkRPC(t, b); err != nil {
		t.Fatalf("%s: the node-link handshake was refused: %v", what, err)
	}
}

// acceptLinkAfterRefusal is acceptLink for a connection whose last
// handshake was refused: gRPC reports that refusal until its reconnect
// backoff runs out, so refusals are retried for a bounded time.
func acceptLinkAfterRefusal(t *testing.T, b *orchestration.RemoteACPBackend, what string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := linkRPC(t, b)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the node-link handshake was refused: %v", what, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func refuseLink(t *testing.T, b *orchestration.RemoteACPBackend, what, want string) {
	t.Helper()
	err := linkRPC(t, b)
	if err == nil {
		t.Fatalf("%s: the node-link handshake was accepted", what)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: refused with %v, want %q", what, err, want)
	}
}

// Two hosts verified under different member CAs, through the backends the
// pool returns: removing one host's CA retires that host's pooled backend
// only. The other host's backend is kept, and when it reconnects its node is
// verified against the current trust, not the roots captured when the
// backend was built: a certificate under the removed CA is refused.
func TestRemoteBackendPool_TrustGenerationIsPerHost(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "host A member CA"), newTestCA(t, "host B member CA")
	keyA, keyB := newNodeKey(t), newNodeKey(t)
	nodeA := startLinkNode(t, issueNodeCert(t, caA, "agent-host-a", keyA))
	nodeB := startLinkNode(t, issueNodeCert(t, caB, "agent-host-b", keyB))
	regA := linkNodeReg(t, "daemon-host-a", nodeA.addr, "agent-host-a", keyA)
	regB := linkNodeReg(t, "daemon-host-b", nodeB.addr, "agent-host-b", keyB)
	pool := cachePool(regA, regB)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)

	first := map[string]*orchestration.RemoteACPBackend{}
	for _, reg := range []*fleetregistry.FleetNode{regA, regB} {
		built := remoteBackendOrFail(t, pool, reg, "codex")
		t.Cleanup(func() { _ = built.CloseAll() })
		first[reg.Host] = built
		acceptLink(t, built, reg.ID)
	}
	for _, reg := range []*fleetregistry.FleetNode{regA, regB} {
		if got := remoteBackendOrFail(t, pool, reg, "codex"); got != first[reg.Host] {
			t.Fatalf("a verified handshake retired the pooled backend of %s", reg.ID)
		}
	}

	// Host A's CA leaves the trust, which moves the whole generation.
	trust.remove(caA)
	if got, _, _, ok := pool.cachedBackend(regB, "codex"); !ok || got != first[regB.Host] {
		t.Fatal("a change of host A's trust retired host B's pooled backend")
	}
	if _, _, _, ok := pool.cachedBackend(regA, "codex"); ok {
		t.Fatal("host A's pooled backend outlived the CA its chain was verified under")
	}

	// Host B's node reconnects with a certificate, for its own key, under
	// the removed CA, which the kept backend's construction roots still
	// hold: the handshake verifies under the roots trusted now, which do not.
	nodeB.serve(issueNodeCert(t, caA, "agent-host-b", keyB))
	refuseLink(t, first[regB.Host], "a reconnect under the removed CA", "certificate signed by unknown authority")
	nodeB.serve(issueNodeCert(t, caB, "agent-host-b", keyB))
	acceptLinkAfterRefusal(t, first[regB.Host], "a reconnect under the still-trusted CA")
}

// Two backends of one host, each with its own connection: the CA each was
// verified under is recorded for that backend, so removing the CA one of
// them verified under retires only that one. A handshake the node-identity
// check refuses records nothing.
func TestRemoteBackendPool_TrustIsRecordedPerBackend(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA before rotation"), newTestCA(t, "member CA after rotation")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caA, "agent-rotating", key))
	reg := linkNodeReg(t, "daemon-rotating", node.addr, "agent-rotating", key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)

	claude := remoteBackendOrFail(t, pool, reg, "claude")
	t.Cleanup(func() { _ = claude.CloseAll() })
	acceptLink(t, claude, "claude under the CA before rotation")

	node.serve(issueNodeCert(t, caB, "agent-rotating", key))
	codex := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = codex.CloseAll() })
	acceptLink(t, codex, "codex under the CA after rotation")

	// A node presenting another key under the old CA is refused by the
	// identity check; the CA its chain verified under is not recorded.
	node.serve(issueNodeCert(t, caA, "agent-rotating", newNodeKey(t)))
	refuseLink(t, codex, "a certificate for another key", handshakeRefusedText)

	trust.remove(caA)
	if _, _, _, ok := pool.cachedBackend(reg, "claude"); ok {
		t.Fatal("the backend verified under the removed CA is still pooled")
	}
	if got, _, _, ok := pool.cachedBackend(reg, "codex"); !ok || got != codex {
		t.Fatal("the backend verified under the still-trusted CA was retired")
	}
}

// A handshake the node-identity check refuses leaves the CA the backend last
// verified under recorded, even when the refused chain verified under
// another trusted CA and its certificate matches the identity only through a
// wildcard name.
func TestRemoteBackendPool_RefusedIdentityKeepsTheRecordedCA(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA verified"), newTestCA(t, "member CA of the refused handshake")
	key := newNodeKey(t)
	const principal = "agent-exact.fleet.test"
	node := startLinkNode(t, issueNodeCert(t, caA, principal, key))
	reg := linkNodeReg(t, "daemon-exact", node.addr, principal, key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the node under its registered name")

	wildcard := &x509.Certificate{
		SerialNumber: big.NewInt(testSerial.Add(1)),
		Subject:      pkix.Name{CommonName: "agent-wildcard"},
		DNSNames:     []string{"*.fleet.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, wildcard, caB.cert, &key.PublicKey, caB.key)
	if err != nil {
		t.Fatal(err)
	}
	node.serve(tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
	refuseLink(t, b, "a certificate naming the identity only by a wildcard", handshakeRefusedText)

	pool.mu.Lock()
	link := pool.links[b]
	pool.mu.Unlock()
	if link == nil {
		t.Fatal("the backend has no node-link record")
	}
	if got := link.get(); string(got) != string(caA.cert.Raw) {
		t.Fatal("a handshake the identity check refused replaced the CA the backend last verified under")
	}
}

// A backend dropped because the CA its node link verified under left the
// trust is closed: its open connection is torn down and a call on it fails.
func TestRemoteBackendPool_EvictedBackendIsClosed(t *testing.T) {
	t.Parallel()
	caA, caB := newTestCA(t, "member CA withdrawn"), newTestCA(t, "member CA kept")
	key := newNodeKey(t)
	node := startLinkNode(t, issueNodeCert(t, caA, "agent-evicted", key))
	reg := linkNodeReg(t, "daemon-evicted", node.addr, "agent-evicted", key)
	pool := cachePool(reg)
	trust := newSwitchableTrust(caA, caB)
	trust.install(t, pool)

	b := remoteBackendOrFail(t, pool, reg, "codex")
	t.Cleanup(func() { _ = b.CloseAll() })
	acceptLink(t, b, "the node under the CA about to be withdrawn")

	trust.remove(caA)
	if _, _, _, ok := pool.cachedBackend(reg, "codex"); ok {
		t.Fatal("the backend verified under the withdrawn CA is still pooled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := b.ListModels(ctx)
	if err == nil || strings.Contains(err.Error(), "code = Unimplemented") {
		t.Fatalf("a call on the evicted backend reached the node: %v", err)
	}
}
