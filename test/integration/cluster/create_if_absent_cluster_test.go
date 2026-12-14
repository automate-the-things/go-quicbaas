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

	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestClusterCreateIfAbsent_TwoNodesOneWins races QRDBCreateIfAbsent from two
// clients connected to different cluster nodes on one fresh key. The store,
// not either client, must decide: both calls succeed, exactly one reports it
// created the key, and every node then serves the winner's value. A node that
// serves the loser's value fails the test at once; a node that has not yet
// caught up is polled until replicationTimeout.
func TestClusterCreateIfAbsent_TwoNodesOneWins(t *testing.T) {
	if helpers.IsStandaloneMode(t, helpers.GetClusterEndpoints()) {
		t.Skip("cluster running in standalone/embedded mode; the cross-node create-if-absent race needs a Raft cluster")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	tc, err := helpers.NewClusterBuilder().
		WithAuthToken(helpers.TenantOperatorBearer(t)).
		WithHealthCheck(180*time.Second, 2*time.Second).
		Build(ctx)
	require.NoError(t, err, "build cluster")
	defer tc.Close()

	require.NoError(t, helpers.WaitForClusterHealthy(t, tc), "cluster did not become healthy")
	_, _, err = helpers.WaitForLeaderElection(t, tc, 60*time.Second)
	require.NoError(t, err, "leader election")
	require.GreaterOrEqual(t, len(tc.Clients), 2, "the race needs clients on two different nodes")

	kvs := make([]quicbaas.QRDBKVClient, len(tc.Clients))
	for i, c := range tc.Clients {
		data, err := c.QRDBData()
		require.NoError(t, err, "node %d: QRDBData", i+1)
		kvs[i] = data.KV()
		require.NotNil(t, kvs[i], "node %d: QRDBData().KV()", i+1)
	}
	racers := []quicbaas.QRDBKVClient{kvs[0], kvs[1]}

	key := fmt.Sprintf("issue3064_cluster_race_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		_ = kvs[0].Delete(cctx, key)
	})

	values := [][]byte{[]byte("node-1-" + key), []byte("node-2-" + key)}
	created := make([]bool, len(racers))
	errs := make([]error, len(racers))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			created[i], errs[i] = quicbaas.QRDBCreateIfAbsent(ctx, racers[i], key, values[i])
		}(i)
	}
	close(start)
	wg.Wait()

	require.NoError(t, errs[0], "QRDBCreateIfAbsent through node 1")
	require.NoError(t, errs[1], "QRDBCreateIfAbsent through node 2")
	require.NotEqual(t, created[0], created[1],
		"exactly one node's client must create the key (got %v, %v)", created[0], created[1])

	winner, loser := 0, 1
	if created[1] {
		winner, loser = 1, 0
	}
	want, lost := string(values[winner]), string(values[loser])

	for i, kv := range kvs {
		node := i + 1
		pollUntil(t, replicationTimeout, fmt.Sprintf("node %d serves the winner's value", node),
			func(pctx context.Context) (bool, error) {
				got, err := kv.Get(pctx, key)
				if err != nil {
					return false, err
				}
				require.NotEqual(t, lost, string(got),
					"node %d serves the losing client's value", node)
				require.Equal(t, want, string(got), "node %d serves a value neither client wrote", node)
				return true, nil
			})
	}
}
