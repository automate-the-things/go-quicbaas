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

package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/netport"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

const (
	// rotationPeerEnv carries a node process's rotationPeerSpec. The test
	// binary runs itself once per node: the xkms service is global to a
	// process, so only separate processes hold separate backend instances,
	// key-version routers and managers.
	rotationPeerEnv = "QUICBAAS_TEST_OIDC_ROTATION_PEER"

	// rotationPeerBound is how long a peer may take to publish a rotated key.
	rotationPeerBound = 3 * time.Second

	// rotationPeerBoot bounds a node's start, including the leader election.
	rotationPeerBoot = 90 * time.Second

	rotationPeerNodes = 3
)

// rotationPeerSpec is what one node process needs to join the cluster.
type rotationPeerSpec struct {
	NodeID     uint64
	Address    string
	Peers      []string
	Identities []string
	DataDir    string
	CAFile     string
	CertFile   string
	KeyFile    string
	Dedicated  bool // dedicatedRotationTenant signs with its own key
}

// rotationPeerRequest is one line a test sends to a node process.
type rotationPeerRequest struct {
	ID       int
	Op       string
	Tenant   string // empty: the system tenant
	Canceled bool   // the caller's context has ended
	Token    string
	KID      string
}

// rotationPeerReply is the node's answer to the request with the same ID.
type rotationPeerReply struct {
	ID    int
	KIDs  []string
	KID   string
	Token string
	Err   string
}

// rotationPeerNode is one node's signing key state inside its own process,
// built by the functions the server calls at start.
type rotationPeerNode struct {
	kv       xkmssdk.StorageBackend
	tenants  *iam.TenantSigningKeyResolver
	provider *iam.OIDCProvider
}

func bootRotationPeerNode(t *testing.T, spec *rotationPeerSpec) *rotationPeerNode {
	t.Helper()
	s := newTestServer(t)
	s.config = clusterTestConfig()
	s.config.Storage.Backend = config.StorageBackendMemory
	s.config.Storage.DataDir = spec.DataDir
	s.config.Raft.NodeID = spec.NodeID
	s.config.Raft.DeploymentID = 4809
	s.config.Raft.RaftAddress = spec.Address
	s.config.Raft.JoinAddresses = spec.Peers
	s.config.Raft.MemberIdentities = spec.Identities
	s.config.Raft.TLSCAFile = spec.CAFile
	s.config.Raft.TLSCertFile = spec.CertFile
	s.config.Raft.TLSKeyFile = spec.KeyFile
	require.NoError(t, s.initClusteredQRDBNode())
	node := s.getQRDBNode()
	t.Cleanup(func() { _ = node.Close() })
	s.qrdbClient = newNodeBackedShardedClient(node)

	keyVersions, err := s.keyVersionStore()
	require.NoError(t, err)
	initOIDCSigningDefaultWith(t, keyVersions)

	storeType, err := s.oidcSigningStoreType()
	require.NoError(t, err)
	require.Equal(t, oidcSigningBackendName, storeType)
	manager, err := newOIDCSigningKeyManager(storeType)
	require.NoError(t, err)
	settings := dedicatedOIDCSettings{}
	if spec.Dedicated {
		settings[dedicatedRotationTenant] = true
	}
	tenants, err := iam.NewTenantSigningKeyResolver(manager, settings)
	require.NoError(t, err)
	dbxkms.RegisterRotationDelegate(oidcSigningBackendName, oidcRotationDelegate(manager, tenants))
	provider, err := iam.NewOIDCProvider(&iam.OIDCConfig{
		Issuer:            "https://rotation.test",
		SigningAlgorithm:  iam.SigningAlgorithmES256,
		SigningKeyManager: manager,
		TenantSigningKeys: tenants,
	}, iam.OIDCDependencies{
		IdentityStore: &iam.IdentityStore{},
		AppStorage:    struct{ iam.AppStorage }{},
		TokenStorage:  struct{ iam.TokenStorage }{},
	})
	require.NoError(t, err)
	return &rotationPeerNode{
		kv:       xkmssdk.NewQRDBStorageBackend(node.Client().KV()),
		tenants:  tenants,
		provider: provider,
	}
}

