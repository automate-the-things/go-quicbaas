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

package unit

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setWatchdog sets the two watchdog variables; "" leaves a variable absent.
func setWatchdog(t *testing.T, usec, pid string) {
	t.Helper()
	for name, value := range map[string]string{watchdogUsecEnv: usec, watchdogPidEnv: pid} {
		t.Setenv(name, value) // restores the variable after the test
		if value == "" {
			require.NoError(t, os.Unsetenv(name))
		}
	}
}

func usec(d time.Duration) string { return strconv.FormatInt(d.Microseconds(), 10) }

func TestWatchdogInterval_ReadsTheEnvironment(t *testing.T) {
	self := strconv.Itoa(os.Getpid())
	other := strconv.Itoa(os.Getpid() + 1)
	for name, tc := range map[string]struct {
		usec, pid string
		want      time.Duration
	}{
		"interval":                    {usec: "1500000", want: 1500 * time.Millisecond},
		"interval for this process":   {usec: "2000000", pid: self, want: 2 * time.Second},
		"interval for another":        {usec: "2000000", pid: other},
		"absent":                      {},
		"absent with a process named": {pid: self},
		"longest":                     {usec: "9223372036854775", want: 9223372036854775 * time.Microsecond},
	} {
		t.Run(name, func(t *testing.T) {
			setWatchdog(t, tc.usec, tc.pid)
			got, err := WatchdogInterval()
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWatchdogInterval_EmptyIsAbsent(t *testing.T) {
	t.Setenv(watchdogUsecEnv, "")
	t.Setenv(watchdogPidEnv, "")
	got, err := WatchdogInterval()
	require.NoError(t, err)
	assert.Zero(t, got)

	t.Setenv(watchdogUsecEnv, "1000000")
	got, err = WatchdogInterval()
	require.NoError(t, err)
	assert.Equal(t, time.Second, got, "an empty process id hid the interval")
}

func TestWatchdogInterval_MalformedIsAnError(t *testing.T) {
	other := strconv.Itoa(os.Getpid() + 1)
	for name, tc := range map[string]struct{ usec, pid, variable string }{
		"not a number":           {usec: "soon", variable: watchdogUsecEnv},
		"unit suffix":            {usec: "2s", variable: watchdogUsecEnv},
		"zero":                   {usec: "0", variable: watchdogUsecEnv},
		"negative":               {usec: "-1", variable: watchdogUsecEnv},
		"signed":                 {usec: "+1", variable: watchdogUsecEnv},
		"space":                  {usec: " 1", variable: watchdogUsecEnv},
		"over a duration":        {usec: "9223372036854776", variable: watchdogUsecEnv},
		"over 64 bits":           {usec: "99999999999999999999", variable: watchdogUsecEnv},
		"malformed for another":  {usec: "soon", pid: other, variable: watchdogUsecEnv},
		"process not a number":   {usec: "1000000", pid: "me", variable: watchdogPidEnv},
		"process id of zero":     {usec: "1000000", pid: "0", variable: watchdogPidEnv},
		"process id is negative": {usec: "1000000", pid: "-1", variable: watchdogPidEnv},
	} {
		t.Run(name, func(t *testing.T) {
			setWatchdog(t, tc.usec, tc.pid)
			got, err := WatchdogInterval()
			var envErr *WatchdogEnvError
			require.ErrorAs(t, err, &envErr)
			assert.Equal(t, tc.variable, envErr.Name)
			assert.Contains(t, envErr.Error(), tc.variable)
			assert.Zero(t, got)
		})
	}
}

// startKeepAlive runs KeepAlive until the returned cancel or the test's end,
// which waits for it to return, so that no test sees another's.
func startKeepAlive(t *testing.T) (cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		result <- KeepAlive(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-returned:
		case <-time.After(receiveTimeout):
			t.Error("KeepAlive did not return after its context ended")
		}
	})
	return cancel, result
}

// waitResult is what KeepAlive returned.
func waitResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(receiveTimeout):
		t.Fatal("KeepAlive did not return")
		return nil
	}
}

func TestKeepAlive_ReportsWithinTheInterval(t *testing.T) {
	const interval = 1500 * time.Millisecond
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)
	setWatchdog(t, usec(interval), "")

	last := time.Now()
	startKeepAlive(t)
	for range 4 {
		assert.Equal(t, "WATCHDOG=1", receive(t, conn))
		assert.Less(t, time.Since(last), interval)
		last = time.Now()
	}
}

func TestKeepAlive_StopsWithItsContext(t *testing.T) {
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)
	setWatchdog(t, usec(time.Hour), "")

	cancel, done := startKeepAlive(t)
	receive(t, conn)
	cancel()
	require.NoError(t, waitResult(t, done))

	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	assert.NotContains(t, string(stacks), "sdk/go/unit.KeepAlive", "a goroutine was left behind")
}

func TestKeepAlive_AnEndedContextReportsNothing(t *testing.T) {
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)
	setWatchdog(t, usec(time.Second), "")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, KeepAlive(ctx))
	require.NoError(t, Notify("STOPPING=1"))
	assert.Equal(t, "STOPPING=1", receive(t, conn))
}

func TestKeepAlive_WithoutAWatchdogReturnsAtOnce(t *testing.T) {
	path := shortSocketPath(t)
	other := strconv.Itoa(os.Getpid() + 1)
	for name, tc := range map[string]struct{ socket, usec, pid string }{
		"no node":                       {},
		"no watchdog":                   {socket: path},
		"a watchdog of another process": {socket: path, usec: "1000000", pid: other},
		"no socket":                     {usec: "1000000"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(notifySocketEnv, tc.socket)
			setWatchdog(t, tc.usec, tc.pid)
			_, done := startKeepAlive(t)
			assert.NoError(t, waitResult(t, done))
		})
	}
}

func TestKeepAlive_AMalformedIntervalIsAnError(t *testing.T) {
	t.Setenv(notifySocketEnv, "")
	setWatchdog(t, "soon", "")
	_, done := startKeepAlive(t)
	var envErr *WatchdogEnvError
	assert.ErrorAs(t, waitResult(t, done), &envErr)
}

func TestKeepAlive_OutlivesAReportThatFails(t *testing.T) {
	path := shortSocketPath(t)
	conn := listen(t, path)
	t.Setenv(notifySocketEnv, path)
	setWatchdog(t, usec(3*time.Second), "")

	startKeepAlive(t)
	receive(t, conn)
	require.NoError(t, conn.Close())
	require.NoError(t, os.Remove(path))
	time.Sleep(1200 * time.Millisecond) // the report after one second fails
	conn = listen(t, path)
	assert.Equal(t, "WATCHDOG=1", receive(t, conn))
}

func TestKeepAlive_ReturnsTheErrorOnceAnIntervalPassed(t *testing.T) {
	const interval = 300 * time.Millisecond
	t.Setenv(notifySocketEnv, shortSocketPath(t))
	setWatchdog(t, usec(interval), "")

	start := time.Now()
	_, done := startKeepAlive(t)
	err := waitResult(t, done)
	var sendErr *NotifySendError
	require.ErrorAs(t, err, &sendErr)
	assert.GreaterOrEqual(t, time.Since(start), interval)
	assert.True(t, strings.HasPrefix(err.Error(), "unit: notify "))
}
