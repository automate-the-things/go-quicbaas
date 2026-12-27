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

package poll

import (
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// recorder is a testing.TB that records Fatalf instead of stopping the
// goroutine, so Until's failure path can be asserted.
type recorder struct {
	testing.TB
	failed string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
}

func TestWait_TrueImmediatelyEvaluatesOnce(t *testing.T) {
	var calls atomic.Int32
	ok := Wait(time.Hour, func() bool { calls.Add(1); return true })
	if !ok || calls.Load() != 1 {
		t.Fatalf("Wait = %v after %d calls, want true after 1", ok, calls.Load())
	}
}

func TestWait_SeesBackgroundWork(t *testing.T) {
	var done atomic.Bool
	go func() { done.Store(true) }()
	if !Wait(10*time.Second, done.Load) {
		t.Fatal("Wait did not observe the goroutine's store")
	}
}

func TestWait_FalseAfterBoundAndChecksAtDeadline(t *testing.T) {
	var calls atomic.Int32
	var last atomic.Int64
	start := time.Now()
	ok := Wait(30*time.Millisecond, func() bool {
		calls.Add(1)
		last.Store(int64(time.Since(start)))
		return false
	})
	elapsed := time.Since(start)
	if ok {
		t.Fatal("Wait = true for a condition that never holds")
	}
	if elapsed < 30*time.Millisecond {
		t.Fatalf("Wait returned after %v, before its 30ms bound", elapsed)
	}
	if at := time.Duration(last.Load()); at < 30*time.Millisecond {
		t.Fatalf("last evaluation at %v, want at or after the 30ms bound", at)
	}
}

// The first evaluation returns false only after the deadline has passed,
// as when the goroutine is descheduled after cond starts. The work it waits
// for is done by then, so Wait must evaluate again, not report a timeout.
func TestWait_EvaluatesAgainWhenTheDeadlinePassesDuringAnEvaluation(t *testing.T) {
	const bound = 20 * time.Millisecond
	var calls atomic.Int32
	ok := Wait(bound, func() bool {
		if calls.Add(1) > 1 {
			return true
		}
		// Wait set its deadline before this call, so it is at most
		// first+bound; spinning to first+bound passes it without a sleep.
		first := time.Now()
		for time.Since(first) < bound {
			runtime.Gosched()
		}
		return false
	})
	if !ok || calls.Load() != 2 {
		t.Fatalf("Wait = %v after %d calls, want true after 2: an evaluation that began before the deadline is not the deadline evaluation", ok, calls.Load())
	}
}

func TestWait_ZeroTimeoutEvaluatesOnce(t *testing.T) {
	var calls atomic.Int32
	if Wait(0, func() bool { calls.Add(1); return false }) {
		t.Fatal("Wait = true for a false condition")
	}
	if calls.Load() != 1 {
		t.Fatalf("cond evaluated %d times, want 1", calls.Load())
	}
}

func TestUntil_PassesWhenConditionHolds(t *testing.T) {
	r := &recorder{TB: t}
	Until(r, time.Second, func() bool { return true }, "never shown")
	if r.failed != "" {
		t.Fatalf("Until failed a held condition: %s", r.failed)
	}
}

func TestUntil_FailsWithDescription(t *testing.T) {
	r := &recorder{TB: t}
	Until(r, 10*time.Millisecond, func() bool { return false }, "%d events delivered", 3)
	if !strings.Contains(r.failed, "3 events delivered") || !strings.Contains(r.failed, "10ms") {
		t.Fatalf("failure message = %q, want the bound and the description", r.failed)
	}
}

func TestUntil_FailsWithoutDescription(t *testing.T) {
	r := &recorder{TB: t}
	Until(r, 0, func() bool { return false })
	if !strings.Contains(r.failed, "(no description)") {
		t.Fatalf("failure message = %q", r.failed)
	}
}

func TestDescribe_NonStringFirstArgument(t *testing.T) {
	if got := describe([]any{42, "x"}); got != fmt.Sprint(42, "x") {
		t.Fatalf("describe = %q", got)
	}
}