// serve answers one request.
func (n *rotationPeerNode) serve(req *rotationPeerRequest) *rotationPeerReply {
	reply := &rotationPeerReply{ID: req.ID}
	ctx, cancel := context.WithCancel(systemCtx())
	defer cancel()
	if req.Tenant != "" {
		ctx = tenantctx.WithTenant(ctx, req.Tenant)
	}
	if req.Canceled {
		cancel()
	}
	if err := n.do(ctx, req, reply); err != nil {
		reply.Err = err.Error()
	}
	return reply
}

func (n *rotationPeerNode) do(ctx context.Context, req *rotationPeerRequest, reply *rotationPeerReply) error {
	switch req.Op {
	case "ready":
		return nil
	case "kids":
		for _, key := range n.provider.GetJWKS().Keys {
			reply.KIDs = append(reply.KIDs, key.KeyID)
		}
		return nil
	case "rotate":
		_, err := dbxkms.RotateKey(ctx, oidcSigningBackendName+":::"+iam.OIDCSigningKeyCN)
		return err
	case "mint":
		manager, err := n.tenants.ManagerFor(ctx, req.Tenant)
		if err != nil {
			return err
		}
		kid, signer, alg := manager.Current()
		reply.KID = kid
		reply.Token, err = dbxkms.JWTSignWithSignerKID(signer, dbxkms.JWTClaims{
			"sub": "rotation-peer",
			"exp": time.Now().Add(time.Hour).Unix(),
		}, alg, kid)
		return err
	case "verify":
		pub, err := n.provider.PublicKeyForKID(ctx, req.KID)
		if err != nil {
			return err
		}
		_, err = dbxkms.JWTVerifyWithKeyAndClaims(req.Token, pub, iam.SigningAlgorithmES256)
		return err
	case "stored":
		// What this node's own replica of the store holds, by name.
		for _, prefix := range []string{oidcSigningVersionsPrefix, oidcSigningKeysPrefix} {
			names, err := n.kv.List(ctx, prefix)
			if err != nil {
				return err
			}
			reply.KIDs = append(reply.KIDs, names...)
		}
		return nil
	default:
		return fmt.Errorf("unknown request %q", req.Op)
	}
}

// runRotationPeer is the life of one node process: it boots the node, answers
// each request on its own goroutine, and ends when the test closes its input.
func runRotationPeer(t *testing.T, raw string) {
	var spec rotationPeerSpec
	require.NoError(t, json.Unmarshal([]byte(raw), &spec))
	out := os.NewFile(3, "replies")
	node := bootRotationPeerNode(t, &spec)

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	replies := json.NewEncoder(out)
	requests := json.NewDecoder(os.Stdin)
	for {
		req := new(rotationPeerRequest)
		if err := requests.Decode(req); err != nil {
			require.ErrorIs(t, err, io.EOF)
			break
		}
		wg.Go(func() {
			reply := node.serve(req)
			mu.Lock()
			defer mu.Unlock()
			if err := replies.Encode(reply); err != nil {
				t.Errorf("reply to %s: %v", req.Op, err)
			}
		})
	}
	wg.Wait()
}

// rotationPeer is the test's handle on one node process.
type rotationPeer struct {
	name  string
	stdin io.WriteCloser
	log   string // the path of the process's output

	mu      sync.Mutex
	nextID  int
	waiting map[int]chan *rotationPeerReply
	ended   chan struct{} // closed when the process answers no more
}

