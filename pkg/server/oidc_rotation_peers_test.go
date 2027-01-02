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

package server

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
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

	// rotationPeerShard is the raft shard that holds the key-value store.
	rotationPeerShard = 1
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
	Dedicated  bool  // dedicatedRotationTenant signs with its own key
	Sealed     bool  // the node runs as a secured cluster's nodes do: see bootSealedRotationNode
	Server     bool  // the node runs the whole server over the integration cluster's file: see bootServerRotationNode
	Listeners  []int // the ports of a whole server: REST, gRPC and MCP
	Gated      bool  // the node has joined the cluster and waits for a "boot" request before it opens a key store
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

	// Of the "ready" request: whether this node made version 1 of the
	// platform key, and the raft replica that leads the shard of the store.
	Created bool
	Leader  uint64

	// Of the "versions" request: the platform key's version record as this
	// node reads it, what this node's backend loads for each version the
	// record names, and a digest of each stored value this node reads.
	Record   string
	Versions []rotationPeerVersion
	Stored   map[string]string
}

// rotationPeerVersion is what one node's oidc-replicated backend answers for
// one version of the platform signing key.
type rotationPeerVersion struct {
	Number uint32
	KID    string
	Err    string
}

// rotationPeerNode is one node's signing key state inside its own process,
// built by the functions the server calls at start.
type rotationPeerNode struct {
	created  bool // no version of the platform key was stored when this node built its manager
	leader   func(context.Context) (uint64, error)
	kv       xkmssdk.StorageBackend
	tenants  *iam.TenantSigningKeyResolver
	provider *iam.OIDCProvider
}

// joinRaft sets cfg's raft membership to the one spec describes.
func (spec *rotationPeerSpec) joinRaft(cfg *config.Config) {
	cfg.Storage.DataDir = spec.DataDir
	cfg.Raft.NodeID = spec.NodeID
	cfg.Raft.DeploymentID = 4809
	cfg.Raft.RaftAddress = spec.Address
	cfg.Raft.JoinAddresses = spec.Peers
	cfg.Raft.MemberIdentities = spec.Identities
	cfg.Raft.TLSCAFile = spec.CAFile
	cfg.Raft.TLSCertFile = spec.CertFile
	cfg.Raft.TLSKeyFile = spec.KeyFile
}

// bootOpenRotationNode starts a node without a seal, over memory storage and
// an in-memory default key backend.
func bootOpenRotationNode(t *testing.T, spec *rotationPeerSpec, joined func()) *Server {
	t.Helper()
	s := newTestServer(t)
	s.config = clusterTestConfig()
	s.config.Storage.Backend = config.StorageBackendMemory
	spec.joinRaft(s.config)
	require.NoError(t, s.initClusteredQRDBNode())
	node := s.getQRDBNode()
	t.Cleanup(func() { _ = node.Close() })
	joined()
	s.qrdbClient = newNodeBackedShardedClient(node)

	keyVersions, err := s.keyVersionStore()
	require.NoError(t, err)
	initOIDCSigningDefaultWith(t, keyVersions)
	return s
}

// bootSealedRotationNode starts a node with seal.strategy auto, the software
// KMS backend, the secrets engine and a data directory on disk, in the order
// the server starts them. The node starts sealed and its own barrier is then
// initialized, as an operator does on each node, so the nodes share the
// passphrase and nothing else of their seals, key stores or directories.
func bootSealedRotationNode(t *testing.T, spec *rotationPeerSpec, joined func()) *Server {
	t.Helper()
	cfg := config.Default()
	cfg.Server.Mode = config.ServerModeCluster
	cfg.Server.Embedded = false
	cfg.Server.Host = "127.0.0.1"
	// The nodes share one host: no client listener is part of this test.
	cfg.Server.Unix.Socket = ""
	cfg.Server.REST.Enabled = false
	cfg.Server.GRPC.Enabled = false
	cfg.Server.MCP.Enabled = false
	cfg.Logging.Level = "warn"
	cfg.Storage.Backend = config.StorageBackendPebble
	cfg.Security.TLSEnabled = true
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "auto"
	cfg.KMS.Enabled = true
	cfg.KMS.Backend = config.BackendType("software")
	cfg.Secrets.Enabled = true
	spec.joinRaft(cfg)
	s, err := NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, s.initClusteredQRDBNode())
	node := s.getQRDBNode()
	t.Cleanup(func() { _ = node.Close() })
	require.True(t, node.IsSealed(), "the node starts sealed")
	require.NoError(t, s.initializeCA())

	ctx := context.Background()
	require.NoError(t, node.Services().Barrier.BarrierInitialize(ctx, []byte("rotation-cluster-passphrase")))
	require.NoError(t, node.Unseal(ctx, qrdbsdk.Credentials{}))
	require.False(t, node.IsSealed())
	joined()
	s.qrdbClient = newNodeBackedShardedClient(node)
	require.NoError(t, s.startKMS())
	require.NoError(t, s.startSecrets())
	return s
}

