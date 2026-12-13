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

// It lives in the external test package because sdk/go imports pkg/server.
package server_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	quicbaassdk "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// TestServer_SDKCreateIfAbsent_TheNodeDecidesForEveryClient proves #3064:
// create-if-absent on the KV store through sdk/go is decided by the store.
// Several sdk/go clients, each with its own gRPC TLS connection to the node
// (as separate processes and nodes have), and the in-process client race a
// PutIfAbsent of the same key against the one embedded go-qrdb node. For
// every key exactly one caller is told its write landed, every other caller
// is told it did not, and the node holds the winner's value.
func TestServer_SDKCreateIfAbsent_TheNodeDecidesForEveryClient(t *testing.T) {
	ctx, emb, addr, clientTLS := server.QRDBGRPCDataNode(t)

	const sdkClients = 4
	racers := make([]qrdbtransport.GuardedKVClient, 0, sdkClients+1)
	for i := 0; i < sdkClients; i++ {
		c, err := quicbaassdk.NewClient(addr, quicbaassdk.WithTLSConfig(clientTLS))
		require.NoError(t, err, "sdk/go client %d on the node's gRPC listener", i)
		t.Cleanup(func() { _ = c.Close() })
		data, err := c.QRDBData()
		require.NoError(t, err, "sdk/go client %d QRDBData()", i)
		g, ok := data.KV().(qrdbtransport.GuardedKVClient)
		require.True(t, ok, "sdk/go client %d: QRDBData().KV() = %T, want the guarded write verbs", i, data.KV())
		racers = append(racers, g)
	}
	g, ok := emb.KV().(qrdbtransport.GuardedKVClient)
	require.True(t, ok, "the in-process KV client must carry the guarded write verbs")
	racers = append(racers, g)

	for round := 0; round < 10; round++ {
		key := fmt.Sprintf("row1652/create-if-absent/%d", round)
		stored := make([]bool, len(racers))
		errs := make([]error, len(racers))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, r := range racers {
			wg.Add(1)
			go func(i int, r qrdbtransport.GuardedKVClient) {
				defer wg.Done()
				<-start
				stored[i], errs[i] = r.PutIfAbsent(ctx, key, []byte(fmt.Sprintf("client-%d", i)))
			}(i, r)
		}
		close(start)
		wg.Wait()

		winner := -1
		for i := range racers {
			require.NoError(t, errs[i], "round %d: client %d PutIfAbsent", round, i)
			if stored[i] {
				require.Equal(t, -1, winner, "round %d: clients %d and %d were both told their create landed", round, winner, i)
				winner = i
			}
		}
		require.NotEqual(t, -1, winner, "round %d: no client was told its create landed", round)
		got, err := emb.KV().Get(ctx, key)
		require.NoError(t, err, "round %d: read of the created key", round)
		require.Equal(t, fmt.Sprintf("client-%d", winner), string(got), "round %d: the node holds the winner's value", round)

		for i, r := range racers {
			again, err := r.PutIfAbsent(ctx, key, []byte("late"))
			require.NoError(t, err, "round %d: client %d late PutIfAbsent", round, i)
			require.False(t, again, "round %d: client %d was told a create of a present key landed", round, i)
		}
	}
}

// lostReplyKV is a guarded KV client whose PutIfAbsent reaches the node and
// then loses the reply: the caller sees its deadline expire, as when a reply
// is still in flight when the context ends.
type lostReplyKV struct {
	qrdbtransport.GuardedKVClient
}

func (k lostReplyKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if _, err := k.GuardedKVClient.PutIfAbsent(ctx, key, value); err != nil {
		return false, err
	}
	return false, context.DeadlineExceeded
}

// TestServer_SDKCreateIfAbsent_LostReplyLeavesTheOutcomeUnknown proves the
// limit of the acknowledgement: when the node commits a create but its reply
// is lost, the caller gets a transport error, not true, and a retry is told
// false, while the key holds the caller's value. Only a call that returns
// without error says whether it stored.
func TestServer_SDKCreateIfAbsent_LostReplyLeavesTheOutcomeUnknown(t *testing.T) {
	ctx, emb, addr, clientTLS := server.QRDBGRPCDataNode(t)
	c, err := quicbaassdk.NewClient(addr, quicbaassdk.WithTLSConfig(clientTLS))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	require.NoError(t, err)
	g, ok := data.KV().(qrdbtransport.GuardedKVClient)
	require.True(t, ok, "QRDBData().KV() = %T, want the guarded write verbs", data.KV())

	const key = "row1652/create-if-absent/lost-reply"
	created, err := quicbaassdk.QRDBCreateIfAbsent(ctx, lostReplyKV{g}, key, []byte("first"))
	require.ErrorIs(t, err, context.DeadlineExceeded, "the lost reply surfaces as the transport error")
	require.False(t, created, "a call that failed acknowledges nothing")

	got, err := emb.KV().Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "first", string(got), "the node committed the create whose reply was lost")

	again, err := quicbaassdk.QRDBCreateIfAbsent(ctx, data.KV(), key, []byte("first"))
	require.NoError(t, err)
	require.False(t, again, "a retry after a lost reply is told false although the first call stored")
}
