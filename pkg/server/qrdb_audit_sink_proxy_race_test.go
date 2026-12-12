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
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// TestQRDBAuditSinkProxy_ConcurrentQueryAndSwap drives the audit query proxy
// from many request goroutines while the node's audit sink is installed and
// cleared, as node start, IAM init and node stop do while the gRPC server
// serves. Under -race it fails if the sink field is read or written
// unsynchronized; every call must either succeed or report the sink
// unavailable.
func TestQRDBAuditSinkProxy_ConcurrentQueryAndSwap(t *testing.T) {
	srv := withTempServer(t)
	ring := qrdbsdk.NewAuditRingBuffer(64)
	srv.setQRDBAuditSink(ring)
	p := newQRDBAuditSinkProxy(srv)

	ctx := context.Background()
	ev := qrdbsdk.NodeAuditEvent{
		Timestamp: time.Now().UTC(), Actor: "alice", TenantID: "tenant-a",
		Resource: "kv", Action: "put", Outcome: "success",
	}

	const workers, iterations, swaps = 8, 200, 200
	unexpected := make(chan error, workers*iterations*2)
	check := func(err error) {
		if err == nil {
			return
		}
		var unavailable *QRDBAuditSinkUnavailableError
		if !errors.As(err, &unavailable) {
			unexpected <- err
		}
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_, err := p.Query(ctx, qrdbsdk.NodeAuditFilter{})
				check(err)
				check(p.Emit(ctx, ev))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < swaps; i++ {
			if i%2 == 0 {
				srv.setQRDBAuditSink(nil)
			} else {
				srv.setQRDBAuditSink(ring)
			}
		}
	}()
	wg.Wait()
	close(unexpected)

	for err := range unexpected {
		t.Errorf("unexpected proxy error: %v", err)
	}
	_, err := p.Query(ctx, qrdbsdk.NodeAuditFilter{})
	require.NoError(t, err, "the proxy serves the sink the last swap installed")
}
