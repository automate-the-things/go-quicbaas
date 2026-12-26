//go:build !integration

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
	"sync/atomic"
	"testing"
	"time"
)

// blockingRetrier is a mint-cleanup retry in flight: it holds its pass
// until its context is cancelled, then takes a while to unwind, as a store
// call that is already running does.
type blockingRetrier struct {
	entered  chan struct{}
	returned atomic.Bool
	calls    atomic.Int32
}

func (r *blockingRetrier) RetryMintCleanups(ctx context.Context) (int, error) {
	if r.calls.Add(1) == 1 {
		close(r.entered)
	}
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond)
	r.returned.Store(true)
	return 0, ctx.Err()
}

// Stopping the tenant reaper waits for its pass in flight to return, so
// shutdown never closes the store under a running cleanup, and a cancelled
// pass takes no further work.
func TestTenantLeaseReaper_StopWaitsForThePassInFlight(t *testing.T) {
	srv := &Server{logger: newReconcileTestLogger(t)}
	retrier := &blockingRetrier{entered: make(chan struct{})}
	stop := srv.startTenantLeaseReaper(nil, retrier, time.Hour)

	select {
	case <-retrier.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the reaper never started its cleanup pass")
	}
	stop()
	if !retrier.returned.Load() {
		t.Fatal("stop returned while the cleanup pass was still running")
	}
	if n := retrier.calls.Load(); n != 1 {
		t.Fatalf("a cancelled reaper started %d cleanup passes, want 1", n)
	}
}
