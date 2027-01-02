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
	"math"
	"os"
	"strconv"
	"time"
)

// watchdogUsecEnv is the unit's watchdog interval in microseconds, and
// watchdogPidEnv the process the interval is meant for, as
// sd_watchdog_enabled(3) reads them. The node agent sets the first and leaves
// the second absent; another supervisor may set both.
const (
	watchdogUsecEnv = "WATCHDOG_USEC"
	watchdogPidEnv  = "WATCHDOG_PID"
)

// reportsPerInterval is how often KeepAlive reports in one interval. With
// three, one report can fail and the next is still in time.
const reportsPerInterval = 3

// WatchdogInterval is the time within which this process must send
// "WATCHDOG=1", or be restarted. Zero means that it has no watchdog:
// WATCHDOG_USEC is absent or empty, or WATCHDOG_PID names another process,
// from which this one inherited its environment. An absent or empty
// WATCHDOG_PID means that the interval is this process's own.
//
// A WATCHDOG_USEC that is not a whole number of microseconds above zero, or
// does not fit a time.Duration, is a WatchdogEnvError, whichever process it is
// meant for. So is a WATCHDOG_PID that is not a process id beside an interval.
func WatchdogInterval() (time.Duration, error) {
	value := os.Getenv(watchdogUsecEnv)
	if value == "" {
		return 0, nil
	}
	micros, err := strconv.ParseUint(value, 10, 64)
	if err != nil || micros == 0 || micros > math.MaxInt64/uint64(time.Microsecond) {
		return 0, &WatchdogEnvError{Name: watchdogUsecEnv, Value: value, Reason: "not a number of microseconds above zero that fits a duration"}
	}
	if value := os.Getenv(watchdogPidEnv); value != "" {
		pid, err := strconv.ParseUint(value, 10, 31)
		if err != nil || pid == 0 {
			return 0, &WatchdogEnvError{Name: watchdogPidEnv, Value: value, Reason: "not a process id"}
		}
		if int(pid) != os.Getpid() {
			return 0, nil
		}
	}
	return time.Duration(micros) * time.Microsecond, nil
}

// KeepAlive sends "WATCHDOG=1" at once and then three times in each watchdog
// interval, until ctx ends. It blocks, starts no goroutine, and returns nil
// when ctx ends; a send in progress then is finished first, which takes a
// second at most.
//
// It returns nil at once when there is nothing to report: this process has no
// watchdog (WatchdogInterval is zero), or NOTIFY_SOCKET is absent or empty.
// It returns the WatchdogEnvError of a malformed variable. A report that fails
// is tried again at the next one; when none has succeeded for a whole
// interval, KeepAlive returns the last NotifySendError.
//
// The reports say only that the process runs. A unit whose watchdog must also
// prove that its work proceeds sends "WATCHDOG=1" with Notify from that work
// and does not call KeepAlive.
func KeepAlive(ctx context.Context) error {
	interval, err := WatchdogInterval()
	if err != nil {
		return err
	}
	if interval == 0 || os.Getenv(notifySocketEnv) == "" {
		return nil
	}
	period := interval / reportsPerInterval
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	reported := time.Now()
	for ctx.Err() == nil {
		sent := time.Now()
		if err := notify("WATCHDOG=1", min(period, notifySendTimeout)); err == nil {
			reported = sent
		} else if time.Since(reported) >= interval {
			return err
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}
