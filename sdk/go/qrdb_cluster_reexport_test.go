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

package quicbaas

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	qrdbcluster "github.com/jeremyhahn/go-qrdb/pkg/cluster"
	qrdblease "github.com/jeremyhahn/go-qrdb/pkg/lease"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbwatch "github.com/jeremyhahn/go-qrdb/pkg/watch"
	qrdbwritemode "github.com/jeremyhahn/go-qrdb/pkg/writemode"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	qrdbembedded "github.com/jeremyhahn/go-qrdb/sdk/go/transport/embedded"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The aliases are identities: a value of the go-qrdb type is assignable to
// the QuicBaaS name and back, with no conversion.
var (
	_ *qrdbsdk.ClusterClient              = (*QRDBClusterClient)(nil)
	_ qrdbsdk.Member                      = QRDBClusterMember{}
	_ qrdbsdk.MembershipEvent             = QRDBMembershipEvent{}
	_ qrdbsdk.APIProtocol                 = QRDBAPIProtocol(qrdbsdk.APIProtocolREST)
	_ qrdbcluster.Member                  = QRDBRaftMember{}
	_ *qrdbcluster.MembershipManager      = (*QRDBMembershipManager)(nil)
	_ qrdbcluster.MembershipConfig        = QRDBMembershipConfig{}
	_ qrdbcluster.MembershipOption        = QRDBMembershipOption(nil)
	_ qrdbcluster.MembershipStore         = QRDBMembershipStore(nil)
	_ qrdbcluster.Reconfigurer            = QRDBMembershipReconfigurer(nil)
	_ *qrdbcluster.Advertiser             = (*QRDBNodeAdvertiser)(nil)
	_ qrdbcluster.AdvertiseConfig         = QRDBAdvertiseConfig{}
	_ qrdbcluster.AdvertiseOption         = QRDBAdvertiseOption(nil)
	_ qrdbtransport.RebalanceClient       = QRDBRebalanceClient(nil)
	_ *qrdbtransport.ShardStatsResponse   = (*QRDBShardStatsResponse)(nil)
	_ *qrdbtransport.RebalancePlanRequest = (*QRDBRebalancePlanRequest)(nil)
	_ *qrdbtransport.RebalancePlan        = (*QRDBRebalancePlan)(nil)
	_ *qrdbtransport.RebalanceResult      = (*QRDBRebalanceResult)(nil)
	_ *qrdbtransport.ImbalanceReport      = (*QRDBImbalanceReport)(nil)
	_ QRDBMembershipClient                = (*qrdbsdk.Client)(nil)
	_ Client                              = (*client)(nil)
)

type addReplicaCall struct {
	shardID, replicaID uint64
	raftAddr, identity string
}

// recordingAdminService answers the Admin calls ClusterClient is a facade
// over, so a test proves the re-export reaches go-qrdb's AdminServicer.
type recordingAdminService struct {
	stubAdminService
	added []addReplicaCall
}

func (r *recordingAdminService) AddMember(_ context.Context, shardID, replicaID uint64, raftAddr, identity string) error {
	r.added = append(r.added, addReplicaCall{shardID, replicaID, raftAddr, identity})
	return nil
}

func (r *recordingAdminService) Peers(context.Context) (*qrdbsdk.PeersInfo, error) {
	return &qrdbsdk.PeersInfo{Shards: []qrdbsdk.ShardPeers{{
		ShardID:  7,
		LeaderID: 2,
		Peers: []qrdbsdk.PeerInfo{
			{ReplicaID: 1, Address: "raft-1:7000"},
			{ReplicaID: 2, Address: "raft-2:7000", IsLeader: true},
		},
	}}}, nil
}

func (r *recordingAdminService) GetShardState(_ context.Context, shardID uint64) (*qrdbsdk.ShardStateResponse, error) {
	return &qrdbsdk.ShardStateResponse{ShardID: shardID, LeaderID: 2, HasLeader: true}, nil
}

