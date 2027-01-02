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
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/cache"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// closeStartedService releases what startService left on srv, in the order
// Server.Shutdown uses: the service facade first, whose Close stops its
// scheduler engine and closes its cache manager and clients, and then the
// embedded node those clients talk to. A test that took the facade off srv
// passes it as kept so it is closed as well.
//
// It is safe when the facade or the node was never built, and when either is
// closed already: the facade's Close is idempotent and stopQRDBNode clears
// the node it closes. A cache manager that a failed startService left behind
// without a facade is closed here, as Shutdown closes it. Every close error
// fails the test.
func closeStartedService(t testing.TB, srv *Server, kept ...service.QuicBaaS) {
	t.Helper()
	if srv == nil {
		return
	}

	facades := append([]service.QuicBaaS{srv.quicBaaSService}, kept...)
	closedFacade := false
	for _, svc := range facades {
		if svc == nil {
			continue
		}
		closedFacade = true
		if err := svc.Close(); err != nil {
			t.Errorf("close the service facade: %v", err)
		}
	}

	// A facade owns the cache manager startService handed it and has just
	// closed it; closing it twice panics on its stop channel.
	if cm := srv.cacheManager; cm != nil && !closedFacade {
		srv.cacheManager = nil
		if err := cm.Close(); err != nil {
			t.Errorf("close the cache manager left without a facade: %v", err)
		}
	}

	if err := srv.stopQRDBNode(); err != nil {
		t.Errorf("stop the embedded node: %v", err)
	}
}

// closeServiceOverStub is closeStartedService for a fixture that put stub in
// the facade's place before startService ran. The stub stays there when
// startService fails; it is no facade startService published and its Close is
// not implemented, so it is taken off srv instead of closed. A cache manager
// left without a facade is released all the same.
func closeServiceOverStub(t testing.TB, srv *Server, stub service.QuicBaaS) {
	t.Helper()
	srv.mu.Lock()
	if srv.quicBaaSService == stub {
		srv.quicBaaSService = nil
	}
	srv.mu.Unlock()
	closeStartedService(t, srv)
}

// leaseLoopFrames name the loops initialize starts for the leases in a
// goroutine stack: the expiration loop of the lease manager and the reaper
// over the tenants. Only Server.Shutdown ends them.
var leaseLoopFrames = []string{
	"pkg/lease.(*Manager).expirationLoop(",
	"pkg/server.(*Server).runTenantLeaseReaper(",
}

// runningLeaseLoops counts the goroutines that run a lease loop.
func runningLeaseLoops() int {
	n := 0
	for _, frame := range leaseLoopFrames {
		n += len(goroutinesWithFrame(frame))
	}
	return n
}

// shutdownAtEnd ends srv with Server.Shutdown when the test ends. A test that
// calls initialize calls it before that, and must not run in parallel: a
// lease loop that runs after the shutdown and did not run before fails it.
func shutdownAtEnd(t *testing.T, srv *Server) {
	t.Helper()
	before := runningLeaseLoops()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx), "shut the server down")
		assert.Eventually(t, func() bool { return runningLeaseLoops() <= before },
			schedulerEngineWait, 50*time.Millisecond, "a lease loop outlives the test")
	})
}

// schedulerRunFrame names the run loop of a started scheduler engine in a
// goroutine stack. The loop ends when the engine is stopped.
const schedulerRunFrame = "pkg/scheduler.(*SchedulerEngine).run("

// schedulerEngineWait bounds how long the check waits for engines that are
// just stopping.
const schedulerEngineWait = 5 * time.Second

// runningSchedulerEngines returns the stack of every goroutine that runs a
// scheduler engine's loop, waiting up to wait for them to end.
func runningSchedulerEngines(wait time.Duration) []string {
	deadline := time.Now().Add(wait)
	for {
		left := goroutinesWithFrame(schedulerRunFrame)
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// goroutinesWithFrame returns the stacks of all goroutines that hold frame.
func goroutinesWithFrame(frame string) []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var found []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, frame) {
			found = append(found, g)
		}
	}
	return found
}

// checkSchedulerEngines returns the exit code of the test binary: code when
// no scheduler engine still runs after the tests, and non-zero after printing
// the stack of each engine left running otherwise. A failing code is never
// replaced.
func checkSchedulerEngines(w io.Writer, code int) int {
	left := runningSchedulerEngines(schedulerEngineWait)
	if len(left) == 0 {
		return code
	}
	_, _ = fmt.Fprintf(w, "FAIL: %d scheduler engines still run after the tests; "+
		"a test started a service and did not close it:\n\n", len(left))
	for _, g := range left {
		_, _ = fmt.Fprintf(w, "%s\n\n", g)
	}
	if code == 0 {
		return 1
	}
	return code
}

// TestCloseServiceOverStub_ReleasesTheCacheManager: after a startService that
// failed before it published a facade, the cleanup leaves the fixture's stub
// alone and releases the cache manager.
func TestCloseServiceOverStub_ReleasesTheCacheManager(t *testing.T) {
	srv := withTempServer(t)
	cm, err := cache.NewManager(cache.Config{
		L1Size:          1000,
		L1TTL:           5 * time.Minute,
		CleanupInterval: time.Minute,
	}, logger.NewAdapter(srv.logger))
	require.NoError(t, err)
	stub := &grpcOIDCGetterService{}
	srv.quicBaaSService = stub
	srv.cacheManager = cm

	closeServiceOverStub(t, srv, stub)
	require.Nil(t, srv.cacheManager, "the cache manager without a facade is released")
	require.Panics(t, func() { _ = cm.Close() }, "the cache manager was closed, and a second close panics")
}

// TestCheckSchedulerEngines_FindsALiveEngine: the check of TestMain names an
// engine that still runs and fails a passing binary, and leaves the code
// alone once the engine is stopped. It is not parallel, so that no engine of
// another test is running.
func TestCheckSchedulerEngines_FindsALiveEngine(t *testing.T) {
	engine := scheduler.New(scheduler.DefaultConfig(), schedulerstorage.NewStorage(kvstore.NewMemory()))
	require.NoError(t, engine.Start(context.Background()))
	stop := sync.OnceValue(func() error { return engine.Stop(context.Background()) })
	t.Cleanup(func() { assert.NoError(t, stop()) })

	// Start only launches the run loop; its frame shows once the goroutine
	// has been scheduled.
	require.Eventually(t, func() bool { return len(goroutinesWithFrame(schedulerRunFrame)) == 1 },
		schedulerEngineWait, 5*time.Millisecond, "the run loop of the engine did not start")

	var out strings.Builder
	assert.NotZero(t, checkSchedulerEngines(&out, 0))
	assert.Contains(t, out.String(), "FAIL: 1 scheduler engines still run after the tests")
	assert.Contains(t, out.String(), schedulerRunFrame)

	require.NoError(t, stop())
	out.Reset()
	for _, code := range []int{0, 3} {
		assert.Equal(t, code, checkSchedulerEngines(&out, code))
	}
	assert.Empty(t, out.String())
}
