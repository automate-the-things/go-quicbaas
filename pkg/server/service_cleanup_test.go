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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/profile"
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

// TestStartService_RefusedStartIsTheRefusalItself: a refused start whose
// teardown succeeds returns the refusal as it is, so a caller's type switch
// sees it.
func TestStartService_RefusedStartIsTheRefusalItself(t *testing.T) {
	saveAndRestoreLifecycleSeams(t)
	stubIAMSeam()
	var log []string
	srv := serverWithPlatformStore(t)
	require.NoError(t, srv.startProfile(context.Background(), &fakeProfile{name: "past", log: &log}))

	switch err := srv.startService().(type) {
	case *profile.ProfileNotComposedError:
		require.Equal(t, []string{"past"}, err.Profiles)
	default:
		t.Fatalf("the refusal has type %T, want *profile.ProfileNotComposedError: %v", err, err)
	}
}
