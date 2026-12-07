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

// Re-exports of go-qrdb's cluster, membership and rebalance services (SPEC
// row `cluster`, #1649). go-qrdb owns cluster membership, leadership and
// shard rebalancing; QuicBaaS consumers reach them through these aliases and
// the Client accessors QRDBCluster, QRDBMembership and QRDBRebalance, over
// the same lazily built qrdb sub-client as SealStore and TenantMgmt. No
// QuicBaaS-side logic sits between the caller and go-qrdb.

import (
	"context"
	"time"

	qrdbcluster "github.com/jeremyhahn/go-qrdb/pkg/cluster"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// Cluster: membership and leadership over the qrdb Admin surface.

// QRDBClusterClient is a re-export of the qrdb ClusterClient: AddReplica,
// RemoveReplica, Members, Leader, LeaderEndpoint and WatchMembership.
type QRDBClusterClient = qrdbsdk.ClusterClient

// QRDBClusterMember is a re-export of the qrdb Member: one Raft replica of a
// shard as ClusterClient.Members reports it.
type QRDBClusterMember = qrdbsdk.Member

// QRDBMembershipEvent is a re-export of the qrdb MembershipEvent emitted by
// ClusterClient.WatchMembership.
type QRDBMembershipEvent = qrdbsdk.MembershipEvent

// QRDBAPIProtocol is a re-export of the qrdb APIProtocol: a client-facing API
// protocol a replica advertises an endpoint for.
type QRDBAPIProtocol = qrdbsdk.APIProtocol

// Membership: opt-in dynamic Raft membership and node advertisement.

// QRDBRaftMember is a re-export of the qrdb cluster Member: a member
// registration (Raft address, advertised API endpoints, features).
type QRDBRaftMember = qrdbcluster.Member

// QRDBMembershipManager is a re-export of the qrdb MembershipManager.
type QRDBMembershipManager = qrdbcluster.MembershipManager

// QRDBMembershipConfig is a re-export of the qrdb MembershipConfig.
type QRDBMembershipConfig = qrdbcluster.MembershipConfig

// QRDBMembershipOption is a re-export of the qrdb MembershipOption.
type QRDBMembershipOption = qrdbcluster.MembershipOption

// QRDBMembershipStore is a re-export of the qrdb MembershipStore interface.
type QRDBMembershipStore = qrdbcluster.MembershipStore

// QRDBMembershipReconfigurer is a re-export of the qrdb Reconfigurer
// interface.
type QRDBMembershipReconfigurer = qrdbcluster.Reconfigurer

// QRDBNodeAdvertiser is a re-export of the qrdb node Advertiser.
type QRDBNodeAdvertiser = qrdbcluster.Advertiser

// QRDBAdvertiseConfig is a re-export of the qrdb AdvertiseConfig.
type QRDBAdvertiseConfig = qrdbcluster.AdvertiseConfig

// QRDBAdvertiseOption is a re-export of the qrdb AdvertiseOption.
type QRDBAdvertiseOption = qrdbcluster.AdvertiseOption

// QRDBMembershipClient is the membership half of the qrdb client: the
// constructors that wire a membership manager, store, reconfigurer or node
// advertiser onto the client's lease, watch, KV and Admin surface.
// *QRDBClient satisfies it.
type QRDBMembershipClient interface {
	NewMembershipManager(self QRDBRaftMember, shardID uint64, cfg QRDBMembershipConfig, opts ...QRDBMembershipOption) (*QRDBMembershipManager, error)
	NewMembershipStore() QRDBMembershipStore
	NewMembershipStoreAt(prefix string) QRDBMembershipStore
	NewMembershipReconfigurer() QRDBMembershipReconfigurer
	NewNodeAdvertiser(self QRDBRaftMember, cfg QRDBAdvertiseConfig, opts ...QRDBAdvertiseOption) (*QRDBNodeAdvertiser, error)
}

var _ QRDBMembershipClient = (*QRDBClient)(nil)

// Rebalance: shard statistics and rebalance plans. QRDBRebalanceClient is
// declared with the other transport client aliases in qrdb.go.

// QRDBShardStatsResponse is a re-export of the qrdb ShardStatsResponse.
type QRDBShardStatsResponse = qrdbtransport.ShardStatsResponse

// QRDBRebalancePlanRequest is a re-export of the qrdb RebalancePlanRequest.
type QRDBRebalancePlanRequest = qrdbtransport.RebalancePlanRequest

// QRDBRebalancePlan is a re-export of the qrdb RebalancePlan.
type QRDBRebalancePlan = qrdbtransport.RebalancePlan

// QRDBRebalanceResult is a re-export of the qrdb RebalanceResult.
type QRDBRebalanceResult = qrdbtransport.RebalanceResult

// QRDBImbalanceReport is a re-export of the qrdb ImbalanceReport.
type QRDBImbalanceReport = qrdbtransport.ImbalanceReport

// QRDBCluster returns go-qrdb's ClusterClient for shard membership and
// leadership. The qrdb sub-client is lazily initialized on first call. Over
// gRPC and Unix, a WithAuthToken bearer rides each call as authorization
// metadata. Over REST, QUIC and MCP a token is refused with InvalidInput,
// since go-qrdb's transports there cannot carry it.
func (c *client) QRDBCluster() (*QRDBClusterClient, error) {
	qrdbClient, err := c.qrdbClusterSubClient("QRDBCluster")
	if err != nil {
		return nil, err
	}
	return qrdbClient.Cluster(), nil
}

// QRDBMembership returns go-qrdb's membership constructors bound to the qrdb
// sub-client. The qrdb sub-client is lazily initialized on first call. Over
// gRPC and Unix, a WithAuthToken bearer rides each call of the built
// manager, store, reconfigurer and advertiser as authorization metadata.
// Over REST, QUIC and MCP a token is refused with InvalidInput. On the
// embedded transport it returns Unimplemented unless QRDBEmbeddedServicers
// carries the Lease, Watch and MVCC servicers the membership manager, store
// and advertiser use.
func (c *client) QRDBMembership() (QRDBMembershipClient, error) {
	if c.opts != nil && c.opts.embeddedQRDB != nil {
		s := c.opts.embeddedQRDB
		if s.Lease == nil || s.Watch == nil || s.MVCC == nil {
			return nil, sdkerrors.NewUnimplemented("QRDBMembership",
				"the embedded QRDB transport needs the Lease, Watch and MVCC servicers (QRDBEmbeddedServicers) for membership")
		}
	}
	qrdbClient, err := c.qrdbClusterSubClient("QRDBMembership")
	if err != nil {
		return nil, err
	}
	embedded := c.opts != nil && c.opts.embeddedQRDB != nil
	return &qrdbMembershipView{c: qrdbClient, embedded: embedded}, nil
}

// qrdbMembershipView exposes only the membership methods of the qrdb
// sub-client: a caller cannot type-assert it back to *QRDBClient and reach
// the KV or MVCC surface.
type qrdbMembershipView struct {
	c *QRDBClient
	// embedded is set when the stores run on the node's own servicers: no
	// server-side tenant check sits between the caller and the system
	// keyspace, so the stores refuse a tenant-bound call themselves.
	embedded bool
}

var _ QRDBMembershipClient = (*qrdbMembershipView)(nil)

// NewMembershipManager on the embedded path builds the manager on a guarded
// store and reconfigurer, rather than forwarding to go-qrdb, whose
// constructor builds its own unguarded ones.
func (v *qrdbMembershipView) NewMembershipManager(self QRDBRaftMember, shardID uint64, cfg QRDBMembershipConfig, opts ...QRDBMembershipOption) (*QRDBMembershipManager, error) {
	if !v.embedded {
		return v.c.NewMembershipManager(self, shardID, cfg, opts...)
	}
	opts = append([]QRDBMembershipOption{qrdbcluster.WithReconfigurer(v.NewMembershipReconfigurer())}, opts...)
	return qrdbcluster.NewMembershipManager(v.guardStore(v.c.NewMembershipStore()), self, shardID, cfg, opts...)
}

func (v *qrdbMembershipView) NewMembershipStore() QRDBMembershipStore {
	return v.guardStore(v.c.NewMembershipStore())
}

func (v *qrdbMembershipView) NewMembershipStoreAt(prefix string) QRDBMembershipStore {
	return v.guardStore(v.c.NewMembershipStoreAt(prefix))
}

func (v *qrdbMembershipView) guardStore(s QRDBMembershipStore) QRDBMembershipStore {
	if !v.embedded || s == nil {
		return s
	}
	return &systemOnlyMembershipStore{inner: s}
}

// systemOnlyMembershipStore refuses a call bound to a non-system tenant
// before the embedded node's KV, lease, watch or MVCC servicers see it, as
// QRDBData does: membership lives in the system keyspace.
type systemOnlyMembershipStore struct{ inner QRDBMembershipStore }

var _ QRDBMembershipStore = (*systemOnlyMembershipStore)(nil)

func (s *systemOnlyMembershipStore) PutMember(ctx context.Context, nodeID uint64, data []byte, ttl time.Duration) error {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return err
	}
	return s.inner.PutMember(ctx, nodeID, data, ttl)
}

