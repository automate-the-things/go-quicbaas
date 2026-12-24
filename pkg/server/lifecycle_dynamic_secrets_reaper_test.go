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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// reapCountingLeases is a lease.LeaseManager whose only used method,
// ReapExpired, counts its calls.
type reapCountingLeases struct {
	lease.LeaseManager
	mu    sync.Mutex
	reaps int
}

func (l *reapCountingLeases) ReapExpired(context.Context) (int, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reaps++
	return 0, 0, nil
}

// tenantRecordingRetrier records the tenant bound in each call's context.
type tenantRecordingRetrier struct {
	mu      sync.Mutex
	tenants []string
}

func (r *tenantRecordingRetrier) RetryMintCleanups(ctx context.Context) (int, error) {
	tenantID, _ := tenantctx.Lookup(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tenants = append(r.tenants, tenantID)
	return 0, nil
}

func (r *tenantRecordingRetrier) calls(tenantID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, got := range r.tenants {
		if got == tenantID {
			n++
		}
	}
	return n
}

func (r *tenantRecordingRetrier) total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tenants)
}

func TestRunTenantLeaseReaper_RetriesMintCleanupsUntilStopped(t *testing.T) {
	s := &Server{logger: newReconcileTestLogger(t)}
	leases := &reapCountingLeases{}
	retrier := &tenantRecordingRetrier{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runTenantLeaseReaper(ctx, leases, retrier, 10*time.Millisecond)
	}()

	// Once at start, then on a tick: the system tenant is retried under its
	// own tenant context.
	require.Eventually(t, func() bool { return retrier.calls("system") >= 2 },
		2*time.Second, 5*time.Millisecond, "the cleanup retry did not run at start and on a tick")
	leases.mu.Lock()
	reaps := leases.reaps
	leases.mu.Unlock()
	require.Positive(t, reaps, "the tick did not reap tenant leases")

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the reaper did not return after its context was cancelled")
	}
	after := retrier.total()
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, after, retrier.total(), "the cleanup retry ran after the reaper returned")
}
