// Copyright (c) 2025 Jeremy Hahn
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

package qrdbcluster_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// Compile-time proof the aliases are go-qrdb's types, not lookalikes: a value
// of the upstream type must be assignable to the alias and back.
var (
	_ *qrdbsdk.ClusterClient      = (*qrdbcluster.ClusterClient)(nil)
	_ *qrdbcluster.ClusterClient  = (*qrdbsdk.ClusterClient)(nil)
	_ qrdbsdk.Member              = qrdbcluster.Member{}
	_ qrdbcluster.Member          = qrdbsdk.Member{}
	_ qrdbsdk.MembershipEvent     = qrdbcluster.MembershipEvent{}
	_ qrdbcluster.MembershipEvent = qrdbsdk.MembershipEvent{}
	_ qrdbsdk.APIProtocol         = qrdbcluster.APIProtocolREST
	_ qrdbcluster.APIProtocol     = qrdbsdk.APIProtocolREST

	_ *qrdbsdk.ShardNotFoundError             = (*qrdbcluster.ShardNotFoundError)(nil)
	_ *qrdbcluster.ShardNotFoundError         = (*qrdbsdk.ShardNotFoundError)(nil)
	_ *qrdbsdk.NoLeaderError                  = (*qrdbcluster.NoLeaderError)(nil)
	_ *qrdbcluster.NoLeaderError              = (*qrdbsdk.NoLeaderError)(nil)
	_ *qrdbsdk.LeaderEndpointUnknownError     = (*qrdbcluster.LeaderEndpointUnknownError)(nil)
	_ *qrdbcluster.LeaderEndpointUnknownError = (*qrdbsdk.LeaderEndpointUnknownError)(nil)

	_ qrdbtransport.RebalanceClient = qrdbcluster.RebalanceClient(nil)
	_ qrdbcluster.RebalanceClient   = qrdbtransport.RebalanceClient(nil)

	_ qrdbtransport.ShardStatsResponse   = qrdbcluster.ShardStatsResponse{}
	_ qrdbcluster.ShardStatsResponse     = qrdbtransport.ShardStatsResponse{}
	_ qrdbtransport.RebalancePlanRequest = qrdbcluster.RebalancePlanRequest{}
	_ qrdbcluster.RebalancePlanRequest   = qrdbtransport.RebalancePlanRequest{}
	_ qrdbtransport.RebalanceMove        = qrdbcluster.RebalanceMove{}
	_ qrdbcluster.RebalanceMove          = qrdbtransport.RebalanceMove{}
	_ qrdbtransport.RebalancePlan        = qrdbcluster.RebalancePlan{}
	_ qrdbcluster.RebalancePlan          = qrdbtransport.RebalancePlan{}
	_ qrdbtransport.RebalanceResult      = qrdbcluster.RebalanceResult{}
	_ qrdbcluster.RebalanceResult        = qrdbtransport.RebalanceResult{}
	_ qrdbtransport.NodeLoad             = qrdbcluster.NodeLoad{}
	_ qrdbcluster.NodeLoad               = qrdbtransport.NodeLoad{}
	_ qrdbtransport.ImbalanceReport      = qrdbcluster.ImbalanceReport{}
	_ qrdbcluster.ImbalanceReport        = qrdbtransport.ImbalanceReport{}

	// go-qrdb's ClusterClient satisfies the Membership surface.
	_ qrdbcluster.Membership = (*qrdbsdk.ClusterClient)(nil)
)

// The protocol constants are go-qrdb's values, so a LeaderEndpoint call
// with a re-exported constant asks for the same protocol.
func TestQRDBCluster_APIProtocolConstants_AreTheUpstreamValues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		local, up qrdbcluster.APIProtocol
	}{
		{"REST", qrdbcluster.APIProtocolREST, qrdbsdk.APIProtocolREST},
		{"GRPC", qrdbcluster.APIProtocolGRPC, qrdbsdk.APIProtocolGRPC},
		{"QUIC", qrdbcluster.APIProtocolQUIC, qrdbsdk.APIProtocolQUIC},
		{"MCP", qrdbcluster.APIProtocolMCP, qrdbsdk.APIProtocolMCP},
	} {
		if tc.local != tc.up {
			t.Errorf("APIProtocol%s = %v, upstream %v", tc.name, tc.local, tc.up)
		}
	}
}

// An upstream error matches the re-exported type with errors.As, which is
// how a console tells "no such shard" from "no leader yet".
func TestQRDBCluster_ClusterErrors_MatchUpstreamWithErrorsAs(t *testing.T) {
	var err error = fmt.Errorf("wrapped: %w", &qrdbsdk.NoLeaderError{ShardID: 7})
	var nl *qrdbcluster.NoLeaderError
	if !errors.As(err, &nl) || nl.ShardID != 7 {
		t.Fatalf("errors.As NoLeaderError = %v, %v", nl, err)
	}
	var snf *qrdbcluster.ShardNotFoundError
	if errors.As(err, &snf) {
		t.Fatal("a NoLeaderError must not match ShardNotFoundError")
	}
}

// New refuses a nil QRDB client instead of returning clients that panic.
func TestQRDBCluster_New_NilClientIsAnError(t *testing.T) {
	cl, err := qrdbcluster.New(nil, nil)
	if err == nil {
		t.Fatal("New(nil, nil) must fail")
	}
	if cl != nil {
		t.Errorf("expected nil clients with the error, got %+v", cl)
	}
}

func ExampleNew() {
	// qc is the go-qrdb client; the QuicBaaS SDK builds it and hands the
	// result out through ClusterMgmt().QRDBCluster().
	var qc *qrdbsdk.Client
	cl, err := qrdbcluster.New(qc, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	members, err := cl.Membership.Members(context.Background(), 1)
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, m := range members {
		fmt.Println(m.ReplicaID, m.Address)
	}
	if cl.Rebalance != nil {
		report, err := cl.Rebalance.GetImbalanceReport(context.Background())
		if err == nil {
			fmt.Println(report)
		}
	}
}
