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

package execruntime

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// Exec runs one command inside a container that is already running.
//
// It shells out to "<runtime> exec". The command's exit status is REPORTED,
// not raised: a returned error means the command could not be run — no such
// container, the runtime refused, the context ended — and a returned result
// means it ran, whatever it exited with.
func (r *ExecContainerRuntime) Exec(ctx context.Context, containerID string, spec *container.ExecSpec) (*container.ExecResult, error) {
	if containerID == "" {
		return nil, &container.InputValidationError{Field: "containerID", Message: "cannot be empty"}
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}

	// The environment travels in a private 0600 file, never in argv. The exec
	// process reads it while it parses its command line, so the file is
	// released as soon as cmd.Run returns.
	envFile, envErr := writeContainerEnvFile(spec.Env)
	if envErr != nil {
		return nil, envErr
	}
	if envFile.Cleanup != nil {
		defer envFile.Cleanup()
	}

	args := buildExecArgs(containerID, spec, envFile.Path)
	r.logger.Debugf("container exec: %s %s", r.command, redactRunArgs(args))

	cmd := exec.CommandContext(ctx, r.command, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if len(spec.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(spec.Stdin)
	}

	runErr := cmd.Run()
	result := &container.ExecResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if runErr == nil {
		return result, nil
	}

	// A cancelled context kills the process, and the ExitError that produces
	// says nothing about the command. Report the cancellation, not a exit
	// status the command never chose.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, &container.ContainerExecError{ContainerID: containerID, Cause: ctxErr}
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		trimmed := strings.TrimSpace(result.Stderr)
		if isNotFoundOutput(trimmed) {
			return nil, &container.ContainerNotFoundError{ContainerID: containerID}
		}
		if refusal, stopped := notRunningRefusal(result); stopped {
			return nil, &container.ContainerNotRunningError{ContainerID: containerID, Message: refusal}
		}
		// A negative code means the process was signalled rather than
		// exiting; there is no status to report and it is not the command's
		// answer.
		if code := exitErr.ExitCode(); code >= 0 {
			result.ExitCode = code
			return result, nil
		}
		// The runtime ran and died. Its stderr is the evidence, and it stays
		// on the field rather than in the message.
		return nil, &container.ContainerExecError{
			ContainerID: containerID,
			Cause:       &CommandError{Command: r.command, Op: "exec", Output: trimmed},
		}
	}

	// THE RUNTIME NEVER STARTED — ENOENT, EACCES, ETXTBSY. There is no stderr
	// to carry and the OS error IS the diagnosis, so it is the cause: an
	// operator gets "no such file or directory" instead of a bare "exec
	// failed", and errors.Is against fs.ErrNotExist works.
	return nil, &container.ContainerExecError{ContainerID: containerID, Cause: runErr}
}

// notRunningPrefixes pair the line a runtime begins its refusal to exec into a
// stopped container with the words that make it that refusal: docker's daemon,
// the OCI runtime docker hands the exec to, and podman.
var notRunningPrefixes = []struct{ prefix, says string }{
	{"error response from daemon: container ", " is not running"},
	{"oci runtime exec failed: ", "cannot exec in a stopped container"},
	{"error: ", "container state improper"},
}

// notRunningRefusal reports whether an exec's output is the runtime refusing
// to start the command because the container has stopped, and answers the
// runtime's refusal line.
//
// IT IS MATCHED STRICTLY, for the reason isNotFoundOutput spells out: stderr
// is mostly the COMMAND's, and a test suite that drives docker can print these
// very words about a container of its own. A refusal is the FIRST thing on
// stderr and nothing is on stdout, because no process ran to write either; a
// command that said anything before these words ran.
func notRunningRefusal(result *container.ExecResult) (string, bool) {
	if strings.TrimSpace(result.Stdout) != "" {
		return "", false
	}
	first, _, _ := strings.Cut(strings.TrimSpace(result.Stderr), "\n")
	first = strings.TrimSpace(first)
	lower := strings.ToLower(first)
	for _, shape := range notRunningPrefixes {
		if strings.HasPrefix(lower, shape.prefix) && strings.Contains(lower, shape.says) {
			return first, true
		}
	}
	return "", false
}

// buildExecArgs constructs the argument list for a docker/podman exec.
// envFile is referenced by path; no environment VALUE is ever placed in the
// argument vector.
func buildExecArgs(containerID string, spec *container.ExecSpec, envFile string) []string {
	args := make([]string, 0, 8+len(spec.Cmd))
	args = append(args, "exec")
	if len(spec.Stdin) > 0 {
		args = append(args, "-i")
	}
	if spec.WorkDir != "" {
		args = append(args, "--workdir", spec.WorkDir)
	}
	if envFile != "" {
		args = append(args, envFileFlag, envFile)
	}
	args = append(args, containerID)
	return append(args, spec.Cmd...)
}
