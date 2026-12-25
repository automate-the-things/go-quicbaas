//go:build !integration

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

var testSerial atomic.Int64

func newTestCA(t *testing.T, name string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(testSerial.Add(1)),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

func (ca *testCA) issue(t *testing.T, name string, usage x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(testSerial.Add(1)),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

type clusterCAFixture struct {
	own, peer, stranger *testCA
	server              *Server
	src                 *fakeClusterClientCASource
	base                *tls.Config
}

const testNodeName = "node.test"

func newClusterCAFixture(t *testing.T, mode string) *clusterCAFixture {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	f := &clusterCAFixture{
		own:      newTestCA(t, "own platform CA"),
		peer:     newTestCA(t, "peer platform CA"),
		stranger: newTestCA(t, "stranger CA"),
	}
	f.base = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{f.own.issue(t, testNodeName, x509.ExtKeyUsageServerAuth)},
		ClientCAs:    f.own.pool(),
		ClientAuth:   tls.VerifyClientCertIfGiven,
	}
	cfg := &config.Config{}
	cfg.Server.Mode = mode
	cfg.Raft.NodeID = 1
	f.server = &Server{config: cfg, logger: log, tlsConfig: f.base}
	// Node 1 (this node) leads; node 2 published the peer CA.
	f.src = &fakeClusterClientCASource{
		entries: map[string][]byte{"node-1": f.own.pem, "node-2": f.peer.pem},
		ids:     map[uint64]bool{1: true, 2: true},
		leader:  1,
	}
	f.server.clusterClientCAs.source = f.src
	return f
}

// fakeClusterClientCASource stands in for the replicated store and the
// platform shard's membership.
type fakeClusterClientCASource struct {
	mu         sync.Mutex
	entries    map[string][]byte
	ids        map[uint64]bool
	leader     uint64
	listErr    error
	membersErr error
	removeErr  error
	removed    []string
	listCalls  int
	// block, when set, holds bundles until it is closed.
	block chan struct{}
}

func (f *fakeClusterClientCASource) bundles(ctx context.Context) (map[string][]byte, error) {
	f.mu.Lock()
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make(map[string][]byte, len(f.entries))
	for k, v := range f.entries {
		out[k] = v
	}
	return out, nil
}

func (f *fakeClusterClientCASource) members(context.Context) (clusterClientCAMembers, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.membersErr != nil {
		return clusterClientCAMembers{}, f.membersErr
	}
	ids := make(map[uint64]bool, len(f.ids))
	for id := range f.ids {
		ids[id] = true
	}
	return clusterClientCAMembers{ids: ids, leader: f.leader}, nil
}

func (f *fakeClusterClientCASource) remove(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	delete(f.entries, key)
	f.removed = append(f.removed, key)
	return nil
}

func (f *fakeClusterClientCASource) set(fn func(*fakeClusterClientCASource)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// refresh runs one refresh in the foreground, marking the cache fresh so a
// handshake does not start another in the background.
func (f *clusterCAFixture) refresh(t *testing.T) error {
	t.Helper()
	c := &f.server.clusterClientCAs
	c.mu.Lock()
	c.checked = time.Now()
	c.mu.Unlock()
	return f.server.refreshClusterClientCAs(context.Background())
}

func (f *clusterCAFixture) mustRefresh(t *testing.T) {
	t.Helper()
	if err := f.refresh(t); err != nil {
		t.Fatalf("refresh: %v", err)
	}
}

func (f *clusterCAFixture) accepts(t *testing.T, ca *testCA) bool {
	t.Helper()
	_, serverErr, clientErr := f.handshake(t, ca.issue(t, "principal", x509.ExtKeyUsageClientAuth))
	return serverErr == nil && clientErr == nil
}

// handshake runs a TLS handshake between a client presenting clientCert and
// the server's unified listener config. It returns the server's view of the
// connection and both sides' errors.
func (f *clusterCAFixture) handshake(t *testing.T, clientCert tls.Certificate) (tls.ConnectionState, error, error) {
	t.Helper()
	cconn, sconn := net.Pipe()
	defer cconn.Close()
	type result struct {
		state tls.ConnectionState
		err   error
	}
	done := make(chan result, 1)
	go func() {
		srv := tls.Server(sconn, f.server.unifiedServerTLSConfig())
		err := srv.Handshake()
		state := srv.ConnectionState()
		_ = srv.Close()
		done <- result{state, err}
	}()
	_ = cconn.SetDeadline(time.Now().Add(10 * time.Second))
	cli := tls.Client(cconn, &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    f.own.pool(),
		ServerName: testNodeName,
		// Always present the certificate, as a PIV login does: Go's default
		// selection withholds one whose issuer the server did not advertise.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &clientCert, nil
		},
	})
	clientErr := cli.Handshake()
	if clientErr == nil {
		// TLS 1.3 verifies the client certificate after the client finishes;
		// a refusal arrives as an alert on the first read.
		_, clientErr = cli.Read(make([]byte, 1))
		if errors.Is(clientErr, net.ErrClosed) || clientErr != nil && clientErr.Error() == "EOF" {
			clientErr = nil
		}
	}
	r := <-done
	return r.state, r.err, clientErr
}

