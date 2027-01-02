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

//go:build !integration

package server

import (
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
	"maps"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	qrdbcluster "github.com/jeremyhahn/go-qrdb/pkg/cluster"
	"github.com/jeremyhahn/go-qrdb/pkg/cluster/featuregate"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

const (
	// memberProcEnv holds the memberProcSpec of a node process. The test binary
	// is that node when it is set.
	memberProcEnv = "QUICBAAS_TEST_MEMBER_PROC"

	memberProcBootLimit   = 90 * time.Second
	memberProcAnswerLimit = 30 * time.Second
	memberProcCallLimit   = 20 * time.Second
	memberProcWaitLimit   = 60 * time.Second
	memberProcPoll        = 100 * time.Millisecond
)

// memberProcSpec is what one node process needs to start.
type memberProcSpec struct {
	NodeID     uint64
	Address    string
	Members    []string // every member, as id=host:port
	Identities []string // the other members, as id=identity
	Dir        string
}

// memberProcRequest is one line on a node process's standard input.
type memberProcRequest struct {
	Op       string // status, register, add or remove
	ShardID  uint64
	NodeID   uint64
	Address  string
	Identity string
}

// memberProcShard is one shard as a node reports it.
type memberProcShard struct {
	Leader  uint64
	Members []uint64
}

// memberProcAnswer is one line of a node process's answers. The first says the
// node has started.
type memberProcAnswer struct {
	Shards    map[uint64]memberProcShard
	Addresses map[uint64]string
	Retry     bool // refused for now: not the leader, or the registration is not seen yet
	Err       string
}

// TestClusterMembershipChange_RealNodes removes a node from one shard of a
// cluster of three node processes and then adds a node to it, through the
// cluster service. The change must be committed: every remaining member reports
// it, for that shard alone.
func TestClusterMembershipChange_RealNodes(t *testing.T) {
	if spec := os.Getenv(memberProcEnv); spec != "" {
		runMemberProc(t, spec)
		return
	}

	nodes, newIdentity := startMemberProcs(t)
	all := []uint64{1, 2, 3}
	before := waitForMembers(t, nodes, all, "every shard to have the members 1, 2 and 3 and a leader",
		func(a memberProcAnswer) bool {
			for _, shard := range a.Shards {
				if shard.Leader == 0 || !slices.Equal(shard.Members, all) {
					return false
				}
			}
			return len(a.Shards) > 0
		})

	// A node starts with the platform shard alone. The comparisons below are of
	// every shard a node reports, so a change to any other shard fails them.
	const changed = qbshards.PlatformShardID
	require.Contains(t, before, uint64(changed))
	remaining := []uint64{1, 2}
	want := maps.Clone(before)

	changeMembers(t, nodes, memberProcRequest{Op: "remove", ShardID: changed, NodeID: 3})
	want[changed] = remaining
	waitForMembers(t, nodes, remaining, fmt.Sprintf("shard %d alone to be without node 3", changed),
		func(a memberProcAnswer) bool { return maps.EqualFunc(membersByShard(a), want, slices.Equal) })

	// Node 4 takes node 3's place at its address. It has a number and a key of
	// its own: the shard never takes back a number or an identity it has
	// removed. A node that joins registers itself first, with the features its
	// binary has; the library adds no node without that.
	address := nodes[3].spec.Address
	changeMembers(t, nodes, memberProcRequest{Op: "register", ShardID: changed, NodeID: 4, Address: address})
	changeMembers(t, nodes, memberProcRequest{Op: "add", ShardID: changed, NodeID: 4, Address: address, Identity: newIdentity})
	want[changed] = []uint64{1, 2, 4}
	waitForMembers(t, nodes, remaining, fmt.Sprintf("shard %d alone to have node 4 at node 3's address", changed),
		func(a memberProcAnswer) bool {
			return maps.EqualFunc(membersByShard(a), want, slices.Equal) && a.Addresses[4] == address
		})
}

// membersByShard returns the members of each shard of a.
func membersByShard(a memberProcAnswer) map[uint64][]uint64 {
	members := make(map[uint64][]uint64, len(a.Shards))
	for id, shard := range a.Shards {
		members[id] = shard.Members
	}
	return members
}

// waitForMembers asks each of the nodes ids for its status until all of them
// satisfy done and name the same members, and returns those members by shard.
func waitForMembers(t *testing.T, nodes map[uint64]*memberProc, ids []uint64, what string, done func(memberProcAnswer) bool) map[uint64][]uint64 {
	t.Helper()
	deadline := time.Now().Add(memberProcWaitLimit)
	for {
		answers := make(map[uint64]memberProcAnswer, len(ids))
		ok := true
		for _, id := range ids {
			a := nodes[id].ask(t, memberProcRequest{Op: "status"})
			answers[id] = a
			ok = ok && a.Err == "" && done(a) &&
				maps.EqualFunc(membersByShard(a), membersByShard(answers[ids[0]]), slices.Equal)
		}
		if ok {
			return membersByShard(answers[ids[0]])
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s; the nodes report %+v", memberProcWaitLimit, what, answers)
		}
		time.Sleep(memberProcPoll)
	}
}

// changeMembers sends req to the leader of its shard. It asks again only when
// the node it asked is not the leader, or has not yet seen the registration of
// the node to add; any other refusal fails the test.
func changeMembers(t *testing.T, nodes map[uint64]*memberProc, req memberProcRequest) {
	t.Helper()
	deadline := time.Now().Add(memberProcWaitLimit)
	var last memberProcAnswer
	for time.Now().Before(deadline) {
		leader := nodes[1].ask(t, memberProcRequest{Op: "status"}).Shards[req.ShardID].Leader
		if node, ok := nodes[leader]; ok {
			last = node.ask(t, req)
			if last.Err == "" {
				return
			}
			require.True(t, last.Retry, "node %d refused %+v: %s", leader, req, last.Err)
		}
		time.Sleep(memberProcPoll)
	}
	t.Fatalf("waited %s for a leader to accept %+v; last answer %+v", memberProcWaitLimit, req, last)
}

// memberProc is a running node process.
type memberProc struct {
	spec    memberProcSpec
	in      io.WriteCloser
	out     *os.File
	answers *json.Decoder
	log     string
}

// ask sends req and returns the answer.
func (p *memberProc) ask(t *testing.T, req memberProcRequest) memberProcAnswer {
	t.Helper()
	require.NoError(t, json.NewEncoder(p.in).Encode(req), "send %+v to node %d", req, p.spec.NodeID)
	return p.answer(t, memberProcAnswerLimit, fmt.Sprintf("the answer to %+v", req))
}

// answer reads the next answer, and fails the test when none comes within limit.
func (p *memberProc) answer(t *testing.T, limit time.Duration, what string) memberProcAnswer {
	t.Helper()
	require.NoError(t, p.out.SetReadDeadline(time.Now().Add(limit)))
	var a memberProcAnswer
	if err := p.answers.Decode(&a); err != nil {
		t.Fatalf("waited up to %s for %s from node %d: %v\n%s", limit, what, p.spec.NodeID, err, p.logTail())
	}
	return a
}

// logTail returns the end of what the process logged.
func (p *memberProc) logTail() string {
	data, err := os.ReadFile(p.log)
	if err != nil {
		return err.Error()
	}
	return string(data[max(0, len(data)-4096):])
}

// startMemberProcs starts nodes 1, 2 and 3, each as a process of its own, and
// returns them by number once all have started, with the identity of a fourth
// node, which is not started.
func startMemberProcs(t *testing.T) (nodes map[uint64]*memberProc, newIdentity string) {
	t.Helper()
	const count = 3
	dir := t.TempDir()
	identities := writeMemberCerts(t, dir, count+1)
	newIdentity = identities[count+1]
	delete(identities, count+1)

	var members []string
	specs := make([]memberProcSpec, count)
	for i, port := range getFreePorts(t, count) {
		id := uint64(i + 1)
		specs[i] = memberProcSpec{NodeID: id, Address: "127.0.0.1:" + itoaPort(port), Dir: memberDir(dir, id)}
		members = append(members, fmt.Sprintf("%d=%s", id, specs[i].Address))
	}

	nodes = make(map[uint64]*memberProc, count)
	for _, spec := range specs {
		spec.Members = members
		for id, identity := range identities {
			if id != spec.NodeID {
				spec.Identities = append(spec.Identities, fmt.Sprintf("%d=%s", id, identity))
			}
		}
		nodes[spec.NodeID] = startMemberProc(t, spec)
	}
	for id := uint64(1); id <= count; id++ {
		started := nodes[id].answer(t, memberProcBootLimit, "the start")
		require.Empty(t, started.Err, "start of node %d\n%s", id, nodes[id].logTail())
	}
	return nodes, newIdentity
}

// startMemberProc starts the test binary again as the node of spec. The node
// stops when its standard input closes.
func startMemberProc(t *testing.T, spec memberProcSpec) *memberProc {
	t.Helper()
	encoded, err := json.Marshal(spec)
	require.NoError(t, err)
	logPath := filepath.Join(spec.Dir, "node.log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	out, childOut, err := os.Pipe()
	require.NoError(t, err)

	cmd := exec.Command(os.Args[0], "-test.run=^TestClusterMembershipChange_RealNodes$", "-test.count=1")
	cmd.Env = append(os.Environ(), memberProcEnv+"="+string(encoded), "QRDB_NOSYNC_WRITES=1")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.ExtraFiles = []*os.File{childOut}
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	require.NoError(t, childOut.Close())
	require.NoError(t, logFile.Close())

	p := &memberProc{spec: spec, in: in, out: out, answers: json.NewDecoder(out), log: logPath}
	t.Cleanup(func() {
		_ = in.Close()
		kill := time.AfterFunc(memberProcAnswerLimit, func() { _ = cmd.Process.Kill() })
		err := cmd.Wait()
		kill.Stop()
		assert.NoError(t, err, "node %d must stop cleanly\n%s", spec.NodeID, p.logTail())
		_ = out.Close()
	})
	return p
}

// runMemberProc is the node process: it starts a clustered node and answers
// requests through the node's own cluster service until its input closes.
func runMemberProc(t *testing.T, encoded string) {
	answers := json.NewEncoder(os.NewFile(3, "answers"))
	srv, svc, err := startMemberService(t, encoded)
	if err != nil {
		require.NoError(t, answers.Encode(memberProcAnswer{Err: err.Error()}))
		t.Fatalf("start the node: %v", err)
	}
	require.NoError(t, answers.Encode(memberProcAnswer{}))

	requests := json.NewDecoder(os.Stdin)
	for {
		var req memberProcRequest
		err := requests.Decode(&req)
		if errors.Is(err, io.EOF) {
			return
		}
		require.NoError(t, err)
		require.NoError(t, answers.Encode(answerMemberRequest(srv, svc, req)))
	}
}

// startMemberService starts the node of the encoded memberProcSpec and returns
// the service over its client.
func startMemberService(t *testing.T, encoded string) (*Server, service.QuicBaaS, error) {
	var spec memberProcSpec
	if err := json.Unmarshal([]byte(encoded), &spec); err != nil {
		return nil, nil, err
	}
	cfg := clusterTestConfig()
	cfg.Storage.Backend = config.StorageBackendMemory
	cfg.Storage.DataDir = spec.Dir
	cfg.Server.Mode = config.ServerModeCluster
	cfg.Raft.NodeID = spec.NodeID
	cfg.Raft.DeploymentID = 1
	cfg.Raft.RaftAddress = spec.Address
	cfg.Raft.JoinAddresses = spec.Members
	cfg.Raft.MemberIdentities = spec.Identities
	cfg.Raft.TLSCAFile = filepath.Join(spec.Dir, "ca.pem")
	cfg.Raft.TLSCertFile = filepath.Join(spec.Dir, "cert.pem")
	cfg.Raft.TLSKeyFile = filepath.Join(spec.Dir, "key.pem")

	srv, err := NewServer(cfg)
	if err != nil {
		return nil, nil, err
	}
	if err := srv.initClusteredQRDBNode(); err != nil {
		return nil, nil, err
	}
	t.Cleanup(func() {
		// The nodes stop together, so a leader that has lost its quorum can
		// report that here. It says nothing about the membership.
		if err := srv.stopQRDBNode(); err != nil {
			t.Logf("stop the node: %v", err)
		}
	})
	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(srv.logger)).
		WithConfig(&service.ServiceConfig{NodeID: spec.NodeID, Version: "test", Shards: []uint64{qbshards.PlatformShardID}}).
		WithQRDBClient(newNodeBackedShardedClient(srv.qrdbNode)).
		Build()
	if err != nil {
		return nil, nil, err
	}
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	return srv, svc, nil
}

// registerMember registers the node of req as one that wants to join, as its
// enrollment does. The registration lasts longer than the test waits for
// the add.
func registerMember(ctx context.Context, srv *Server, req memberProcRequest) error {
	data, err := json.Marshal(qrdbcluster.Member{NodeID: req.NodeID, Address: req.Address, Features: featuregate.SupportedNames()})
	if err != nil {
		return err
	}
	return srv.qrdbNode.Client().NewMembershipStore().PutMember(ctx, req.NodeID, data, 2*memberProcWaitLimit)
}

// answerMemberRequest carries out req through the cluster service.
func answerMemberRequest(srv *Server, cluster service.ClusterService, req memberProcRequest) memberProcAnswer {
	ctx, cancel := context.WithTimeout(context.Background(), memberProcCallLimit)
	defer cancel()

	var a memberProcAnswer
	var err error
	switch req.Op {
	case "status":
		var status *service.ClusterStatusResponse
		if status, err = cluster.ClusterStatus(ctx, &service.ClusterStatusRequest{}); err == nil {
			a.Shards = make(map[uint64]memberProcShard, len(status.Shards))
			for _, shard := range status.Shards {
				a.Shards[shard.ShardID] = memberProcShard{Leader: shard.LeaderID, Members: slices.Sorted(slices.Values(shard.Replicas))}
			}
			a.Addresses = make(map[uint64]string, len(status.Nodes))
			for _, node := range status.Nodes {
				a.Addresses[node.NodeID] = node.Address
			}
		}
	case "register":
		err = registerMember(ctx, srv, req)
	case "add":
		_, err = cluster.AddNode(ctx, &service.AddNodeRequest{ShardID: req.ShardID, NodeID: req.NodeID, Address: req.Address, Identity: req.Identity})
	case "remove":
		_, err = cluster.RemoveNode(ctx, &service.RemoveNodeRequest{ShardID: req.ShardID, NodeID: req.NodeID})
	default:
		a.Err = "unknown request " + req.Op
	}
	if err != nil {
		a.Err = err.Error()
		var notLeader *qrdbtransport.NotLeaderError
		var notSeen *featuregate.UnsupportedReplicaError
		a.Retry = errors.As(err, &notLeader) || errors.As(err, &notSeen)
	}
	return a
}

// memberDir is the directory of node id under dir.
func memberDir(dir string, id uint64) string {
	return filepath.Join(dir, fmt.Sprintf("node%d", id))
}

// writeMemberCerts writes ca.pem, cert.pem and key.pem for nodes 1 to count,
// all of one authority, into the nodes' directories. It returns the Raft
// identity of each node.
func writeMemberCerts(t *testing.T, dir string, count uint64) map[uint64]string {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return key
	}
	caKey := newKey()
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "membership test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, caKey.Public(), caKey)
	require.NoError(t, err)

	identities := make(map[uint64]string, count)
	for id := uint64(1); id <= count; id++ {
		key := newKey()
		leaf := &x509.Certificate{
			SerialNumber: new(big.Int).SetUint64(id),
			Subject:      pkix.Name{CommonName: fmt.Sprintf("node-%d", id)},
			NotBefore:    ca.NotBefore,
			NotAfter:     ca.NotAfter,
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		der, err := x509.CreateCertificate(rand.Reader, leaf, ca, key.Public(), caKey)
		require.NoError(t, err)
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		require.NoError(t, err)

		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		identities[id], err = qrdbcluster.MemberIdentityFromPEM(certPEM)
		require.NoError(t, err)
		nodeDir := memberDir(dir, id)
		require.NoError(t, os.Mkdir(nodeDir, 0o700))
		for name, data := range map[string][]byte{
			"ca.pem":   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
			"cert.pem": certPEM,
			"key.pem":  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		} {
			require.NoError(t, os.WriteFile(filepath.Join(nodeDir, name), data, 0o600))
		}
	}
	return identities
}
