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
	"context"
	"errors"
	"io"
	"os/exec"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// =============================================================================
// Tier 6: Container runtime input validation (no docker needed)
// =============================================================================

// newFakeContainerRuntime creates an ExecContainerRuntime with a fake binary
// name to exercise input-validation branches without requiring docker/podman.
// We build the struct directly to bypass the IsAvailable() check in the constructor.
func newFakeContainerRuntime(t *testing.T) *ExecContainerRuntime {
	t.Helper()
	return &ExecContainerRuntime{
		command: "/bin/sh", // something that exists but isn't a container runtime
		logger:  newContainerTestLogger(t),
	}
}

// TestExecContainerRuntime_EmptyInput checks that every runtime verb rejects
// an empty container ID or image with *container.InputValidationError before it execs.
func TestExecContainerRuntime_EmptyInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(ctx context.Context, rt *ExecContainerRuntime) error
	}{
		{
			name: "Stop",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Stop(ctx, "")
			},
		},
		{
			name: "Remove",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Remove(ctx, "")
			},
		},
		{
			name: "IsRunning",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.IsRunning(ctx, "")
				return err
			},
		},
		{
			name: "Pull",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				return rt.Pull(ctx, "")
			},
		},
		{
			name: "Logs",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.Logs(ctx, "")
				return err
			},
		},
		{
			name: "Run",
			call: func(ctx context.Context, rt *ExecContainerRuntime) error {
				_, err := rt.Run(ctx, &container.ContainerSpec{Image: ""})
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.call(context.Background(), newFakeContainerRuntime(t))
			var validErr *container.InputValidationError
			if !errors.As(err, &validErr) {
				t.Fatalf("expected *container.InputValidationError, got %T: %v", err, err)
			}
		})
	}
}

// =============================================================================
// Container Runtime: Stop/Remove/IsRunning/Pull/Run — non-empty args with /bin/false
// so exec.Command runs and hits the error branch
// =============================================================================

// newFalseBinaryRuntime constructs an ExecContainerRuntime that uses /bin/false
// as the container binary. Any exec will immediately fail with exit code 1,
// exercising the error-return paths without requiring Docker/Podman.
func newFalseBinaryRuntime(t *testing.T) *ExecContainerRuntime {
	t.Helper()
	return &ExecContainerRuntime{
		command: "/bin/false",
		logger:  newContainerTestLogger(t),
	}
}

func TestExecContainerRuntime_Stop_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Stop(context.Background(), "some-container-id")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Remove_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Remove(context.Background(), "some-container-id")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Pull_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	err := rt.Pull(context.Background(), "my-image:latest")
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestExecContainerRuntime_Run_CommandFails(t *testing.T) {
	t.Parallel()

	rt := newFalseBinaryRuntime(t)
	spec := &container.ContainerSpec{
		Image: "my-image:latest",
	}
	_, err := rt.Run(context.Background(), spec)
	if err == nil {
		t.Fatal("expected error from failing binary")
	}
}

func TestGenerateContainerID_Unique(t *testing.T) {
	t.Parallel()

	id1, err := generateContainerID()
	if err != nil {
		t.Fatalf("generateContainerID: %v", err)
	}
	id2, err := generateContainerID()
	if err != nil {
		t.Fatalf("generateContainerID second: %v", err)
	}
	if id1 == "" || id2 == "" {
		t.Error("generateContainerID returned empty string")
	}
	if id1 == id2 {
		t.Error("expected unique container IDs")
	}
}

// =============================================================================
// container_runtime — Logs with valid running process
// =============================================================================

func TestContainerRuntime_Logs_WithProcess(t *testing.T) {
	t.Parallel()

	// "ls logs fake-container-id" starts fine, so Logs hands back the stream;
	// ls then exits non-zero because neither path exists, which Close reports.
	rt := &ExecContainerRuntime{command: "ls", logger: newContainerTestLogger(t)}

	rc, err := rt.Logs(context.Background(), "fake-container-id")
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	var exitErr *exec.ExitError
	if err := rc.Close(); !errors.As(err, &exitErr) {
		t.Fatalf("expected *exec.ExitError from Close, got %T: %v", err, err)
	}
}

// =============================================================================
// container_runtime — NewExecContainerRuntime default (no args)
// =============================================================================

// The runtime this constructor detects must report itself available. The test
// is sequential because stubRuntimePATH sets PATH for the duration.
func TestNewExecContainerRuntime_Default(t *testing.T) {
	stubRuntimePATH(t, RuntimeDocker)

	rt, err := NewExecContainerRuntime(&containerTestLogger{t: t})
	if err != nil {
		t.Fatalf("NewExecContainerRuntime: %v", err)
	}
	if rt == nil {
		t.Fatal("expected non-nil runtime")
	}
	if !rt.IsAvailable() {
		t.Errorf("detected runtime %q must report itself available", rt.Command())
	}
}

// =============================================================================
// Container Runtime: NewExecContainerRuntimeWithCommand — validation
// =============================================================================

func TestNewExecContainerRuntimeWithCommand_EmptyCommand(t *testing.T) {
	t.Parallel()

	_, err := NewExecContainerRuntimeWithCommand("", newContainerTestLogger(t))
	if err == nil {
		t.Fatal("expected error for empty command")
	}
	var valErr *container.InputValidationError
	if !errors.As(err, &valErr) {
		t.Errorf("expected InputValidationError, got %T: %v", err, err)
	}
}

func TestNewExecContainerRuntimeWithCommand_InvalidBinary(t *testing.T) {
	t.Parallel()

	// A nonexistent binary should return ContainerRuntimeNotAvailableError.
	_, err := NewExecContainerRuntimeWithCommand("/nonexistent/binary/xyz", newContainerTestLogger(t))
	if err == nil {
		t.Fatal("expected error for non-existent binary")
	}
	var notAvailErr *container.ContainerRuntimeNotAvailableError
	if !errors.As(err, &notAvailErr) {
		t.Errorf("expected ContainerRuntimeNotAvailableError, got %T: %v", err, err)
	}
}

// =============================================================================
// container_runtime — cmdReadCloser Read/Close via direct construction
// =============================================================================

func TestCmdReadCloser_ReadAndClose(t *testing.T) {
	t.Parallel()

	// Start an echo process so we have a real pipe to read from.
	cmd := exec.Command("sh", "-c", "echo hello")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	rc := &cmdReadCloser{cmd: cmd, reader: stdout}

	// Read exercises the Read method.
	buf, readErr := io.ReadAll(rc)
	if readErr != nil {
		t.Fatalf("ReadAll: %v", readErr)
	}
	if len(buf) == 0 {
		t.Error("expected non-empty output from echo")
	}

	// Close exercises the Close method.
	if closeErr := rc.Close(); closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}
}

func TestCmdReadCloser_Close_Error(t *testing.T) {
	t.Parallel()

	// Use /bin/false so Wait() returns a non-zero exit error.
	cmd := exec.Command("/bin/false")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	rc := &cmdReadCloser{cmd: cmd, reader: stdout}

	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	// The pipe closes cleanly, so Close surfaces the non-zero exit from Wait.
	var exitErr *exec.ExitError
	if err := rc.Close(); !errors.As(err, &exitErr) {
		t.Fatalf("expected *exec.ExitError from Close, got %T: %v", err, err)
	}
}