func TestQRDBCluster_ReachesEmbeddedAdminServicer(t *testing.T) {
	admin := &recordingAdminService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: admin})
	ctx := context.Background()

	cl, err := c.QRDBCluster()
	if err != nil {
		t.Fatalf("QRDBCluster: %v", err)
	}
	if cl == nil || cl.Membership == nil {
		t.Fatal("QRDBCluster returned no membership client without an error")
	}
	cc := cl.Membership

	if err := cc.AddReplica(ctx, 7, 3, "raft-3:7000", "node-3"); err != nil {
		t.Fatalf("AddReplica: %v", err)
	}
	want := addReplicaCall{7, 3, "raft-3:7000", "node-3"}
	if len(admin.added) != 1 || admin.added[0] != want {
		t.Fatalf("AddMember calls = %+v, want [%+v]", admin.added, want)
	}

	members, err := cc.Members(ctx, 7)
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("Members = %+v, want 2 replicas", members)
	}
	var leader QRDBClusterMember
	for _, m := range members {
		if m.IsLeader {
			leader = m
		}
	}
	if leader.ReplicaID != 2 || leader.Address != "raft-2:7000" {
		t.Errorf("leader member = %+v, want replica 2 at raft-2:7000", leader)
	}

	id, ok, err := cc.Leader(ctx, 7)
	if err != nil || !ok || id != 2 {
		t.Errorf("Leader = (%d, %v, %v), want (2, true, nil)", id, ok, err)
	}
}

func TestQRDBMembership_IsTheQRDBClient(t *testing.T) {
	lease, watch, mvcc := &stubLeaseService{}, &stubWatchService{}, &stubMVCCService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{},
		Lease: lease, Watch: watch, MVCC: mvcc,
	})
	mc, err := c.QRDBMembership()
	if err != nil {
		t.Fatalf("QRDBMembership: %v", err)
	}
	qc, err := c.qrdbClient()
	if err != nil {
		t.Fatalf("qrdbClient: %v", err)
	}
	if got, ok := mc.(*qrdbMembershipView); !ok || got.c != qc {
		t.Fatalf("QRDBMembership = %T %p, want a membership view of the lazily built qrdb client %p", mc, mc, qc)
	}
	if mc.NewMembershipReconfigurer() == nil {
		t.Error("NewMembershipReconfigurer returned nil")
	}
	store := mc.NewMembershipStore()
	if store == nil {
		t.Fatal("NewMembershipStore returned nil")
	}

	// A membership-store registration reaches the embedded Lease and MVCC
	// servicers, and its watch reaches the Watch servicer.
	if err := store.PutMember(context.Background(), 4, []byte(`{"id":4}`), 5*time.Second); err != nil {
		t.Fatalf("PutMember: %v", err)
	}
	if lease.grants.Load() == 0 {
		t.Error("the embedded Lease servicer saw no Grant")
	}
	if mvcc.puts.Load() == 0 {
		t.Error("the embedded MVCC servicer saw no PutWithLease")
	}
	if _, err := store.WatchMembers(context.Background()); err == nil {
		t.Error("WatchMembers succeeded, want the stub watch's refusal")
	}
	if watch.watches.Load() == 0 {
		t.Error("the embedded Watch servicer saw no watch")
	}
}

// The membership stubs only need to be non-nil: the accessor checks that the
// embedded transport carries them; their methods are not called.
// stubLeaseService, stubWatchService and stubMVCCService record the calls
// the membership store makes, so dropping their embedded wiring fails.
type stubLeaseService struct {
	QRDBLeaseServicer
	grants atomic.Int32
}

func (s *stubLeaseService) Grant(_ context.Context, ttl int64) (*qrdblease.Lease, error) {
	s.grants.Add(1)
	return &qrdblease.Lease{ID: 1649, TTL: ttl, GrantedTTL: ttl}, nil
}

func (s *stubLeaseService) Revoke(context.Context, int64) error { return nil }

var errStubWatchClosed = errors.New("stub watch: no stream")

type stubWatchService struct {
	QRDBWatchServicer
	watches atomic.Int32
}

func (s *stubWatchService) Watch(context.Context, string, ...qrdbwatch.WatchOption) (qrdbwatch.Watcher, error) {
	s.watches.Add(1)
	return nil, errStubWatchClosed
}

func (s *stubWatchService) WatchPrefix(context.Context, string, ...qrdbwatch.WatchOption) (qrdbwatch.Watcher, error) {
	s.watches.Add(1)
	return nil, errStubWatchClosed
}

type stubMVCCService struct {
	QRDBMVCCServicer
	puts atomic.Int32
}