func (s *systemOnlyMembershipStore) DeleteMember(ctx context.Context, nodeID uint64) error {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return err
	}
	return s.inner.DeleteMember(ctx, nodeID)
}

func (s *systemOnlyMembershipStore) WatchMembers(ctx context.Context) (<-chan qrdbcluster.MemberEvent, error) {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return nil, err
	}
	return s.inner.WatchMembers(ctx)
}

func (s *systemOnlyMembershipStore) ListMembers(ctx context.Context) ([]qrdbcluster.Member, error) {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return nil, err
	}
	return s.inner.ListMembers(ctx)
}

func (v *qrdbMembershipView) NewMembershipReconfigurer() QRDBMembershipReconfigurer {
	r := v.c.NewMembershipReconfigurer()
	if !v.embedded || r == nil {
		return r
	}
	return &systemOnlyMembershipReconfigurer{inner: r}
}

// systemOnlyMembershipReconfigurer refuses an AddMember or RemoveMember
// bound to a non-system tenant before the embedded node's Admin servicer
// sees it, as systemOnlyMembershipStore does for the store. Leader and
// IsMember carry no context and pass through.
type systemOnlyMembershipReconfigurer struct{ inner QRDBMembershipReconfigurer }

var _ QRDBMembershipReconfigurer = (*systemOnlyMembershipReconfigurer)(nil)