func TestUnifiedServerTLSConfig_TrustsAClusterPeerClientCA(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)

	state, serverErr, clientErr := f.handshake(t, f.peer.issue(t, "principal", x509.ExtKeyUsageClientAuth))
	if serverErr != nil || clientErr != nil {
		t.Fatalf("handshake with a peer-issued client cert failed: server=%v client=%v", serverErr, clientErr)
	}
	if len(state.VerifiedChains) == 0 {
		t.Fatal("server did not verify the client certificate")
	}
	chain := state.VerifiedChains[0]
	if root := chain[len(chain)-1]; !root.Equal(f.peer.cert) {
		t.Fatalf("verified chain root = %q, want the peer CA", root.Subject.CommonName)
	}
	if f.base.ClientCAs.Equal(f.server.serverTLSConfigRef().ClientCAs) == false {
		t.Fatal("the base config's ClientCAs was mutated")
	}
}

func TestUnifiedServerTLSConfig_RefusesAClientCANoMemberPublished(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)

	if f.accepts(t, f.stranger) {
		t.Fatal("a client certificate from a CA no member published was accepted")
	}
}

func TestUnifiedServerTLSConfig_StandaloneKeepsItsOwnClientCAs(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeStandalone)

	got, err := f.server.unifiedServerTLSConfig().GetConfigForClient(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	// Standalone keeps the base config's client CAs; the listener's copy
	// only adds the tenant SAN issuer check.
	if got.ClientCAs != f.base.ClientCAs {
		t.Fatal("standalone mode did not keep the base config's client CAs")
	}
	if got.VerifyConnection == nil {
		t.Fatal("the listener config does not check who may name a tenant by SAN")
	}
	f.server.clusterClientCAs.mu.Lock()
	refreshing, checked := f.server.clusterClientCAs.refreshing, f.server.clusterClientCAs.checked
	f.server.clusterClientCAs.mu.Unlock()
	if refreshing || !checked.IsZero() {
		t.Fatal("standalone mode started a cluster client CA refresh")
	}
}

