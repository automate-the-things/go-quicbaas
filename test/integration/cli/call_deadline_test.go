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

//go:build integration

package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRunWithDeadline(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("/bin/sh not available: %v", err)
	}

	t.Run("hung_call_returns_within_deadline", func(t *testing.T) {
		const limit = 1 * time.Second
		start := time.Now()
		// The background sleep keeps the stdout pipe open after sh is
		// killed; WaitDelay must still end the call.
		_, _, elapsed, err := runWithDeadline(limit, "/bin/sh", []string{"-c", "sleep 60 & sleep 60"}, nil, nil)
		wall := time.Since(start)

		if wall >= 20*time.Second {
			t.Fatalf("call returned after %s wall clock, want < 20s", wall)
		}
		if bound := limit + callKillGrace + callWaitDelay + 3*time.Second; elapsed >= bound {
			t.Fatalf("elapsed %s, want < %s", elapsed, bound)
		}
		var cte *CallTimeoutError
		if !errors.As(err, &cte) {
			t.Fatalf("err = %v (%T), want *CallTimeoutError", err, err)
		}
		msg := cte.Error()
		if !strings.Contains(msg, "sleep 60") || !strings.Contains(msg, "after") {
			t.Fatalf("error %q does not name the command and elapsed time", msg)
		}
		if cte.Elapsed < limit {
			t.Fatalf("Elapsed = %s, want >= %s", cte.Elapsed, limit)
		}
	})

	t.Run("fast_call_returns_output", func(t *testing.T) {
		stdout, _, elapsed, err := runWithDeadline(0, "/bin/sh", []string{"-c", "echo ok"}, nil, nil)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if stdout != "ok\n" {
			t.Fatalf("stdout = %q, want %q", stdout, "ok\n")
		}
		if elapsed >= 5*time.Second {
			t.Fatalf("elapsed %s, want < 5s", elapsed)
		}
	})

	t.Run("failing_call_is_not_a_timeout", func(t *testing.T) {
		_, _, _, err := runWithDeadline(0, "/bin/sh", []string{"-c", "exit 3"}, nil, nil)
		if err == nil {
			t.Fatal("err = nil, want the exit error")
		}
		var cte *CallTimeoutError
		if errors.As(err, &cte) {
			t.Fatalf("err = %v, want a non-timeout error", err)
		}
	})
}