// rotationShardLeader asks node which replica leads the store's raft shard.
func rotationShardLeader(node *qrdbnode.Node) func(context.Context) (uint64, error) {
	return func(ctx context.Context) (uint64, error) {
		state, err := node.Client().Admin().GetShardState(ctx, rotationPeerShard)
		if err != nil {
			return 0, err
		}
		return state.LeaderID, nil
	}
}

// bootServerRotationNode starts the whole server over the configuration file
// of the integration cluster: sealed window, a cluster CA deferred to the
// unseal, IAM, shards and every engine. Only what names a host, a certificate
// or a directory of that cluster is replaced, and no client listener opens.
func bootServerRotationNode(t *testing.T, spec *rotationPeerSpec, joined func()) *rotationPeerNode {
	t.Helper()
	cfg, err := config.LoadFromFile(filepath.Join("..", "..", "test", "integration", "quicbaas.yaml"))
	require.NoError(t, err)
	spec.joinRaft(cfg)
	cfg.Logging.Level, cfg.Logging.Format = "info", "console"
	cfg.Server.Host = "127.0.0.1"
	// The sealed window needs one listener. A socket path has a short limit,
	// so it does not live under the data directory.
	sockets, err := os.MkdirTemp("/tmp", "rot")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(sockets)) })
	cfg.Server.Unix.Enabled, cfg.Server.Unix.Socket = true, filepath.Join(sockets, "s")
	cfg.Server.REST.Port = spec.Listeners[0]
	cfg.Server.GRPC.Port = spec.Listeners[1]
	cfg.Server.MCP.Port = spec.Listeners[2]
	cfg.Storage.WALDir = filepath.Join(spec.DataDir, "wal")
	cfg.TimeSeries.StoragePath = filepath.Join(spec.DataDir, "timeseries")
	cfg.Vector.StoragePath = filepath.Join(spec.DataDir, "vector")
	cfg.Backup.Enabled = false
	cfg.RAG.Enabled = false
	cfg.Security.TLSEnabled = true
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "auto"
	cfg.Auth.BootstrapAdminPIVCertPath = ""
	s, err := NewServer(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		// The nodes stop together, so the last one has no quorum to close with.
		if err := s.Shutdown(ctx); err != nil {
			t.Logf("shutdown: %v", err)
		}
	})

	// The operator initializes the barrier once the server waits in its
	// sealed window, and the server then completes its boot by itself.
	booted := make(chan struct{})
	operator := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-booted:
				operator <- errors.New("the server never opened its sealed window")
				return
			case <-ticker.C:
				if ref := s.barrierServicer.Load(); ref != nil {
					operator <- ref.servicer.BarrierInitialize(context.Background(), []byte("rotation-cluster-passphrase"))
					return
				}
			}
		}
	}()

	// The signing keys open with the IAM components: that is the gate.
	unsealed := &rotationPeerNode{}
	openIAM := initIAMComponentsFn
	t.Cleanup(func() { initIAMComponentsFn = openIAM })
	initIAMComponentsFn = func(s *Server) (service.IAMComponents, error) {
		joined()
		unsealed.kv = xkmssdk.NewQRDBStorageBackend(s.getQRDBNode().Client().KV())
		stored, err := unsealed.kv.List(systemCtx(), oidcSigningKeysPrefix)
		if err != nil {
			return nil, err
		}
		unsealed.created = len(stored) == 0
		return openIAM(s)
	}
	err = s.initialize()
	close(booted)
	require.NoError(t, err)
	require.NoError(t, <-operator)
	require.NotNil(t, unsealed.kv, "the server opened its IAM components")

	getter, err := s.platformOIDCProviderGetter(context.Background())
	require.NoError(t, err)
	unsealed.provider, err = getter.GetOIDCProvider(systemCtx())
	require.NoError(t, err)
	unsealed.leader = rotationShardLeader(s.getQRDBNode())
	return unsealed
}