// A member removed from the platform shard: certificates its CA issued are
// refused on the next refresh, the remaining members' are still accepted,
// and the leader deletes its published bundle.
func TestClusterClientCAs_RemovedMemberIsRefusedAndItsBundleDeleted(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	third := newTestCA(t, "third platform CA")
	f.src.set(func(s *fakeClusterClientCASource) {
		s.entries["node-3"] = third.pem
		s.ids[3] = true
	})
	f.mustRefresh(t)
	if !f.accepts(t, third) || !f.accepts(t, f.peer) {
		t.Fatal("a member-issued client certificate was refused before any removal")
	}

	f.src.set(func(s *fakeClusterClientCASource) { delete(s.ids, 3) })
	f.mustRefresh(t)

	if f.accepts(t, third) {
		t.Fatal("a client certificate issued by a removed member's CA was accepted")
	}
	if !f.accepts(t, f.peer) {
		t.Fatal("a remaining member's client certificate was refused after another member's removal")
	}
	if !f.accepts(t, f.own) {
		t.Fatal("this node's own client certificate was refused after another member's removal")
	}
	f.src.mu.Lock()
	defer f.src.mu.Unlock()
	if len(f.src.removed) != 1 || f.src.removed[0] != "node-3" {
		t.Fatalf("deleted bundles = %v, want [node-3]", f.src.removed)
	}
	if _, ok := f.src.entries["node-3"]; ok {
		t.Fatal("the removed member's bundle is still published")
	}
}

func TestClusterClientCAs_FollowerRefusesButDoesNotDelete(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.src.set(func(s *fakeClusterClientCASource) {
		delete(s.ids, 2)
		s.ids[4] = true
		s.leader = 4
	})
	f.mustRefresh(t)

	if f.accepts(t, f.peer) {
		t.Fatal("a removed member's client certificate was accepted on a follower")
	}
	f.src.mu.Lock()
	defer f.src.mu.Unlock()
	if len(f.src.removed) != 0 {
		t.Fatalf("a follower deleted %v; only the leader deletes", f.src.removed)
	}
}

func TestClusterClientCAs_DeleteErrorIsReturned(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	cause := errors.New("proposal dropped")
	f.src.set(func(s *fakeClusterClientCASource) {
		delete(s.ids, 2)
		s.removeErr = cause
	})
	if err := f.refresh(t); !errors.Is(err, cause) {
		t.Fatalf("refresh error = %v, want the delete's cause", err)
	}
	if f.accepts(t, f.peer) {
		t.Fatal("a removed member's client certificate was accepted after its bundle failed to delete")
	}
}

func TestClusterClientCAs_KeepsLastGoodOnListError(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)
	cause := errors.New("replicated store unavailable")
	f.src.set(func(s *fakeClusterClientCASource) { s.listErr = cause })

	if err := f.refresh(t); !errors.Is(err, cause) {
		t.Fatalf("refresh error = %v, want the list error", err)
	}
	if !f.accepts(t, f.peer) {
		t.Fatal("a list error dropped the peer CA from the last good set")
	}
}

func TestClusterClientCAs_KeepsLastGoodOnMembershipErrorOrEmpty(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)
	cause := errors.New("no leader")
	f.src.set(func(s *fakeClusterClientCASource) {
		delete(s.ids, 2)
		s.membersErr = cause
	})
	if err := f.refresh(t); !errors.Is(err, cause) {
		t.Fatalf("refresh error = %v, want the membership error", err)
	}
	f.src.set(func(s *fakeClusterClientCASource) { s.membersErr = nil; s.ids = map[uint64]bool{} })
	if err := f.refresh(t); err == nil {
		t.Fatal("an empty membership was accepted")
	}
	if !f.accepts(t, f.peer) {
		t.Fatal("an unreadable membership dropped the peer CA from the last good set")
	}
	f.src.mu.Lock()
	defer f.src.mu.Unlock()
	if len(f.src.removed) != 0 {
		t.Fatalf("an unreadable membership deleted %v", f.src.removed)
	}
}

func TestClusterClientCAs_NothingTrustedBeforeTheFirstRefresh(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.src.set(func(s *fakeClusterClientCASource) { s.listErr = errors.New("down") })
	f.server.clusterClientCAs.checked = time.Now()

	if f.accepts(t, f.peer) {
		t.Fatal("a peer client certificate was accepted before any refresh succeeded")
	}
}

