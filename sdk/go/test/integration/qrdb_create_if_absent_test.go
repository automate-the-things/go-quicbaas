//go:build integration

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

package integration

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// newCreateIfAbsentKV opens its own client (its own connection) to the
// standalone server over gRPC with the suite TLS pin and platform token, and
// returns the KV client of its QRDBData.
func newCreateIfAbsentKV(t *testing.T, ctx context.Context) quicbaas.QRDBKVClient {
	t.Helper()
	tlsCfg, err := suiteTLS()
	require.NoError(t, err, "suite TLS")
	token, err := acquirePlatformToken(ctx)
	require.NoError(t, err, "platform token")
	c, err := quicbaas.NewClient(GetGRPCAddress(),
		quicbaas.WithTLSConfig(tlsCfg),
		quicbaas.WithAuthToken(token),
	)
	require.NoError(t, err, "NewClient")
	t.Cleanup(func() { _ = c.Close() })
	data, err := c.QRDBData()
	require.NoError(t, err, "QRDBData")
	return data.KV()
}

// TestQRDBCreateIfAbsent_TwoClientsOneWins races two clients, each on its
// own connection, to create the same fresh key with different values. The
// store decides: exactly one call reports it wrote, the other sees the key
// present, and both clients read the winner's value afterwards.
func TestQRDBCreateIfAbsent_TwoClientsOneWins(t *testing.T) {
	SkipIfNoServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	kvs := []quicbaas.QRDBKVClient{newCreateIfAbsentKV(t, ctx), newCreateIfAbsentKV(t, ctx)}

	const rounds = 20
	for round := 0; round < rounds; round++ {
		key := GenerateUniqueKey(fmt.Sprintf("issue3064_race_%d", round))
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer ccancel()
			_ = kvs[0].Delete(cctx, key)
		})

		values := [][]byte{[]byte("client-0-" + key), []byte("client-1-" + key)}
		created := make([]bool, len(kvs))
		errs := make([]error, len(kvs))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range kvs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				created[i], errs[i] = quicbaas.QRDBCreateIfAbsent(ctx, kvs[i], key, values[i])
			}(i)
		}
		close(start)
		wg.Wait()

		require.NoError(t, errs[0], "round %d: client 0", round)
		require.NoError(t, errs[1], "round %d: client 1", round)
		require.NotEqual(t, created[0], created[1],
			"round %d: exactly one client must create the key (got %v, %v)", round, created[0], created[1])

		winner, other := 0, 1
		if created[1] {
			winner, other = 1, 0
		}
		got, err := kvs[other].Get(ctx, key)
		require.NoError(t, err, "round %d: Get through the losing client", round)
		require.Equal(t, string(values[winner]), string(got),
			"round %d: the store must hold the winner's value", round)
	}
}