func (s *stubMVCCService) PutWithLease(_ context.Context, key string, value []byte, leaseID int64) (*qrdbservice.KeyValue, error) {
	s.puts.Add(1)
	return &qrdbservice.KeyValue{Key: []byte(key), Value: value}, nil
}

func (s *stubMVCCService) PutWithLeaseAndMode(ctx context.Context, key string, value []byte, leaseID int64, _ qrdbwritemode.Mode) (*qrdbservice.KeyValue, error) {
	return s.PutWithLease(ctx, key, value, leaseID)
}

// The membership client is a membership-only view: it is not the raw qrdb
// client, so a caller cannot type-assert it back and reach KV or MVCC.
func TestQRDBMembership_EmbeddedIsNotTheRawClient(t *testing.T) {
	full := QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{},
		Lease: &stubLeaseService{}, Watch: &stubWatchService{}, MVCC: &stubMVCCService{},
	}
	c := buildEmbeddedQRDBClient(t, full)
	mc, err := c.QRDBMembership()
	if err != nil {
		t.Fatalf("QRDBMembership: %v", err)
	}
	if _, ok := mc.(*QRDBClient); ok {
		t.Fatalf("QRDBMembership returned the raw %T; want a membership-only view", mc)
	}
}

// An embedded membership store writes the system keyspace through the node's
// own servicers: a call bound to another tenant is refused before any of
// them sees it, and a system-bound call reaches them.
func TestQRDBMembership_EmbeddedStoreRefusesTenantBoundCall(t *testing.T) {
	lease, watch, mvcc := &stubLeaseService{}, &stubWatchService{}, &stubMVCCService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{},
		Lease: lease, Watch: watch, MVCC: mvcc,
	})
	mc, err := c.QRDBMembership()
	if err != nil {
		t.Fatalf("QRDBMembership: %v", err)
	}
	stores := map[string]QRDBMembershipStore{
		"NewMembershipStore":   mc.NewMembershipStore(),
		"NewMembershipStoreAt": mc.NewMembershipStoreAt("/row1649/members/"),
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			lease.grants.Store(0)
			watch.watches.Store(0)
			mvcc.puts.Store(0)

			ctxTenant := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
			if err := store.PutMember(ctxTenant, 1, []byte("n1"), time.Minute); !sdkerrors.IsForbidden(err) {
				t.Fatalf("tenant-bound PutMember err = %v, want Forbidden", err)
			}
			if err := store.DeleteMember(ctxTenant, 1); !sdkerrors.IsForbidden(err) {
				t.Fatalf("tenant-bound DeleteMember err = %v, want Forbidden", err)
			}
			if _, err := store.ListMembers(ctxTenant); !sdkerrors.IsForbidden(err) {
				t.Fatalf("tenant-bound ListMembers err = %v, want Forbidden", err)
			}
			if _, err := store.WatchMembers(ctxTenant); !sdkerrors.IsForbidden(err) {
				t.Fatalf("tenant-bound WatchMembers err = %v, want Forbidden", err)
			}
			if g, w, p := lease.grants.Load(), watch.watches.Load(), mvcc.puts.Load(); g != 0 || w != 0 || p != 0 {
				t.Fatalf("tenant-bound calls reached the servicers: grants=%d watches=%d puts=%d", g, w, p)
			}

			ctxSys := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
			if err := store.PutMember(ctxSys, 1, []byte("n1"), time.Minute); err != nil {
				t.Fatalf("system-bound PutMember: %v", err)
			}
			if lease.grants.Load() == 0 || mvcc.puts.Load() == 0 {
				t.Fatalf("system-bound PutMember did not reach the servicers: grants=%d puts=%d",
					lease.grants.Load(), mvcc.puts.Load())
			}
		})
	}
}

func TestQRDBMembership_EmbeddedWithoutLeaseWatchMVCCIsUnimplemented(t *testing.T) {
	full := QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: stubAdminService{},
		Lease: &stubLeaseService{}, Watch: &stubWatchService{}, MVCC: &stubMVCCService{},
	}
	missing := map[string]func(*QRDBEmbeddedServicers){
		"Lease": func(s *QRDBEmbeddedServicers) { s.Lease = nil },
		"Watch": func(s *QRDBEmbeddedServicers) { s.Watch = nil },
		"MVCC":  func(s *QRDBEmbeddedServicers) { s.MVCC = nil },
	}
	for name, drop := range missing {
		s := full
		drop(&s)
		c := buildEmbeddedQRDBClient(t, s)
		mc, err := c.QRDBMembership()
		if mc != nil {
			t.Errorf("without %s: QRDBMembership returned client %v, want nil", name, mc)
		}
		if !sdkerrors.IsUnimplemented(err) {
			t.Errorf("without %s: QRDBMembership err = %v, want CodeUnimplemented", name, err)
		}
	}
}

