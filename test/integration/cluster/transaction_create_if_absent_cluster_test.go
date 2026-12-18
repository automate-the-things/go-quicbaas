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

//go:build integration

package cluster

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// txnCreateIfAbsentRounds is the number of distinct keys raced through the
// Transaction verb.
const txnCreateIfAbsentRounds = 50

// TestClusterTransactionCreateIfAbsent_TwoNodesOneWins races, for each of
// txnCreateIfAbsentRounds fresh keys, one Transaction from each of two clients
// connected to different cluster nodes. Each transaction's compare is "key
// absent" (version equal to zero) and its success branch puts the client's
// own value. The store, not either client, must decide: in every round
// exactly one transaction succeeds and one does not, the winner's reply
// carries a non-zero revision, and every node then serves the winner's value.
// Across rounds the winner's revision grows.
func TestClusterTransactionCreateIfAbsent_TwoNodesOneWins(t *testing.T) {
	// Skips only when a reached node reports itself the sole member; an
	// unreachable or leaderless configured cluster fails the test.
	endpoints := helpers.GetClusterMemberEndpoints()
	helpers.RequireRaftCluster(t, endpoints, 120*time.Second)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()

	tc, err := helpers.NewClusterBuilder().
		WithEndpoints(endpoints).
		WithAuthToken(helpers.TenantOperatorBearer(t)).
		WithHealthCheck(180*time.Second, 2*time.Second).
		Build(ctx)
	require.NoError(t, err, "build cluster")
	defer tc.Close()

	require.NoError(t, helpers.WaitForClusterHealthy(t, tc), "cluster did not become healthy")
	_, _, err = helpers.WaitForLeaderElection(t, tc, 60*time.Second)
	require.NoError(t, err, "leader election")
	require.GreaterOrEqual(t, len(tc.Clients), 2, "the race needs clients on two different nodes")

	// Every member of the cluster serves the winner's value, so every member
	// must have a client: a member the suite has no endpoint for fails here.
	sctx, scancel := context.WithTimeout(ctx, 30*time.Second)
	status, err := tc.Clients[0].Cluster().Status(sctx)
	scancel()
	require.NoError(t, err, "cluster status")
	require.Len(t, status.Members, len(tc.Clients),
		"the cluster's members %v are not the %d nodes the test verifies (%v)",
		status.Members, len(tc.Clients), endpoints)

	kvs := make([]quicbaas.QRDBKVClient, len(tc.Clients))
	txns := make([]quicbaas.QRDBTransactionClient, len(tc.Clients))
	for i, c := range tc.Clients {
		data, err := c.QRDBData()
		require.NoError(t, err, "node %d: QRDBData", i+1)
		kvs[i] = data.KV()
		require.NotNil(t, kvs[i], "node %d: QRDBData().KV()", i+1)
		txns[i] = data.Transaction()
		require.NotNil(t, txns[i], "node %d: QRDBData().Transaction()", i+1)
	}
	racers := []quicbaas.QRDBTransactionClient{txns[0], txns[1]}

	prefix := fmt.Sprintf("issue3744_cluster_txn_race_%d", time.Now().UnixNano())
	keys := make([]string, txnCreateIfAbsentRounds)
	for r := range keys {
		keys[r] = fmt.Sprintf("%s_%03d", prefix, r)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		for _, key := range keys {
			_ = kvs[0].Delete(cctx, key)
		}
	})

	var lastRevision int64
	for r, key := range keys {
		values := [][]byte{[]byte("node-1-" + key), []byte("node-2-" + key)}
		resps := make([]*qrdbtransport.TransactionResponse, len(racers))
		errs := make([]error, len(racers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range racers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				req := &qrdbtransport.TransactionRequest{
					Compares: []qrdbtransport.Compare{{
						Key:     []byte(key),
						Target:  qrdbtransport.CompareVersion,
						Result:  qrdbtransport.CompareEqual,
						Version: 0,
					}},
					SuccessOps: []qrdbtransport.Op{{
						Type:  qrdbtransport.OpPut,
						Key:   []byte(key),
						Value: values[i],
					}},
				}
				<-start
				resps[i], errs[i] = racers[i].ExecuteTransaction(ctx, req)
			}(i)
		}
		close(start)
		wg.Wait()

		require.NoError(t, errs[0], "round %d: Transaction through node 1", r)
		require.NoError(t, errs[1], "round %d: Transaction through node 2", r)
		require.NotNil(t, resps[0], "round %d: Transaction reply from node 1", r)
		require.NotNil(t, resps[1], "round %d: Transaction reply from node 2", r)
		require.NotEqual(t, resps[0].Succeeded, resps[1].Succeeded,
			"round %d: exactly one transaction must succeed (got %v, %v)",
			r, resps[0].Succeeded, resps[1].Succeeded)

		winner, loser := 0, 1
		if resps[1].Succeeded {
			winner, loser = 1, 0
		}
		require.True(t, resps[winner].Succeeded, "round %d: the winner reports Succeeded", r)
		require.False(t, resps[loser].Succeeded, "round %d: the loser reports not Succeeded", r)
		rev := resps[winner].Revision
		require.NotZero(t, rev, "round %d: the winner's reply carries a revision", r)
		require.Greater(t, rev, lastRevision,
			"round %d: the winner's revision %d does not grow past the previous round's %d", r, rev, lastRevision)
		lastRevision = rev

		want, lost := string(values[winner]), string(values[loser])
		for i, kv := range kvs {
			node := i + 1
			pollUntil(t, replicationTimeout, fmt.Sprintf("round %d: node %d serves the winner's value", r, node),
				func(pctx context.Context) (bool, error) {
					got, err := kv.Get(pctx, key)
					if err != nil {
						return false, err
					}
					require.NotEqual(t, lost, string(got),
						"round %d: node %d serves the losing transaction's value", r, node)
					require.Equal(t, want, string(got),
						"round %d: node %d serves a value neither transaction wrote", r, node)
					return true, nil
				})
		}
	}
}