func TestClusterClientCAs_SkipsAnUnparsableOrUnnamedBundle(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	third := newTestCA(t, "third platform CA")
	f.src.set(func(s *fakeClusterClientCASource) {
		s.entries["node-3"] = []byte("not a PEM bundle")
		s.ids[3] = true
		s.entries["stray"] = third.pem
	})
	f.mustRefresh(t)

	if !f.accepts(t, f.peer) {
		t.Fatal("an unparsable bundle dropped the other members' CAs")
	}
	if f.accepts(t, third) {
		t.Fatal("a bundle under a key that names no member was trusted")
	}
}

// The handshake never waits on the store: with a scan blocked, a handshake on
// a stale cache is served the last good set at once.
func TestClusterClientCAs_HandshakeDoesNotWaitOnASlowScan(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)
	block := make(chan struct{})
	f.src.set(func(s *fakeClusterClientCASource) { s.block = block })
	defer close(block)
	c := &f.server.clusterClientCAs
	c.mu.Lock()
	c.checked = time.Time{}
	c.mu.Unlock()

	done := make(chan bool, 1)
	go func() { done <- f.accepts(t, f.peer) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("the peer client certificate was refused while a refresh was in flight")
		}
	case <-time.After(clusterClientCAListTimeout / 2):
		t.Fatal("a handshake waited on a blocked scan")
	}
	c.mu.Lock()
	refreshing := c.refreshing
	c.mu.Unlock()
	if !refreshing {
		t.Fatal("a handshake on a stale cache did not start a background refresh")
	}
}

func (f *fakeClusterClientCASource) loads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls
}