// call sends req and waits at most bound for its reply.
func (p *rotationPeer) call(req *rotationPeerRequest, bound time.Duration) (*rotationPeerReply, error) {
	answer := make(chan *rotationPeerReply, 1)
	p.mu.Lock()
	p.nextID++
	req.ID = p.nextID
	p.waiting[req.ID] = answer
	err := json.NewEncoder(p.stdin).Encode(req)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case reply := <-answer:
		if reply.Err != "" {
			return reply, errors.New(p.name + ": " + req.Op + ": " + reply.Err)
		}
		return reply, nil
	case <-p.ended:
		return nil, errors.New(p.name + ": the process ended before it answered " + req.Op)
	case <-timer.C:
		return nil, errors.New(p.name + ": no answer to " + req.Op + " within " + bound.String())
	}
}

// receive hands each reply to the call that waits for it.
func (p *rotationPeer) receive(r io.Reader) {
	defer close(p.ended)
	replies := json.NewDecoder(r)
	for {
		reply := new(rotationPeerReply)
		if err := replies.Decode(reply); err != nil {
			return
		}
		p.mu.Lock()
		answer := p.waiting[reply.ID]
		delete(p.waiting, reply.ID)
		p.mu.Unlock()
		if answer != nil {
			answer <- reply
		}
	}
}

// rotationCluster is a raft cluster of node processes over one replicated
// store.
type rotationCluster struct {
	specs []*rotationPeerSpec
	entry string // the test a node process runs
}

func newRotationCluster(t *testing.T, entry string) *rotationCluster {
	t.Helper()
	dir := t.TempDir()
	ca := newTestAnchorCA(t, "rotation-raft-ca")
	caFile := ca.writePEM(t)
	ports := netport.MustReserve(t, rotationPeerNodes)

	c := &rotationCluster{entry: entry}
	var peers, identities []string
	for i, port := range ports {
		id := uint64(i) + 1
		certPEM, keyPEM := ca.issueRaftMember(t, id)
		base := filepath.Join(dir, fmt.Sprintf("node%d", id))
		require.NoError(t, os.Mkdir(base, 0o700))
		spec := &rotationPeerSpec{
			NodeID:   id,
			Address:  netport.LoopbackAddr(port),
			DataDir:  filepath.Join(base, "data"),
			CAFile:   caFile,
			CertFile: filepath.Join(base, "raft.pem"),
			KeyFile:  filepath.Join(base, "raft.key"),
		}
		require.NoError(t, os.WriteFile(spec.CertFile, certPEM, 0o600))
		require.NoError(t, os.WriteFile(spec.KeyFile, keyPEM, 0o600))
		identity, err := qrdbnode.MemberIdentityFromPEM(certPEM)
		require.NoError(t, err)
		peers = append(peers, fmt.Sprintf("%d=%s", id, spec.Address))
		identities = append(identities, fmt.Sprintf("%d=%s", id, identity))
		c.specs = append(c.specs, spec)
	}
	for i, spec := range c.specs {
		spec.Peers = peers
		spec.Identities = slices.Delete(slices.Clone(identities), i, i+1)
	}
	return c
}

// issueRaftMember issues the raft transport certificate of node id.
func (ca *testAnchorCA) issueRaftMember(t *testing.T, id uint64) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: new(big.Int).SetUint64(100 + id),
		Subject:      pkix.Name{CommonName: fmt.Sprintf("node%d", id)},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

// start runs the processes of the given node indexes and waits until each has
// built its signing key manager.
func (c *rotationCluster) start(t *testing.T, indexes ...int) []*rotationPeer {
	t.Helper()
	peers := make([]*rotationPeer, len(indexes))
	for i, index := range indexes {
		peers[i] = c.launch(t, c.specs[index])
	}
	for _, peer := range peers {
		_, err := peer.call(&rotationPeerRequest{Op: "ready"}, rotationPeerBoot)
		require.NoError(t, err)
	}
	return peers
}