// noRebalanceTransport carries only the base qrdb Transport method set, so
// go-qrdb's Client.Rebalance finds no RebalanceClient and returns nil.
type noRebalanceTransport struct {
	qrdbtransport.Transport
}

func TestQRDBRebalance_NilFromTransportIsATypedError(t *testing.T) {
	base, err := qrdbembedded.New(stubKVService{}, stubAdminService{})
	if err != nil {
		t.Fatalf("qrdbembedded.New: %v", err)
	}
	qc, err := qrdbsdk.NewClient(noRebalanceTransport{base})
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}
	if qc.Rebalance() != nil {
		t.Fatal("precondition: the wrapped transport must not expose rebalance")
	}
	c := &client{opts: defaultOptions(), address: "embedded://local"}
	c.qrdb.once.Do(func() { c.qrdb.client = qc })

	rc, err := c.QRDBRebalance()
	if rc != nil {
		t.Fatalf("QRDBRebalance returned client %v, want nil", rc)
	}
	var unsupported *sdkerrors.QRDBRebalanceUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("QRDBRebalance err = %T %v, want *QRDBRebalanceUnsupportedError", err, err)
	}
	if !sdkerrors.IsUnimplemented(err) {
		t.Errorf("QRDBRebalance err = %v, want CodeUnimplemented", err)
	}
}

// TestQRDBRebalance_EmbeddedIsATypedRefusal: on the in-process path the qrdb
// embedded transport has no rebalance servicer, so QRDBRebalance refuses with
// the typed error instead of a client whose calls all fail.
func TestQRDBRebalance_EmbeddedWithoutServicerIsATypedRefusal(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}})

	rc, err := c.QRDBRebalance()
	if rc != nil {
		t.Fatalf("QRDBRebalance returned client %v, want nil", rc)
	}
	var unsupported *sdkerrors.QRDBRebalanceUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("QRDBRebalance err = %T %v, want *QRDBRebalanceUnsupportedError", err, err)
	}
	if !sdkerrors.IsUnimplemented(err) {
		t.Errorf("QRDBRebalance err = %v, want CodeUnimplemented", err)
	}
}

// stubRebalanceService answers GetShardStats; the other methods are not
// called (the embedded interface value is nil).
type stubRebalanceService struct {
	QRDBRebalanceServicer
	asked []uint64
}

func (s *stubRebalanceService) GetShardStats(_ context.Context, shardID uint64) (*qrdbservice.ShardStats, error) {
	s.asked = append(s.asked, shardID)
	return &qrdbservice.ShardStats{ShardID: shardID, KeyCount: 42}, nil
}

func TestQRDBRebalance_EmbeddedReachesRebalanceServicer(t *testing.T) {
	reb := &stubRebalanceService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Rebalance: reb})

	rc, err := c.QRDBRebalance()
	if err != nil {
		t.Fatalf("QRDBRebalance: %v", err)
	}
	stats, err := rc.GetShardStats(context.Background(), 7)
	if err != nil {
		t.Fatalf("GetShardStats: %v", err)
	}
	if stats.ShardID != 7 || stats.KeyCount != 42 {
		t.Errorf("GetShardStats = %+v, want shard 7 with 42 keys", stats)
	}
	if len(reb.asked) != 1 || reb.asked[0] != 7 {
		t.Errorf("servicer GetShardStats calls = %v, want [7]", reb.asked)
	}
}

func TestQRDBCluster_EmbeddedRebalanceServicerIsReached(t *testing.T) {
	reb := &stubRebalanceService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Rebalance: reb})

	cl, err := c.QRDBCluster()
	if err != nil {
		t.Fatalf("QRDBCluster: %v", err)
	}
	if cl.Rebalance == nil {
		t.Fatal("QRDBCluster returned a nil Rebalance with a Rebalance servicer set")
	}
	stats, err := cl.Rebalance.GetShardStats(context.Background(), 7)
	if err != nil {
		t.Fatalf("GetShardStats: %v", err)
	}
	if stats.ShardID != 7 || stats.KeyCount != 42 {
		t.Errorf("GetShardStats = %+v, want shard 7 with 42 keys", stats)
	}
	if len(reb.asked) != 1 || reb.asked[0] != 7 {
		t.Errorf("servicer GetShardStats calls = %v, want [7]", reb.asked)
	}
}