// bootRotationPeerNode builds the node. It calls joined once the node is a
// member of the cluster and has not opened a key store yet.
func bootRotationPeerNode(t *testing.T, spec *rotationPeerSpec, joined func()) *rotationPeerNode {
	t.Helper()
	if spec.Server {
		return bootServerRotationNode(t, spec, joined)
	}
	boot := bootOpenRotationNode
	if spec.Sealed {
		boot = bootSealedRotationNode
	}
	s := boot(t, spec, joined)
	kv := xkmssdk.NewQRDBStorageBackend(s.getQRDBNode().Client().KV())
	// The version record appears with the first rotation, the key with version 1.
	stored, err := kv.List(systemCtx(), oidcSigningKeysPrefix)
	require.NoError(t, err)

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
		created:  len(stored) == 0,
		leader:   rotationShardLeader(s.getQRDBNode()),
		kv:       kv,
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

// signer loads one version of the platform key from this node's backend, and
// the key ID of its public key.
func (n *rotationPeerNode) signer(ctx context.Context, number uint32) (crypto.Signer, string, error) {
	signer, err := dbxkms.Signer(ctx, &xkmssdk.KeyAttributes{
		CN:            xkmssdk.KeyVersionName(iam.OIDCSigningKeyCN, number),
		StoreType:     xkmssdk.StoreSoftware,
		Backend:       oidcSigningBackendName,
		KeyType:       xkmssdk.KeyTypeSigning,
		KeyAlgorithm:  x509.ECDSA,
		Hash:          crypto.SHA256,
		ECCAttributes: &xkmssdk.ECCAttributes{Curve: elliptic.P256()},
	})
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(der)
	return signer, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// record reads the platform key's version record from the key-version store.
func (n *rotationPeerNode) record(ctx context.Context) (*xkmssdk.KeyVersionRecord, bool, error) {
	svc, err := xkmssdk.Get()
	if err != nil {
		return nil, false, err
	}
	rec, found, err := svc.KeyVersionStore().Load(ctx, "", oidcSigningBackendName, iam.OIDCSigningKeyCN)
	if err != nil {
		return nil, false, fmt.Errorf("version record: %w", err)
	}
	return rec, found, nil
}

// currentSigner returns the key the node signs for tenant with. A node that
// runs the whole server keeps its managers to itself, so its platform key is
// loaded as the version record names it.
func (n *rotationPeerNode) currentSigner(ctx context.Context, tenant string) (string, crypto.Signer, string, error) {
	if n.tenants == nil {
		rec, _, err := n.record(ctx)
		if err != nil {
			return "", nil, "", err
		}
		signer, kid, err := n.signer(ctx, max(rec.Current, 1))
		return kid, signer, iam.SigningAlgorithmES256, err
	}
	manager, err := n.tenants.ManagerFor(ctx, tenant)
	if err != nil {
		return "", nil, "", err
	}
	kid, signer, alg := manager.Current()
	return kid, signer, alg, nil
}

func (n *rotationPeerNode) do(ctx context.Context, req *rotationPeerRequest, reply *rotationPeerReply) error {
	switch req.Op {
	case "ready":
		var err error
		reply.Created = n.created
		reply.Leader, err = n.leader(ctx)
		return err
	case "kids":
		for _, key := range n.provider.GetJWKS().Keys {
			reply.KIDs = append(reply.KIDs, key.KeyID)
		}
		return nil
	case "rotate":
		_, err := dbxkms.RotateKey(ctx, oidcSigningBackendName+":::"+iam.OIDCSigningKeyCN)
		return err
	case "mint":
		kid, signer, alg, err := n.currentSigner(ctx, req.Tenant)
		if err != nil {
			return err
		}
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
	case "versions":
		return n.versions(ctx, reply)
	default:
		return fmt.Errorf("unknown request %q", req.Op)
	}
}

// versions reads the platform key's version record from the key-version store
// and loads each version it names from the oidc-replicated backend, the way
// the signing key manager does when it refreshes. A version that does not load
// is reported with its error.
func (n *rotationPeerNode) versions(ctx context.Context, reply *rotationPeerReply) error {
	rec, found, err := n.record(ctx)
	if err != nil {
		return err
	}
	record, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	reply.Record = fmt.Sprintf("found=%t %s", found, record)
	for number := uint32(1); number <= max(rec.Current, 1); number++ {
		version := rotationPeerVersion{Number: number}
		_, kid, loadErr := n.signer(ctx, number)
		if loadErr != nil {
			version.Err = loadErr.Error()
		}
		version.KID = kid
		reply.Versions = append(reply.Versions, version)
	}
	reply.Stored = make(map[string]string)
	for _, prefix := range []string{oidcSigningVersionsPrefix, oidcSigningKeysPrefix} {
		names, err := n.kv.List(ctx, prefix)
		if err != nil {
			return err
		}
		for _, name := range names {
			value, err := n.kv.Get(ctx, name)
			if err != nil {
				reply.Stored[name] = "error: " + err.Error()
				continue
			}
			sum := sha256.Sum256(value)
			reply.Stored[name] = hex.EncodeToString(sum[:8])
		}
	}
	return nil
}

// runRotationPeer is the life of one node process: it boots the node, answers
// each request on its own goroutine, and ends when the test closes its input.
func runRotationPeer(t *testing.T, raw string) {
	var spec rotationPeerSpec
	require.NoError(t, json.Unmarshal([]byte(raw), &spec))
	out := os.NewFile(3, "replies")
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	replies := json.NewEncoder(out)
	requests := json.NewDecoder(os.Stdin)
	node := bootRotationPeerNode(t, &spec, func() {
		if !spec.Gated {
			return
		}
		req := new(rotationPeerRequest)
		require.NoError(t, requests.Decode(req))
		require.Equal(t, "boot", req.Op)
		require.NoError(t, replies.Encode(&rotationPeerReply{ID: req.ID}))
	})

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
	id    uint64 // its raft replica
	proc  *os.Process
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
	const perNode = 4 // raft, then spec.Listeners
	reserved := netport.MustReserve(t, rotationPeerNodes*perNode)

	c := &rotationCluster{entry: entry}
	var peers, identities []string
	for i := range rotationPeerNodes {
		ports := reserved[i*perNode : (i+1)*perNode]
		id := uint64(i) + 1
		certPEM, keyPEM := ca.issueRaftMember(t, id)
		base := filepath.Join(dir, fmt.Sprintf("node%d", id))
		require.NoError(t, os.Mkdir(base, 0o700))
		spec := &rotationPeerSpec{
			NodeID:    id,
			Address:   netport.LoopbackAddr(ports[0]),
			Listeners: ports[1:],
			DataDir:   filepath.Join(base, "data"),
			CAFile:    caFile,
			CertFile:  filepath.Join(base, "raft.pem"),
			KeyFile:   filepath.Join(base, "raft.key"),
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

// startFirst starts every node and lets the node at index first build its
// signing key manager before another one opens its key store. It requires that
// this node, and no other, made version 1 of the key.
func (c *rotationCluster) startFirst(t *testing.T, first int) []*rotationPeer {
	t.Helper()
	nodes := make([]*rotationPeer, len(c.specs))
	for i, spec := range c.specs {
		spec.Gated = true
		nodes[i] = c.launch(t, spec)
	}
	boot := func(peers ...*rotationPeer) {
		for _, peer := range peers {
			_, err := peer.call(&rotationPeerRequest{Op: "boot"}, rotationPeerBoot)
			require.NoError(t, err)
		}
		for _, peer := range peers {
			ready, err := peer.call(&rotationPeerRequest{Op: "ready"}, rotationPeerBoot)
			require.NoError(t, err)
			require.Equal(t, peer == nodes[first], ready.Created, "%s: made version 1 of the key", peer.name)
		}
	}
	boot(nodes[first])
	boot(slices.Delete(slices.Clone(nodes), first, first+1)...)
	return nodes
}

// requireLeader makes one of wanted lead the store's raft shard: it suspends
// the process of any other leader until the rest of the nodes elect a new one.
func requireLeader(t *testing.T, nodes []*rotationPeer, wanted ...*rotationPeer) {
	t.Helper()
	deadline := time.Now().Add(rotationPeerBoot)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	// leader is the one every node of peers names, or nil.
	leader := func(peers ...*rotationPeer) *rotationPeer {
		var id uint64
		for i, peer := range peers {
			ready, err := peer.call(&rotationPeerRequest{Op: "ready"}, 10*time.Second)
			require.NoError(t, err)
			if i > 0 && ready.Leader != id {
				return nil
			}
			id = ready.Leader
		}
		for _, node := range nodes {
			if node.id == id {
				return node
			}
		}
		return nil
	}
	for {
		require.True(t, time.Now().Before(deadline), "no wanted node leads the shard")
		current := leader(nodes...)
		if current == nil {
			<-ticker.C
			continue
		}
		if slices.Contains(wanted, current) {
			return
		}
		require.NoError(t, current.proc.Signal(syscall.SIGSTOP))
		others := slices.DeleteFunc(slices.Clone(nodes), func(n *rotationPeer) bool { return n == current })
		for time.Now().Before(deadline) {
			if next := leader(others...); next != nil && next != current {
				break
			}
			<-ticker.C
		}
		require.NoError(t, current.proc.Signal(syscall.SIGCONT))
	}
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
		id:      spec.NodeID,
		proc:    cmd.Process,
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

// requireSameVersions requires that every node reads the same version record
// and loads every version of the key from its own backend, and that the key of
// the last version is current. Within rotationPeerBound every node must also
// read the same bytes for every stored value: a key's metadata is written
// after the key, so a follower may hold the one before the other.
func requireSameVersions(t *testing.T, current string, nodes ...*rotationPeer) {
	t.Helper()
	deadline := time.Now().Add(rotationPeerBound)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		answers := make([]*rotationPeerReply, len(nodes))
		sameStored := true
		for i, node := range nodes {
			got, err := node.call(&rotationPeerRequest{Op: "versions"}, 10*time.Second)
			require.NoError(t, err)
			require.NotEmpty(t, got.Versions)
			for _, version := range got.Versions {
				require.Empty(t, version.Err, "%s does not load version %d", node.name, version.Number)
			}
			require.Equal(t, current, got.Versions[len(got.Versions)-1].KID, "%s: the current version", node.name)
			answers[i] = got
			require.Equal(t, answers[0].Record, got.Record, "%s: the version record", node.name)
			require.Equal(t, answers[0].Versions, got.Versions, "%s: the versions its backend loads", node.name)
			sameStored = sameStored && maps.Equal(answers[0].Stored, got.Stored)
		}
		if sameStored || time.Now().After(deadline) {
			for i, node := range nodes {
				t.Logf("%s: record %s\n\tversions %+v\n\tstored %v",
					node.name, answers[i].Record, answers[i].Versions, answers[i].Stored)
				require.Equal(t, answers[0].Stored, answers[i].Stored, "%s: the stored values it reads", node.name)
			}
			return
		}
		<-ticker.C
	}
}

// TestOIDCRotation_EverySealedPeerTakesTheRotatedKey is the rotation in a
// cluster whose nodes each have a seal, a software key backend and a data
// directory of their own. Besides the published set it asks each node's
// key-version store and backend for every version, so a node that cannot open
// what another one wrote is named with its error.
func TestOIDCRotation_EverySealedPeerTakesTheRotatedKey(t *testing.T) {
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	cluster := newRotationCluster(t, t.Name())
	for _, spec := range cluster.specs {
		spec.Sealed = true
	}
	nodes := cluster.start(t, 0, 1, 2)
	before, err := nodes[0].call(&rotationPeerRequest{Op: "mint"}, 10*time.Second)
	require.NoError(t, err)
	requirePeersTake(t, before, nodes[1:]...)
	requireSameVersions(t, before.KID, nodes...)

	// Each node rotates once, so each takes a key it did not write.
	for i, node := range nodes {
		peers := slices.Delete(slices.Clone(nodes), i, i+1)
		tok := rotateOn(t, node, &rotationPeerRequest{})
		requirePeersTake(t, tok, peers...)
		requireSameVersions(t, tok.KID, nodes...)
	}
}

// TestOIDCRotation_EveryBootOrder lets each node in turn make version 1 of the
// key and always rotates on node 1, with the raft leader on the node that made
// version 1 and on another one. Which node was first decides neither whether
// the others take the rotated key nor what they read.
func TestOIDCRotation_EveryBootOrder(t *testing.T) {
	rotateInEveryBootOrder(t, func(spec *rotationPeerSpec) { spec.Sealed = true })
}

// TestOIDCRotation_EveryBootOrderOfWholeServers is the same table over whole
// servers, each started from the configuration file of the integration cluster.
func TestOIDCRotation_EveryBootOrderOfWholeServers(t *testing.T) {
	rotateInEveryBootOrder(t, func(spec *rotationPeerSpec) { spec.Server = true })
}

func rotateInEveryBootOrder(t *testing.T, setup func(*rotationPeerSpec)) {
	t.Helper()
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	entry := t.Name()
	for first := range rotationPeerNodes {
		for _, leads := range []bool{true, false} {
			t.Run(fmt.Sprintf("node %d first, leads %t", first+1, leads), func(t *testing.T) {
				cluster := newRotationCluster(t, entry)
				for _, spec := range cluster.specs {
					setup(spec)
				}
				nodes := cluster.startFirst(t, first)
				before, err := nodes[first].call(&rotationPeerRequest{Op: "mint"}, 10*time.Second)
				require.NoError(t, err)
				requirePeersTake(t, before, nodes...)

				leaders := []*rotationPeer{nodes[first]}
				if !leads {
					leaders = slices.Delete(slices.Clone(nodes), first, first+1)
				}
				requireLeader(t, nodes, leaders...)

				// The second rotation finds peers that took the first one.
				for range 2 {
					tok := rotateOn(t, nodes[0], &rotationPeerRequest{})
					requirePeersTake(t, tok, nodes[1:]...)
					requireSameVersions(t, tok.KID, nodes...)
				}
			})
		}
	}
}

// TestOIDCRotation_SealedPeerStartedAfterTheRotation unseals one node only
// after the key was rotated, and requires it to load both versions from its
// own backend and to take the next rotation too.
func TestOIDCRotation_SealedPeerStartedAfterTheRotation(t *testing.T) {
	if raw := os.Getenv(rotationPeerEnv); raw != "" {
		runRotationPeer(t, raw)
		return
	}
	cluster := newRotationCluster(t, t.Name())
	for _, spec := range cluster.specs {
		spec.Sealed = true
	}
	nodes := cluster.start(t, 0, 1)
	tok := rotateOn(t, nodes[0], &rotationPeerRequest{})
	requirePeersTake(t, tok, nodes[1])

	nodes = append(nodes, cluster.start(t, 2)...)
	requirePeersTake(t, tok, nodes[2])
	requireSameVersions(t, tok.KID, nodes...)
	tok = rotateOn(t, nodes[0], &rotationPeerRequest{})
	requirePeersTake(t, tok, nodes[1:]...)
	requireSameVersions(t, tok.KID, nodes...)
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