func (c *rotationCluster) launch(t *testing.T, spec *rotationPeerSpec) *rotationPeer {
	t.Helper()
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	logPath := filepath.Join(filepath.Dir(spec.DataDir), "output.log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	repliesR, repliesW, err := os.Pipe()
	require.NoError(t, err)

	cmd := exec.Command(os.Args[0], "-test.run=^"+c.entry+"$", "-test.timeout=5m")
	cmd.Env = append(os.Environ(), rotationPeerEnv+"="+string(raw), "QRDB_NOSYNC_WRITES=1")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.ExtraFiles = []*os.File{repliesW}
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	require.NoError(t, repliesW.Close())

	peer := &rotationPeer{
		name:    fmt.Sprintf("node %d", spec.NodeID),
		stdin:   stdin,
		log:     logPath,
		waiting: make(map[int]chan *rotationPeerReply),
		ended:   make(chan struct{}),
	}
	go peer.receive(repliesR)
	t.Cleanup(func() {
		_ = stdin.Close()
		kill := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
		waitErr := cmd.Wait()
		kill.Stop()
		<-peer.ended
		_ = repliesR.Close()
		_ = logFile.Close()
		if waitErr != nil {
			t.Errorf("%s: process: %v", peer.name, waitErr)
		}
		if t.Failed() {
			t.Logf("%s warnings:\n%s", peer.name, peer.warnings())
		}
	})
	return peer
}

// warnings returns the last warning and error lines the process printed, and
// its last lines of any kind.
func (p *rotationPeer) warnings() string {
	raw, err := os.ReadFile(p.log)
	if err != nil {
		return err.Error()
	}
	var all, warned []string
	for line := range bytes.Lines(raw) {
		text := string(line)
		all = append(all, text)
		if strings.Contains(text, "WARN") || strings.Contains(text, "ERROR") {
			warned = append(warned, text)
		}
	}
	return strings.Join(warned[max(0, len(warned)-20):], "") +
		"last output:\n" + strings.Join(all[max(0, len(all)-20):], "")
}

// rotateOn rotates the platform key (or tenant's dedicated key) on node and
// returns a token the node signs with the new key.
func rotateOn(t *testing.T, node *rotationPeer, req *rotationPeerRequest) *rotationPeerReply {
	t.Helper()
	before, err := node.call(&rotationPeerRequest{Op: "mint", Tenant: req.Tenant}, 10*time.Second)
	require.NoError(t, err)
	req.Op = "rotate"
	_, err = node.call(req, time.Minute)
	require.NoError(t, err)
	after, err := node.call(&rotationPeerRequest{Op: "mint", Tenant: req.Tenant}, 10*time.Second)
	require.NoError(t, err)
	require.NotEqual(t, before.KID, after.KID, "the rotation made no new key")
	return after
}

// requirePeersTake requires that within rotationPeerBound each peer publishes
// the key that signed tok, and that tok then verifies on it.
func requirePeersTake(t *testing.T, tok *rotationPeerReply, peers ...*rotationPeer) {
	t.Helper()
	deadline := time.Now().Add(rotationPeerBound)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for _, peer := range peers {
		for {
			published, err := peer.call(&rotationPeerRequest{Op: "kids"}, rotationPeerBoot)
			require.NoError(t, err)
			if slices.Contains(published.KIDs, tok.KID) {
				break
			}
			if time.Now().After(deadline) {
				stored, storedErr := peer.call(&rotationPeerRequest{Op: "stored"}, 10*time.Second)
				t.Fatalf("%s does not publish the rotated key %s after %s: it publishes %v; its store holds %+v (%v)",
					peer.name, tok.KID, rotationPeerBound, published.KIDs, stored, storedErr)
			}
			<-ticker.C
		}
		_, err := peer.call(&rotationPeerRequest{Op: "verify", KID: tok.KID, Token: tok.Token}, 10*time.Second)
		require.NoError(t, err)
	}
}

// TestOIDCRotation_EveryPeerTakesTheRotatedKey rotates a signing key on one
// node of a three-node raft cluster, each node a process of its own, and
// requires every other node to publish the new key and to accept a token it
// signed.
func TestOIDCRotation_EveryPeerTakesTheRotatedKey(t *testing.T) {
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	nodes := newRotationCluster(t, t.Name()).start(t, 0, 1, 2)
	first, peers := nodes[0], nodes[1:]

	t.Run("one rotation", func(t *testing.T) {
		requirePeersTake(t, rotateOn(t, first, &rotationPeerRequest{}), peers...)
	})

	t.Run("a token arrives before any routine refresh", func(t *testing.T) {
		tok := rotateOn(t, first, &rotationPeerRequest{})
		for _, peer := range peers {
			_, err := peer.call(&rotationPeerRequest{Op: "verify", KID: tok.KID, Token: tok.Token}, 10*time.Second)
			require.NoError(t, err)
		}
		requirePeersTake(t, tok, peers...)
	})

	t.Run("the peers refresh during the rotation", func(t *testing.T) {
		stop := make(chan struct{})
		var wg sync.WaitGroup
		defer wg.Wait()
		defer close(stop)
		for _, peer := range peers {
			for range 4 {
				wg.Go(func() {
					for {
						select {
						case <-stop:
							return
						default:
						}
						if _, err := peer.call(&rotationPeerRequest{Op: "kids"}, rotationPeerBoot); err != nil {
							t.Errorf("refresh during a rotation: %v", err)
							return
						}
						// An unknown kid starts the other refresh path.
						if _, err := peer.call(&rotationPeerRequest{Op: "verify", KID: "unknown"}, rotationPeerBoot); err == nil {
							t.Errorf("%s holds a key for an unknown kid", peer.name)
							return
						}
					}
				})
			}
		}
		tok := rotateOn(t, first, &rotationPeerRequest{})
		requirePeersTake(t, tok, peers...)
	})

	t.Run("the callers' contexts have ended", func(t *testing.T) {
		tok := rotateOn(t, first, &rotationPeerRequest{Canceled: true})
		for _, peer := range peers {
			// The answer to a caller that left does not matter; that its
			// lookup leaves the next caller's refresh working does.
			_, _ = peer.call(&rotationPeerRequest{Op: "verify", KID: tok.KID, Token: tok.Token, Canceled: true}, 10*time.Second)
		}
		requirePeersTake(t, tok, peers...)
	})

	t.Run("the callers are bound to a tenant", func(t *testing.T) {
		tok := rotateOn(t, first, &rotationPeerRequest{})
		for _, peer := range peers {
			_, err := peer.call(&rotationPeerRequest{
				Op: "verify", KID: tok.KID, Token: tok.Token, Tenant: "tenant-plain",
			}, 10*time.Second)
			require.NoError(t, err)
		}
		requirePeersTake(t, tok, peers...)
	})

	t.Run("two rotations in a row", func(t *testing.T) {
		rotateOn(t, first, &rotationPeerRequest{})
		requirePeersTake(t, rotateOn(t, first, &rotationPeerRequest{}), peers...)
	})
}

// TestOIDCRotation_EveryPeerTakesATenantsRotatedKey is the rotation of a
// dedicated tenant's own key, by a caller bound to that tenant.
func TestOIDCRotation_EveryPeerTakesATenantsRotatedKey(t *testing.T) {
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	cluster := newRotationCluster(t, t.Name())
	for _, spec := range cluster.specs {
		spec.Dedicated = true
	}
	nodes := cluster.start(t, 0, 1, 2)
	tok := rotateOn(t, nodes[0], &rotationPeerRequest{Tenant: dedicatedRotationTenant})
	requirePeersTake(t, tok, nodes[1:]...)
}

// TestOIDCRotation_PeerStartedAfterTheRotation rotates while one node of the
// cluster is down and requires it to start with the rotated key, and to take
// the next rotation too.
func TestOIDCRotation_PeerStartedAfterTheRotation(t *testing.T) {
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	cluster := newRotationCluster(t, t.Name())
	running := cluster.start(t, 0, 1)
	tok := rotateOn(t, running[0], &rotationPeerRequest{})
	requirePeersTake(t, tok, running[1])

	late := cluster.start(t, 2)
	requirePeersTake(t, tok, late...)
	requirePeersTake(t, rotateOn(t, running[0], &rotationPeerRequest{}), running[1], late[0])
}