func TestQRDBRebalance_EmbeddedIsNotTheDataTransport(t *testing.T) {
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{KV: stubKVService{}, Admin: stubAdminService{}, Rebalance: &stubRebalanceService{}})

	rc, err := c.QRDBRebalance()
	if err != nil {
		t.Fatalf("QRDBRebalance: %v", err)
	}
	if _, ok := rc.(QRDBKVClient); ok {
		t.Fatalf("QRDBRebalance returned %T, which is a QRDBKVClient; want a rebalance-only view", rc)
	}
	if _, ok := rc.(QRDBMVCCClient); ok {
		t.Fatalf("QRDBRebalance returned %T, which is a QRDBMVCCClient; want a rebalance-only view", rc)
	}
}

// TestQRDBRebalance_BearerOnlyOverGRPCAndUnix: the WithAuthToken bearer wraps
// the rebalance client only where the qrdb sub-client speaks gRPC. A token
// over REST, QUIC or MCP is refused, which
// TestQRDBClusterAccessors_TokenOverRESTQUICMCPIsRefused covers.
func TestQRDBRebalance_BearerOnlyOverGRPCAndUnix(t *testing.T) {
	base, err := qrdbembedded.New(stubKVService{}, stubAdminService{})
	if err != nil {
		t.Fatalf("qrdbembedded.New: %v", err)
	}
	qc, err := qrdbsdk.NewClient(base)
	if err != nil {
		t.Fatalf("qrdbsdk.NewClient: %v", err)
	}

	cases := []struct {
		tt         TransportType
		token      string
		wantBearer bool
	}{
		{TransportGRPC, "t-1649", true},
		{TransportUnix, "t-1649", true},
		{TransportGRPC, "", false},
	}
	for _, tc := range cases {
		opts := defaultOptions()
		if tc.token != "" {
			if err := WithAuthToken(tc.token)(opts); err != nil {
				t.Fatalf("WithAuthToken: %v", err)
			}
		}
		opts.transportType = tc.tt
		c := &client{opts: opts, address: "127.0.0.1:1"}
		c.qrdb.once.Do(func() { c.qrdb.client = qc })

		rc, err := c.QRDBRebalance()
		if err != nil {
			t.Fatalf("%v token=%q: QRDBRebalance: %v", tc.tt, tc.token, err)
		}
		b, ok := rc.(*qrdbBearerRebalanceClient)
		if !tc.wantBearer {
			if ok {
				t.Errorf("%v token=%q: rebalance client carries a bearer, want none", tc.tt, tc.token)
			}
			continue
		}
		if !ok {
			t.Fatalf("%v token=%q: rebalance client is %T, want *qrdbBearerRebalanceClient", tc.tt, tc.token, rc)
		}
		if b.bearer != "Bearer t-1649" {
			t.Errorf("%v: bearer = %q, want %q", tc.tt, b.bearer, "Bearer t-1649")
		}
		if b.inner != QRDBRebalanceClient(base) {
			t.Errorf("%v: inner = %v, want the qrdb transport's rebalance client", tc.tt, b.inner)
		}
	}
}

func TestQRDBClusterAccessors_EmbeddedWithoutServicersFailFast(t *testing.T) {
	newClient := func() *client {
		c := &client{opts: defaultOptions(), address: "embedded://local"}
		c.opts.transportType = TransportEmbedded
		return c
	}
	checks := map[string]func(*client) (any, error){
		"QRDBCluster":    func(c *client) (any, error) { return c.QRDBCluster() },
		"QRDBMembership": func(c *client) (any, error) { return c.QRDBMembership() },
		"QRDBRebalance":  func(c *client) (any, error) { return c.QRDBRebalance() },
	}
	for name, call := range checks {
		t.Run(name, func(t *testing.T) {
			_, err := call(newClient())
			if !sdkerrors.IsInvalidInput(err) {
				t.Fatalf("%s err = %T %v, want InvalidInput", name, err, err)
			}
		})
	}
}
