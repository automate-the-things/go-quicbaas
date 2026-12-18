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
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"

	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaassdk "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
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

// TestServer_SDKCreateIfAbsent_LostReplyLeavesTheOutcomeUnknown proves the
// limit of the acknowledgement where a reply can be lost: the node commits a
// create and holds its reply until the caller's deadline has expired. The
// caller gets an error, not true; the key holds the caller's value; and a
// retry is told false. Only a call that returns without error says whether
// it stored.
func TestServer_SDKCreateIfAbsent_LostReplyLeavesTheOutcomeUnknown(t *testing.T) {
	const key = "row1652/create-if-absent/lost-reply"
	var hold atomic.Bool
	hold.Store(true)
	committed := make(chan error, 1)
	// release opens only once the caller's QRDBCreateIfAbsent has returned.
	// The server's request context is not used: its deadline comes from the
	// propagated grpc-timeout and nothing orders it before the caller's own.
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseReply := func() { releaseOnce.Do(func() { close(release) }) }
	holdReply := func(ctx context.Context, req any, info *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (any, error) {
		if info.FullMethod != "/qrdb.v1.QRDBService/PutIfAbsent" || !hold.CompareAndSwap(true, false) {
			return handler(ctx, req)
		}
		// The node handles the call with a context the caller's deadline
		// cannot end, so the write commits; the reply then waits until the
		// caller has given up on it.
		resp, err := handler(context.WithoutCancel(ctx), req)
		committed <- err
		<-release
		return resp, err
	}
	ctx, emb, addr, clientTLS := server.QRDBGRPCDataNodeWith(t, holdReply)
	// Registered after the node, so it runs before the node stops: a test
	// that fails before the release never leaves the handler held.
	t.Cleanup(releaseReply)
	c, err := quicbaassdk.NewClient(addr, quicbaassdk.WithTLSConfig(clientTLS))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	require.NoError(t, err)

	callCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	created, err := quicbaassdk.QRDBCreateIfAbsent(callCtx, data.KV(), key, []byte("first"))
	releaseReply()
	require.Error(t, err, "the caller's deadline ends the call before the reply")
	require.False(t, created, "a call that failed acknowledges nothing")
	select {
	case werr := <-committed:
		require.NoError(t, werr, "the node committed the create whose reply was held")
	case <-ctx.Done():
		t.Fatal("the node never handled the create")
	}

	got, err := emb.KV().Get(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "first", string(got), "the key holds the value of the call that failed")

	again, err := quicbaassdk.QRDBCreateIfAbsent(ctx, data.KV(), key, []byte("first"))
	require.NoError(t, err)
	require.False(t, again, "a retry after the lost reply is told false although the first call stored")
}

// unguardedNodeKV exposes only the plain KV verbs of a node client, as a KV
// client without go-qrdb's guarded writes does.
type unguardedNodeKV struct {
	qrdbtransport.KVClient
}

// TestServer_SDKCreateIfAbsent_RefusalsBeforeDispatchWriteNothing proves the
// errors QRDBCreateIfAbsent returns before it sends a request leave no doubt:
// a nil client or an empty key (InvalidInput), a client without guarded
// writes (Unimplemented) and, on the embedded client, a call whose context
// binds conflicting tenants (Forbidden) report no create, the node receives
// no PutIfAbsent request for any of them, and it holds no value under the
// key. A read with the conflicting binding is refused the same way.
func TestServer_SDKCreateIfAbsent_RefusalsBeforeDispatchWriteNothing(t *testing.T) {
	var dispatched atomic.Int64
	count := func(ctx context.Context, req any, info *ggrpc.UnaryServerInfo, handler ggrpc.UnaryHandler) (any, error) {
		if info.FullMethod == "/qrdb.v1.QRDBService/PutIfAbsent" {
			dispatched.Add(1)
		}
		return handler(ctx, req)
	}
	ctx, srv, emb, addr, clientTLS := server.QRDBGRPCDataNodeServerWith(t, count)
	c, err := quicbaassdk.NewClient(addr, quicbaassdk.WithTLSConfig(clientTLS))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	require.NoError(t, err)

	const key = "row1652/create-if-absent/refused"
	created, err := quicbaassdk.QRDBCreateIfAbsent(ctx, nil, key, []byte("v"))
	require.False(t, created)
	require.True(t, sdkerrors.IsInvalidInput(err), "nil kv: %v", err)
	require.Zero(t, dispatched.Load(), "nil kv: no PutIfAbsent reached the node")

	created, err = quicbaassdk.QRDBCreateIfAbsent(ctx, data.KV(), "", []byte("v"))
	require.False(t, created)
	require.True(t, sdkerrors.IsInvalidInput(err), "empty key: %v", err)
	require.Zero(t, dispatched.Load(), "empty key: no PutIfAbsent reached the node")

	unguarded := unguardedNodeKV{KVClient: data.KV()}
	_, guarded := quicbaassdk.QRDBKVClient(unguarded).(quicbaassdk.QRDBGuardedKVClient)
	require.False(t, guarded)
	created, err = quicbaassdk.QRDBCreateIfAbsent(ctx, unguarded, key, []byte("v"))
	require.False(t, created)
	require.True(t, sdkerrors.IsUnimplemented(err), "unguarded kv: %v", err)
	require.Zero(t, dispatched.Load(), "unguarded kv: no PutIfAbsent reached the node")

	// The embedded client refuses a call whose context binds two tenants
	// before it reaches the node's data service, here the gRPC one.
	embedded, err := quicbaassdk.NewClient("embedded",
		quicbaassdk.WithEmbedded(&testutil.MockQuicBaaS{}),
		quicbaassdk.WithEmbeddedQRDB(quicbaassdk.QRDBEmbeddedServicers{
			KV:    srv.GetQRDBKVServicer(),
			Admin: srv.GetQRDBAdminServicer(),
			Data:  data,
		}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = embedded.Close() })
	embeddedData, err := embedded.QRDBData()
	require.NoError(t, err)
	conflicting := sdktransport.ContextWithTenant(qrdbsdk.ContextWithTenant(ctx, "acme"), "globex")
	created, err = quicbaassdk.QRDBCreateIfAbsent(conflicting, embeddedData.KV(), key, []byte("v"))
	require.False(t, created)
	require.True(t, sdkerrors.IsForbidden(err), "conflicting tenants: %v", err)
	require.Zero(t, dispatched.Load(), "conflicting tenants: no PutIfAbsent reached the node")
	_, err = embeddedData.KV().Get(conflicting, key)
	require.True(t, sdkerrors.IsForbidden(err), "a read with the conflicting binding: %v", err)

	exists, err := emb.KV().Exists(ctx, key)
	require.NoError(t, err)
	require.False(t, exists, "a call refused before dispatch writes nothing")

	// The count sees a call that is dispatched.
	created, err = quicbaassdk.QRDBCreateIfAbsent(ctx, data.KV(), key, []byte("v"))
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, int64(1), dispatched.Load(), "the node counts the PutIfAbsent it received")
}