func (r *systemOnlyMembershipReconfigurer) AddMember(ctx context.Context, shardID, replicaID uint64, raftAddr string) error {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return err
	}
	return r.inner.AddMember(ctx, shardID, replicaID, raftAddr)
}

func (r *systemOnlyMembershipReconfigurer) RemoveMember(ctx context.Context, shardID, replicaID uint64) error {
	ctx, err := refuseTenantBoundQRDBCall(ctx)
	if err != nil {
		return err
	}
	return r.inner.RemoveMember(ctx, shardID, replicaID)
}

func (r *systemOnlyMembershipReconfigurer) Leader(shardID uint64) (uint64, bool, error) {
	return r.inner.Leader(shardID)
}

func (r *systemOnlyMembershipReconfigurer) IsMember(shardID, replicaID uint64) (bool, error) {
	return r.inner.IsMember(shardID, replicaID)
}

// NewNodeAdvertiser on the embedded path builds the advertiser on a guarded
// store, rather than forwarding to go-qrdb, whose constructor builds its own
// unguarded one.
func (v *qrdbMembershipView) NewNodeAdvertiser(self QRDBRaftMember, cfg QRDBAdvertiseConfig, opts ...QRDBAdvertiseOption) (*QRDBNodeAdvertiser, error) {
	if !v.embedded {
		return v.c.NewNodeAdvertiser(self, cfg, opts...)
	}
	return qrdbcluster.NewAdvertiser(v.guardStore(v.c.NewMembershipStore()), self, cfg, opts...)
}