// The handshake path does no replicated read (#3396): handshakes on a fresh
// cache load no CA bundle, handshakes on a stale cache start one background
// load between them, and a peer's rotated CA is picked up by that load.
func TestClusterClientCAs_HandshakesLoadNoBundleAndPickUpARotation(t *testing.T) {
	f := newClusterCAFixture(t, config.ServerModeCluster)
	f.mustRefresh(t)
	before := f.src.loads()

	const handshakes = 10
	for i := 0; i < handshakes; i++ {
		if !f.accepts(t, f.peer) {
			t.Fatalf("handshake %d: the peer client certificate was refused", i)
		}
	}
	if got := f.src.loads() - before; got != 0 {
		t.Fatalf("%d handshakes on a fresh cache loaded the CA bundles %d times, want 0", handshakes, got)
	}

	// The peer rotates its platform CA. Until the cache goes stale the
	// handshake serves the cached set and reads nothing.
	rotated := newTestCA(t, "rotated peer platform CA")
	f.src.set(func(s *fakeClusterClientCASource) { s.entries["node-2"] = rotated.pem })
	if f.accepts(t, rotated) {
		t.Fatal("the rotated CA was trusted before any refresh read it")
	}
	if got := f.src.loads() - before; got != 0 {
		t.Fatalf("a handshake on a fresh cache loaded the CA bundles %d times, want 0", got)
	}

	c := &f.server.clusterClientCAs
	c.mu.Lock()
	c.checked = time.Now().Add(-clusterClientCARefreshInterval)
	c.mu.Unlock()
	for i := 0; i < handshakes; i++ {
		f.accepts(t, f.own)
	}
	deadline := time.Now().Add(clusterClientCAListTimeout)
	for {
		c.mu.Lock()
		refreshing := c.refreshing
		c.mu.Unlock()
		if !refreshing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background refresh did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := f.src.loads() - before; got != 1 {
		t.Fatalf("%d handshakes on a stale cache loaded the CA bundles %d times, want 1 background load", handshakes, got)
	}
	if !f.accepts(t, rotated) {
		t.Fatal("the peer's rotated CA was not picked up by the background refresh")
	}
	if f.accepts(t, f.peer) {
		t.Fatal("the peer's retired CA is still trusted after the rotation was picked up")
	}
}

func TestParseClusterClientCAKey(t *testing.T) {
	for key, want := range map[string]uint64{"node-7": 7, clusterClientCAKey(42): 42, "node-0": 0, "node-": 0, "node-x": 0, "peer-1": 0} {
		got, ok := parseClusterClientCAKey(key)
		if got != want || ok != (want != 0) {
			t.Errorf("parseClusterClientCAKey(%q) = %d, %v; want %d", key, got, ok, want)
		}
	}
}

// The bundle a deploy installs holds this node's current CA and not the
// copy it published before a CA change, while that copy is still stored.
func TestNodeLinkTrustBundle_OwnCAIsTheCurrentOne(t *testing.T) {
	second := newFakeTrustedCA(t).bundlePEM
	replaced := newFakeTrustedCA(t).bundlePEM
	s, ca := nodeLinkTrustTestServer(t, config.ServerModeCluster, second)
	s.clusterClientCAs.source.(*fakeClusterClientCASource).set(func(f *fakeClusterClientCASource) {
		f.entries[clusterClientCAKey(1)] = replaced
	})

	got := mustNodeLinkTrustBundle(t, s)
	if n := certCount(t, got, replaced); n != 0 {
		t.Fatalf("this node's replaced CA appears %d times, want 0", n)
	}
	if n := certCount(t, got, ca.bundlePEM); n != 1 {
		t.Fatalf("this node's current CA appears %d times, want 1", n)
	}
	if n := certCount(t, got, second); n != 1 {
		t.Fatalf("second member's CA appears %d times, want 1", n)
	}
}

// Once UpdateCA returns, a peer deploy reads the adopted CA as the member's
// trust and never the one it replaced, while peer deploys run throughout.
func TestUpdateCA_PeerDeployReadsTheAdoptedCAOnReturn(t *testing.T) {
	store := &fakeClusterClientCASource{
		entries: map[string][]byte{},
		ids:     map[uint64]bool{1: true, 2: true},
		leader:  1,
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	memberCfg := &config.Config{}
	memberCfg.Server.Mode = config.ServerModeCluster
	memberCfg.Raft.NodeID = 1
	member := &Server{config: memberCfg, logger: log, caAdapter: newPendingCAServiceAdapter()}
	member.caWired.Store(true)
	member.clusterClientCAs.source = store

	peerCfg := &config.Config{}
	peerCfg.Server.Mode = config.ServerModeCluster
	peerCfg.Raft.NodeID = 2
	peer := &Server{xkmsCA: newFakeTrustedCA(t), config: peerCfg}
	peer.clusterClientCAs.source = store

	first := xkmsca.New(t, "member CA 0 "+t.Name())
	if err := member.UpdateCA(first); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	previous, err := first.CABundle()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := peer.NodeLinkTrustBundle(context.Background())
		if err == nil && certCount(t, got, previous) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the peer never read the member's first CA: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = peer.NodeLinkTrustBundle(context.Background())
			}
		}
	}()
	defer func() {
		close(stop)
		wg.Wait()
	}()

	for i := 1; i <= 5; i++ {
		next := xkmsca.New(t, fmt.Sprintf("member CA %d %s", i, t.Name()))
		if err := member.UpdateCA(next); err != nil {
			t.Fatalf("UpdateCA: %v", err)
		}
		nextPEM, err := next.CABundle()
		if err != nil {
			t.Fatal(err)
		}
		got, err := peer.NodeLinkTrustBundle(context.Background())
		if err != nil {
			t.Fatalf("peer NodeLinkTrustBundle after UpdateCA: %v", err)
		}
		if n := certCount(t, got, previous); n != 0 {
			t.Fatalf("rotation %d: the peer read the replaced CA %d times after UpdateCA returned", i, n)
		}
		if n := certCount(t, got, nextPEM); n != 1 {
			t.Fatalf("rotation %d: the peer read the adopted CA %d times after UpdateCA returned, want 1", i, n)
		}
		previous = nextPEM
	}
}
