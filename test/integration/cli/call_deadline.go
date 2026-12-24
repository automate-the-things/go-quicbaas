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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// defaultCallTimeout is the deadline of a CLI call whose CommandDef sets no
// Timeout.
const defaultCallTimeout = 30 * time.Second

// callKillGrace is how long past its deadline a CLI call may run before it is
// killed, so the CLI gets the chance to emit its own clean timeout error
// rather than being SIGKILLed mid-write.
const callKillGrace = 5 * time.Second

// callWaitDelay bounds how long Run keeps waiting for the output pipes to
// close after the process is killed. Without it, a grandchild that still
// holds a pipe keeps the call blocked with no limit.
const callWaitDelay = 5 * time.Second

// CallTimeoutError reports a CLI call that ran past its deadline and was
// killed. It names the command and how long the call ran.
type CallTimeoutError struct {
	Command string
	Limit   time.Duration
	Elapsed time.Duration
}

// Error implements error.
func (e *CallTimeoutError) Error() string {
	return fmt.Sprintf("cli call exceeded its %s deadline after %s: %s",
		e.Limit, e.Elapsed.Round(time.Millisecond), e.Command)
}

// runWithDeadline runs binary with args, killing it at limit+callKillGrace
// and giving up on its output pipes callWaitDelay after that. A limit of 0
// means defaultCallTimeout. env is passed through unchanged (nil keeps the
// parent's environment); stdin may be nil. A call that ran past its deadline
// returns a *CallTimeoutError; any other failure returns the error from Run
// unchanged.
func runWithDeadline(limit time.Duration, binary string, args, env []string, stdin io.Reader) (stdout, stderr string, elapsed time.Duration, err error) {
	if limit == 0 {
		limit = defaultCallTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit+callKillGrace)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, args...) // #nosec G204 - args produced by the test
	cmd.WaitDelay = callWaitDelay
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	start := time.Now()
	err = cmd.Run()
	elapsed = time.Since(start)

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = &CallTimeoutError{
			Command: strings.Join(append([]string{binary}, args...), " "),
			Limit:   limit,
			Elapsed: elapsed,
		}
	}
	return outBuf.String(), errBuf.String(), elapsed, err
}
