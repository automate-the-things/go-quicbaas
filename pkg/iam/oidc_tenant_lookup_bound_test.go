package iam

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// lookupBound is the refresh bound of these tests: long enough that one bound
// and three are told apart on a busy machine.
const lookupBound = 600 * time.Millisecond

// shortenRefreshBound sets the refresh bound to lookupBound for the test.
func shortenRefreshBound(t *testing.T) {
	t.Helper()
	prev := unknownKIDRefreshBound
	unknownKIDRefreshBound = lookupBound
	t.Cleanup(func() { unknownKIDRefreshBound = prev })
}

// threeManagerNode is a node with a global and two dedicated signing keys, all
// built and with their version records in the returned store. advance moves
// the clock of the routine refresh.
func threeManagerNode(t *testing.T) (n *sharedSigningNode, managers []*SigningKeyManager, records *countingStorage, advance func(time.Duration)) {
	t.Helper()
	shortenRefreshBound(t)
	records = setupSharedSigningXKMS(t)
	advance = fakeRefreshClock(t)
	n = newSharedSigningNode(t, "tenant-one")
	n.resolver.settings = &fakeOIDCSettings{dedicated: map[string]bool{"tenant-one": true, "tenant-two": true}}
	managers = []*SigningKeyManager{n.global, n.manager(t, "tenant-one"), n.manager(t, "tenant-two")}
	t.Cleanup(func() {
		for _, m := range managers {
			waitForUnknownKIDRefresh(m)
		}
	})
	return n, managers, records, advance
}

// resolve looks kid up on n's resolver and returns the outcome with the time
// it took.
func resolve(ctx context.Context, n *sharedSigningNode, kid string) (lookupResult, time.Duration) {
	start := time.Now()
	pub, err := n.resolver.PublicForKID(ctx, kid)
	return lookupResult{pub: pub, err: err}, time.Since(start)
}

// TestResolver_StalledStoreHoldsLookupForOneBound proves a lookup over three
// managers whose store stalls ends within one refresh bound, whether or not
// their routine refresh is due, for a kid none holds and for one held.
func TestResolver_StalledStoreHoldsLookupForOneBound(t *testing.T) {
	for name, tc := range map[string]struct{ due, held bool }{
		"unheld kid":                      {},
		"unheld kid, routine refresh due": {due: true},
		"held kid, routine refresh due":   {due: true, held: true},
	} {
		t.Run(name, func(t *testing.T) {
			n, managers, records, advance := threeManagerNode(t)
			kid, want := "never-issued-kid", managers[2].load().current.pub
			if tc.held {
				kid = managers[2].load().current.kid
			}
			if tc.due {
				advance(2 * signingKeyRefreshInterval)
			}
			stallStore(t, records)

			res, took := resolve(context.Background(), n, kid)
			require.Less(t, took, 2*lookupBound, "the waits for the managers added up")
			require.Positive(t, records.gets.Load(), "no refresh read the store")
			if tc.held {
				require.NoError(t, res.err)
				require.Equal(t, want, res.pub)
				return
			}
			var timeout *UnknownKIDRefreshTimeoutError
			require.ErrorAs(t, res.err, &timeout)
			require.Equal(t, lookupBound, timeout.Timeout)
			for i, m := range managers {
				require.NotZero(t, m.lastUnknownKIDRefresh.Load(), "manager %d did not start its refresh", i)
			}
		})
	}
}

// TestResolver_DedicatedRefreshAnswersWhileGlobalStalls proves a kid a
// dedicated manager's refresh brings is answered within one bound although
// the global manager's refresh does not end.
func TestResolver_DedicatedRefreshAnswersWhileGlobalStalls(t *testing.T) {
	shortenRefreshBound(t)
	keys := setupRereadBackend(t)
	fakeRefreshClock(t)
	_, tenantA := newSplitSigningNode(t, rereadSigningBackend, sharedSigningBackend)
	b, tenantB := newSplitSigningNode(t, rereadSigningBackend, sharedSigningBackend)
	require.NoError(t, tenantA.Rotate())
	rotated := tenantA.load().current
	t.Cleanup(func() {
		waitForUnknownKIDRefresh(b.global)
		waitForUnknownKIDRefresh(tenantB)
	})
	gate := make(chan struct{})
	keys.gate.Store(&gate)
	t.Cleanup(func() {
		keys.gate.Store(nil)
		close(gate)
	})

	res, took := resolve(context.Background(), b, rotated.kid)
	require.NoError(t, res.err)
	require.Equal(t, rotated.pub, res.pub)
	require.Less(t, took, 2*lookupBound)
	wait := time.Duration(tenantB.lastUnknownKIDRefresh.Load() - b.global.lastUnknownKIDRefresh.Load())
	require.Less(t, wait, lookupBound/2, "the dedicated refresh started after the wait for the global one")
	b.global.unknownKIDMu.Lock()
	defer b.global.unknownKIDMu.Unlock()
	require.NotNil(t, b.global.unknownKIDFlight, "the global refresh ended, it was to stall")
}

// TestResolver_ConcurrentLookupsStartOneWorkerPerManager proves lookups
// arriving while the refreshes run share each manager's refresh, also those
// that arrive once the interval of the refresh has passed.
func TestResolver_ConcurrentLookupsStartOneWorkerPerManager(t *testing.T) {
	var started atomic.Int64
	prev := unknownKIDWorkerHook
	unknownKIDWorkerHook = func(delta int) {
		if delta > 0 {
			started.Add(1)
		}
	}
	t.Cleanup(func() { unknownKIDWorkerHook = prev })
	n, managers, records, _ := threeManagerNode(t)
	stallStore(t, records)

	const lookups = 8
	results := make(chan lookupResult, lookups)
	for i := range lookups {
		if i == lookups/2 {
			time.Sleep(2 * unknownKIDRefreshInterval)
		}
		go func() {
			res, _ := resolve(context.Background(), n, "never-issued-kid")
			results <- res
		}()
	}
	for range lookups {
		res := await(t, results, 10*lookupBound, "a concurrent lookup")
		require.ErrorAs(t, res.err, new(*UnknownKIDRefreshTimeoutError))
	}
	require.Equal(t, int64(len(managers)), started.Load(), "refresh workers started")
}

// TestResolver_CanceledLookupLeavesTheRefreshes proves a lookup waiting on
// stalled refreshes returns its context's error when it is canceled.
func TestResolver_CanceledLookupLeavesTheRefreshes(t *testing.T) {
	n, _, records, _ := threeManagerNode(t)
	// Only the cancellation can end the lookup in time.
	unknownKIDRefreshBound = time.Minute
	stallStore(t, records)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan lookupResult, 1)
	go func() {
		res, _ := resolve(ctx, n, "never-issued-kid")
		out <- res
	}()
	awaitStoreRead(t, records)
	cancel()
	require.ErrorIs(t, await(t, out, 10*promptly, "the canceled lookup").err, context.Canceled)
}