// qrdbClusterSubClient returns the qrdb client the cluster and membership
// accessors build on: the main one on the embedded path or without a token,
// the bearer client over gRPC and Unix with a token, and an InvalidInput
// refusal over a transport that cannot carry the token.
func (c *client) qrdbClusterSubClient(op string) (*QRDBClient, error) {
	// Refuse an uncarried credential before connecting, so an unreachable
	// endpoint cannot mask the refusal with a connect error.
	if c.qrdbNeedsBearer() && !qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return nil, errQRDBBearerUncarried(op)
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if !c.qrdbNeedsBearer() {
		return qrdbClient, nil
	}
	if c.opts.authToken == "" {
		// MCP credentials apply to the MCP transport only; gRPC and Unix
		// carry the platform token, and none is configured.
		return qrdbClient, nil
	}
	return c.qrdbBearerClient(op)
}

// qrdbNeedsBearer reports whether credentials (WithAuthToken, WithMCPAuthToken
// or WithMCPCredentials) must reach the network qrdb sub-client. go-qrdb's
// REST, QUIC and MCP cluster clients send none, so a client with any of them
// is refused there rather than calling anonymously.
func (c *client) qrdbNeedsBearer() bool {
	if c.opts == nil || c.opts.embeddedQRDB != nil {
		return false
	}
	return c.opts.authToken != "" || c.opts.mcpAuthToken != "" || c.opts.mcpUsername != ""
}

// errQRDBBearerUncarried refuses a token the selected transport's qrdb
// sub-client cannot carry, rather than dropping it.
func errQRDBBearerUncarried(op string) error {
	return sdkerrors.NewInvalidInput(op,
		"the selected transport cannot carry the WithAuthToken bearer to go-qrdb's cluster services; use gRPC or Unix")
}

// QRDBRebalance returns go-qrdb's RebalanceClient. Over gRPC and Unix, a
// WithAuthToken bearer rides each call as authorization metadata; over REST,
// QUIC and MCP a token is refused with InvalidInput. It returns a
// *errors.QRDBRebalanceUnsupportedError, never a nil client, when the
// active qrdb transport does not implement the rebalance service, and on the
// in-process WithEmbeddedQRDB path when QRDBEmbeddedServicers.Rebalance is nil.
func (c *client) QRDBRebalance() (QRDBRebalanceClient, error) {
	// Refused before connecting, as in qrdbClusterSubClient.
	if c.qrdbNeedsBearer() && !qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return nil, errQRDBBearerUncarried("QRDBRebalance")
	}
	qrdbClient, err := c.qrdbClient()
	if err != nil {
		return nil, err
	}
	if c.opts != nil && c.opts.embeddedQRDB != nil && c.opts.embeddedQRDB.Rebalance == nil {
		return nil, sdkerrors.NewQRDBRebalanceUnsupported("QRDBRebalance")
	}
	rc := qrdbClient.Rebalance()
	if rc == nil {
		return nil, sdkerrors.NewQRDBRebalanceUnsupported("QRDBRebalance")
	}
	// The bearer rides only a remote gRPC/Unix sub-client: an embedded
	// servicer is dispatched in process and must never see the platform token.
	if c.opts != nil && c.opts.embeddedQRDB == nil && c.opts.authToken != "" && qrdbSubClientSpeaksGRPC(c.opts.transportType) {
		return &qrdbBearerRebalanceClient{inner: rc, bearer: "Bearer " + c.opts.authToken}, nil
	}
	// A view, not rc itself: the embedded transport also implements the KV
	// and MVCC data clients, and a caller must not type-assert its way there.
	return &qrdbRebalanceView{inner: rc}, nil
}
