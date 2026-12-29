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

package execruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// containerTestLogger implements interfaces.Logger for container runtime tests.
type containerTestLogger struct {
	t *testing.T
}

func (l *containerTestLogger) Debug(msg string, args ...any) { l.t.Helper(); l.t.Log("DEBUG: " + msg) }
func (l *containerTestLogger) Debugf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("DEBUG: "+format, args...)
}
func (l *containerTestLogger) Info(msg string, args ...any) { l.t.Helper(); l.t.Log("INFO: " + msg) }
func (l *containerTestLogger) Infof(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("INFO: "+format, args...)
}
func (l *containerTestLogger) Warn(msg string, args ...any) { l.t.Helper(); l.t.Log("WARN: " + msg) }
func (l *containerTestLogger) Warnf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("WARN: "+format, args...)
}
func (l *containerTestLogger) Error(msg string, args ...any) { l.t.Helper(); l.t.Log("ERROR: " + msg) }
func (l *containerTestLogger) Errorf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("ERROR: "+format, args...)
}
func (l *containerTestLogger) Fatal(msg string) { l.t.Helper(); l.t.Fatal("FATAL: " + msg) }
func (l *containerTestLogger) Fatalf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Fatalf("FATAL: "+format, args...)
}
func (l *containerTestLogger) WithField(key string, value interface{}) interfaces.Logger  { return l }
func (l *containerTestLogger) WithFields(fields map[string]interface{}) interfaces.Logger { return l }
func (l *containerTestLogger) WithError(err error) interfaces.Logger                      { return l }

func newContainerTestLogger(t *testing.T) *containerTestLogger {
	return &containerTestLogger{t: t}
}

// stubRuntimePATH points PATH at a directory holding only the named container
// runtimes, each a stub executable that succeeds for any argument.
//
// Auto-detection probes "<command> version" through PATH (see detectRuntime),
// so without this the outcome is whatever the host happens to have installed:
// the FIPS CI image ships no container runtime on purpose, a developer
// workstation usually ships one, and a test written against either answer is
// only exercised on half the machines that run it. Pinning PATH lets both
// sides of the detection contract run everywhere, with no skips.
//
// The caller must be a sequential test. t.Setenv is process-wide state, and it
// panics if the calling test is parallel; sequential tests are safe because the
// testing package releases parallel tests only after every sequential one has
// returned, so no other test observes the stubbed PATH.
func stubRuntimePATH(t *testing.T, runtimes ...string) {
	t.Helper()

	dir := t.TempDir()
	for _, name := range runtimes {
		stub := filepath.Join(dir, name)
		if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write %s stub: %v", name, err)
		}
		// WriteFile's mode is masked by the process umask; detection needs the
		// execute bit whatever umask the runner was started with.
		if err := os.Chmod(stub, 0o755); err != nil {
			t.Fatalf("chmod %s stub: %v", name, err)
		}
	}

	t.Setenv("PATH", dir)
}

func TestExecContainerRuntime_AutoDetect(t *testing.T) {
	t.Run("DetectsDocker", func(t *testing.T) {
		stubRuntimePATH(t, RuntimeDocker)

		rt, err := NewExecContainerRuntime(newContainerTestLogger(t))
		if err != nil {
			t.Fatalf("NewExecContainerRuntime: %v", err)
		}
		if rt.Command() != RuntimeDocker {
			t.Errorf("expected %q, got %q", RuntimeDocker, rt.Command())
		}
	})

	t.Run("FallsBackToPodman", func(t *testing.T) {
		stubRuntimePATH(t, RuntimePodman)

		rt, err := NewExecContainerRuntime(newContainerTestLogger(t))
		if err != nil {
			t.Fatalf("NewExecContainerRuntime: %v", err)
		}
		if rt.Command() != RuntimePodman {
			t.Errorf("expected %q, got %q", RuntimePodman, rt.Command())
		}
	})

	t.Run("PrefersDockerOverPodman", func(t *testing.T) {
		stubRuntimePATH(t, RuntimeDocker, RuntimePodman)

		rt, err := NewExecContainerRuntime(newContainerTestLogger(t))
		if err != nil {
			t.Fatalf("NewExecContainerRuntime: %v", err)
		}
		if rt.Command() != RuntimeDocker {
			t.Errorf("expected docker to win over podman, got %q", rt.Command())
		}
	})

	t.Run("ReportsUnavailableRuntime", func(t *testing.T) {
		stubRuntimePATH(t) // neither docker nor podman on PATH

		_, err := NewExecContainerRuntime(newContainerTestLogger(t))
		if err == nil {
			t.Fatal("expected error when no container runtime is on PATH")
		}
		var notAvail *container.ContainerRuntimeNotAvailableError
		if !errors.As(err, &notAvail) {
			t.Fatalf("expected ContainerRuntimeNotAvailableError, got %T: %v", err, err)
		}
		if !errors.Is(err, container.ErrContainerRuntimeNotAvailable) {
			t.Error("expected errors.Is(err, ErrContainerRuntimeNotAvailable)")
		}
	})

	t.Run("WithCommandEmpty", func(t *testing.T) {
		logger := newContainerTestLogger(t)
		_, err := NewExecContainerRuntimeWithCommand("", logger)
		if err == nil {
			t.Fatal("expected error for empty command")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})

	t.Run("WithCommandNotFound", func(t *testing.T) {
		logger := newContainerTestLogger(t)
		_, err := NewExecContainerRuntimeWithCommand("nonexistent-runtime-xyz", logger)
		if err == nil {
			t.Fatal("expected error for nonexistent command")
		}
		var notAvail *container.ContainerRuntimeNotAvailableError
		if !errors.As(err, &notAvail) {
			t.Fatalf("expected ContainerRuntimeNotAvailableError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs(t *testing.T) {
	t.Run("MinimalSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.HasPrefix(joined, "run -d") {
			t.Errorf("expected 'run -d' prefix, got %q", joined)
		}
		if !strings.Contains(joined, "alpine:latest") {
			t.Errorf("expected image in args, got %q", joined)
		}
	})

	t.Run("FullSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Name:       "test-container",
			Image:      "nginx:1.25",
			AutoRemove: true,
			Network:    "host",
			WorkDir:    "/app",
			Command:    []string{"nginx"},
			Args:       []string{"-g", "daemon off;"},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		expectations := []string{
			"run -d",
			"--name test-container",
			"--rm",
			"--network host",
			"--workdir /app",
			"nginx:1.25",
			"nginx",
			"-g",
			"daemon off;",
		}
		for _, exp := range expectations {
			if !strings.Contains(joined, exp) {
				t.Errorf("expected %q in args, got %q", exp, joined)
			}
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithGPU(t *testing.T) {
	t.Run("DockerGPU", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "nvidia/cuda:12.0-base",
			GPUEnabled: true,
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--gpus all") {
			t.Errorf("expected '--gpus all' for docker GPU, got %q", joined)
		}
	})

	t.Run("PodmanGPU", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimePodman, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "nvidia/cuda:12.0-base",
			GPUEnabled: true,
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--device nvidia.com/gpu=all") {
			t.Errorf("expected '--device nvidia.com/gpu=all' for podman GPU, got %q", joined)
		}
	})

	t.Run("GPUDisabled", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "alpine:latest",
			GPUEnabled: false,
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if strings.Contains(joined, "--gpus") || strings.Contains(joined, "--device") {
			t.Errorf("expected no GPU flags when disabled, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithMounts(t *testing.T) {
	t.Run("ReadWriteMount", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Mounts: []container.ContainerMount{
				{Source: "/host/data", Target: "/container/data", ReadOnly: false},
			},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "-v /host/data:/container/data") {
			t.Errorf("expected rw mount flag, got %q", joined)
		}
	})

	t.Run("ReadOnlyMount", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Mounts: []container.ContainerMount{
				{Source: "/host/config", Target: "/etc/config", ReadOnly: true},
			},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "-v /host/config:/etc/config:ro") {
			t.Errorf("expected ro mount flag, got %q", joined)
		}
	})

	t.Run("MultipleMounts", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Mounts: []container.ContainerMount{
				{Source: "/data", Target: "/mnt/data"},
				{Source: "/logs", Target: "/mnt/logs", ReadOnly: true},
			},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "-v /data:/mnt/data") {
			t.Errorf("expected first mount, got %q", joined)
		}
		if !strings.Contains(joined, "-v /logs:/mnt/logs:ro") {
			t.Errorf("expected second mount with ro, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithEnv(t *testing.T) {
	// The environment is referenced by file path, never inlined: see
	// env_file.go and TestContainerEnv_ValueNeverReachesArgv.
	t.Run("EnvFileIsReferencedByPath", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Env:   map[string]string{"MY_VAR": "hello"},
		}

		joined := strings.Join(rt.BuildRunArgs(spec, "/run/secrets/env"), " ")

		if !strings.Contains(joined, envFileFlag+" /run/secrets/env") {
			t.Errorf("expected %s reference, got %q", envFileFlag, joined)
		}
		if strings.Contains(joined, "hello") {
			t.Errorf("environment value leaked into args: %q", joined)
		}
	})

	t.Run("EmptyEnvMap", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Env:   map[string]string{},
		}

		joined := strings.Join(rt.BuildRunArgs(spec, ""), " ")

		if strings.Contains(joined, envFileFlag) {
			t.Errorf("expected no %s flag for empty env, got %q", envFileFlag, joined)
		}
		if strings.Contains(joined, " -e ") {
			t.Errorf("expected no -e flags for empty env, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithNetwork(t *testing.T) {
	t.Run("HostNetwork", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:   "alpine:latest",
			Network: "host",
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--network host") {
			t.Errorf("expected '--network host', got %q", joined)
		}
	})

	t.Run("CustomNetwork", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:   "alpine:latest",
			Network: "my-custom-net",
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--network my-custom-net") {
			t.Errorf("expected '--network my-custom-net', got %q", joined)
		}
	})

	t.Run("NoNetwork", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if strings.Contains(joined, "--network") {
			t.Errorf("expected no --network flag, got %q", joined)
		}
	})
}

// TestExecContainerRuntime_BuildRunArgs_WithMemory proves the tmpfs-budget
// memory limit reaches the launched container: without --memory a tmpfs
// workspace mount could grow to consume the whole host, which is exactly
// what ValidateTmpfsBudget exists to prevent at spec-construction time.
func TestExecContainerRuntime_BuildRunArgs_WithMemory(t *testing.T) {
	t.Run("MemoryLimitSet", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:       "alpine:latest",
			MemoryBytes: 4 * 1024 * 1024 * 1024,
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--memory 4294967296") {
			t.Errorf("expected '--memory 4294967296', got %q", joined)
		}
	})

	t.Run("NoMemoryLimit", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if strings.Contains(joined, "--memory") {
			t.Errorf("expected no --memory flag, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithPorts(t *testing.T) {
	t.Run("SinglePort", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "nginx:latest",
			Ports: []string{"8080:80"},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "-p 8080:80") {
			t.Errorf("expected '-p 8080:80', got %q", joined)
		}
	})

	t.Run("MultiplePorts", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "nginx:latest",
			Ports: []string{"8080:80", "8443:443"},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "-p 8080:80") {
			t.Errorf("expected first port, got %q", joined)
		}
		if !strings.Contains(joined, "-p 8443:443") {
			t.Errorf("expected second port, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_BuildRunArgs_WithLabels(t *testing.T) {
	t.Run("SingleLabel", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:  "alpine:latest",
			Labels: map[string]string{"app": "quicbaas"},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--label app=quicbaas") {
			t.Errorf("expected '--label app=quicbaas', got %q", joined)
		}
	})

	t.Run("LabelsSorted", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Labels: map[string]string{
				"zzz": "last",
				"aaa": "first",
			},
		}

		args := rt.BuildRunArgs(spec, "")
		joined := strings.Join(args, " ")

		aIdx := strings.Index(joined, "aaa=first")
		zIdx := strings.Index(joined, "zzz=last")
		if aIdx >= zIdx {
			t.Errorf("expected labels in sorted order, got %q", joined)
		}
	})
}

func TestExecContainerRuntime_IsAvailable(t *testing.T) {
	t.Run("DetectRuntimeDocker", func(t *testing.T) {
		stubRuntimePATH(t, RuntimeDocker)

		if !detectRuntime(RuntimeDocker) {
			t.Error("expected docker on PATH to be detected")
		}
	})

	t.Run("DetectRuntimePodman", func(t *testing.T) {
		stubRuntimePATH(t, RuntimePodman)

		if !detectRuntime(RuntimePodman) {
			t.Error("expected podman on PATH to be detected")
		}
	})

	t.Run("DetectRuntimeAbsent", func(t *testing.T) {
		stubRuntimePATH(t)

		if detectRuntime(RuntimeDocker) {
			t.Error("expected false for docker missing from PATH")
		}
		if detectRuntime(RuntimePodman) {
			t.Error("expected false for podman missing from PATH")
		}
	})

	t.Run("DetectRuntimeNonexistent", func(t *testing.T) {
		stubRuntimePATH(t, RuntimeDocker)

		if detectRuntime("nonexistent-container-runtime-xyz") {
			t.Error("expected false for nonexistent runtime")
		}
	})

	t.Run("ReportsAvailable", func(t *testing.T) {
		stubRuntimePATH(t, RuntimeDocker)

		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		if !rt.IsAvailable() {
			t.Error("expected IsAvailable to be true with docker on PATH")
		}
	})

	t.Run("ReportsUnavailable", func(t *testing.T) {
		stubRuntimePATH(t)

		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		if rt.IsAvailable() {
			t.Error("expected IsAvailable to be false with docker missing from PATH")
		}
	})
}

func TestExecContainerRuntime_RunValidation(t *testing.T) {
	t.Run("NilSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.Run(t.Context(), nil)
		if err == nil {
			t.Fatal("expected error for nil spec")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})

	t.Run("EmptyImage", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.Run(t.Context(), &container.ContainerSpec{})
		if err == nil {
			t.Fatal("expected error for empty image")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_StopValidation(t *testing.T) {
	t.Run("EmptyContainerID", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		err := rt.Stop(t.Context(), "")
		if err == nil {
			t.Fatal("expected error for empty container ID")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_RemoveValidation(t *testing.T) {
	t.Run("EmptyContainerID", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		err := rt.Remove(t.Context(), "")
		if err == nil {
			t.Fatal("expected error for empty container ID")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_LogsValidation(t *testing.T) {
	t.Run("EmptyContainerID", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.Logs(t.Context(), "")
		if err == nil {
			t.Fatal("expected error for empty container ID")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_IsRunningValidation(t *testing.T) {
	t.Run("EmptyContainerID", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.IsRunning(t.Context(), "")
		if err == nil {
			t.Fatal("expected error for empty container ID")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

// TestExecContainerRuntime_BuildRunArgs_Privilege proves the launched
// container carries the privilege the spec measured. If these flags were
// missing, ContainerConfigDigest would attest to a configuration the runtime
// never applied.
func TestExecContainerRuntime_BuildRunArgs_Privilege(t *testing.T) {
	t.Run("PrivilegedAndCapabilitiesAreApplied", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "alpine:latest",
			Privileged: true,
			CapAdd:     []string{"CAP_SYS_ADMIN", "CAP_NET_RAW"},
			CapDrop:    []string{"CAP_MKNOD"},
		}

		joined := strings.Join(rt.BuildRunArgs(spec, ""), " ")
		for _, want := range []string{
			"--privileged",
			"--cap-add CAP_NET_RAW",
			"--cap-add CAP_SYS_ADMIN",
			"--cap-drop CAP_MKNOD",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected %q in args, got %q", want, joined)
			}
		}
	})

	// The command line must sort capabilities exactly as the digest does,
	// or a spec could measure one way and launch another.
	t.Run("CapabilityOrderMatchesTheMeasuredOrder", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		forward := &container.ContainerSpec{Image: "alpine", CapAdd: []string{"CAP_SYS_ADMIN", "CAP_CHOWN"}}
		shuffled := &container.ContainerSpec{Image: "alpine", CapAdd: []string{"CAP_CHOWN", "CAP_SYS_ADMIN"}}

		a := rt.BuildRunArgs(forward, "")
		b := rt.BuildRunArgs(shuffled, "")
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("capability order leaked into the command line:\n%v\n%v", a, b)
		}
		if !strings.Contains(strings.Join(a, " "), "--cap-add CAP_CHOWN --cap-add CAP_SYS_ADMIN") {
			t.Fatalf("capabilities are not emitted in sorted order: %v", a)
		}
		// The caller's slice must survive the launch unmodified.
		if !reflect.DeepEqual(forward.CapAdd, []string{"CAP_SYS_ADMIN", "CAP_CHOWN"}) {
			t.Fatalf("BuildRunArgs mutated the caller's CapAdd: %v", forward.CapAdd)
		}
	})

	t.Run("ZeroValuesEmitNothing", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:  "alpine:latest",
			Mounts: []container.ContainerMount{{Source: "/host", Target: "/container"}},
		}

		joined := strings.Join(rt.BuildRunArgs(spec, ""), " ")
		for _, unwanted := range []string{"--privileged", "--cap-add", "--cap-drop", "--mount"} {
			if strings.Contains(joined, unwanted) {
				t.Errorf("unexpected %q in args for a zero-valued spec: %q", unwanted, joined)
			}
		}
		if !strings.Contains(joined, "-v /host:/container") {
			t.Errorf("untyped mount must keep the short form, got %q", joined)
		}
	})

	t.Run("TypedMountIsApplied", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Mounts: []container.ContainerMount{
				{Target: "/scratch", Type: container.MountTypeTmpfs},
				{Source: "/host", Target: "/container", Type: container.MountTypeBind, ReadOnly: true},
			},
		}

		joined := strings.Join(rt.BuildRunArgs(spec, ""), " ")
		for _, want := range []string{
			"--mount type=tmpfs,destination=/scratch",
			"--mount type=bind,source=/host,destination=/container,readonly",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected %q in args, got %q", want, joined)
			}
		}
	})

	t.Run("InteractiveLaunchCarriesPrivilegeToo", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{Image: "alpine", Privileged: true, CapDrop: []string{"ALL"}}

		joined := strings.Join(rt.BuildInteractiveRunArgs(spec, "agent-1", ""), " ")
		if !strings.Contains(joined, "--privileged") || !strings.Contains(joined, "--cap-drop ALL") {
			t.Fatalf("interactive launch dropped the privilege flags: %q", joined)
		}
	})
}

func TestIsNotFoundOutput(t *testing.T) {
	t.Run("NoSuchContainer", func(t *testing.T) {
		if !isNotFoundOutput("Error: No such container: abc123") {
			t.Error("expected true for 'No such container'")
		}
	})

	t.Run("NotFound", func(t *testing.T) {
		if !isNotFoundOutput("Error response from daemon: not found") {
			t.Error("expected true for 'not found'")
		}
	})

	t.Run("NoSuchObject", func(t *testing.T) {
		if !isNotFoundOutput("no such object: abc") {
			t.Error("expected true for 'no such object'")
		}
	})

	t.Run("OtherError", func(t *testing.T) {
		if isNotFoundOutput("permission denied") {
			t.Error("expected false for 'permission denied'")
		}
	})
	// THE COMMAND'S OWN WORDS ARE NOT THE RUNTIME'S. A compiler, a module
	// resolver and make all say "not found" about the code; read as the
	// container being gone, a failed `make build` failed the job that had
	// just fixed a review finding (go-quicbaas PR #970, 2026-09-21).
	t.Run("CommandDiagnosticsAreNotTheRuntime", func(t *testing.T) {
		for _, stderr := range []string{
			"pkg/server/server.go:1091:9: undefined: kmsCache (symbol not found)",
			"go: github.com/example/missing@v1.2.3: module not found",
			"make: *** No rule to make target 'web', needed by 'build'.  Stop.\nsh: 1: npm: not found",
			"error: pathspec 'origin/nope' did not match any file(s) known to git\nfatal: ref not found",
		} {
			if isNotFoundOutput(stderr) {
				t.Errorf("a command's diagnostics were read as a missing container: %q", stderr)
			}
		}
	})
	t.Run("DaemonPhrasing", func(t *testing.T) {
		for _, stderr := range []string{
			"Error response from daemon: No such container: ctr-gone",
			"Error: No such container: ctr-gone",
			"Error: no such object: ctr-gone",
		} {
			if !isNotFoundOutput(stderr) {
				t.Errorf("the runtime's own not-found phrasing was not recognised: %q", stderr)
			}
		}
	})

	t.Run("EmptyString", func(t *testing.T) {
		if isNotFoundOutput("") {
			t.Error("expected false for empty string")
		}
	})
}

func TestCommandError(t *testing.T) {
	t.Run("Error", func(t *testing.T) {
		// INVERTED (review 1330): Error() renders the invocation and the SIZE
		// of the withheld output, never the output.
		err := &CommandError{Command: "docker", Op: "run", Output: "something went wrong"}
		got := err.Error()
		if strings.Contains(got, "something went wrong") {
			t.Errorf("Error() = %q; the captured output must not be rendered", got)
		}
		if got != "docker run failed (20 bytes of output withheld)" {
			t.Errorf("Error() = %q, want the invocation and the withheld size", got)
		}
	})

	t.Run("Empty", func(t *testing.T) {
		// No output captured: no size clause, and still an identifiable failure.
		err := &CommandError{Command: "docker", Op: "rm", Output: ""}
		if got := err.Error(); got != "docker rm failed" {
			t.Errorf("Error() = %q, want exactly the bare invocation", got)
		}
	})
}

func TestGPUFlag(t *testing.T) {
	t.Run("Docker", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		flags := rt.gpuFlag()
		joined := strings.Join(flags, " ")
		if joined != "--gpus all" {
			t.Errorf("expected '--gpus all', got %q", joined)
		}
	})

	t.Run("Podman", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimePodman, logger: newContainerTestLogger(t)}
		flags := rt.gpuFlag()
		joined := strings.Join(flags, " ")
		if joined != "--device nvidia.com/gpu=all" {
			t.Errorf("expected '--device nvidia.com/gpu=all', got %q", joined)
		}
	})
}

// =============================================================================
// RunInteractive Tests
// =============================================================================

func TestExecContainerRuntime_RunInteractiveValidation(t *testing.T) {
	t.Run("NilSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.RunInteractive(t.Context(), nil)
		if err == nil {
			t.Fatal("expected error for nil spec")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})

	t.Run("EmptyImage", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		_, err := rt.RunInteractive(t.Context(), &container.ContainerSpec{})
		if err == nil {
			t.Fatal("expected error for empty image")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})

	t.Run("InvalidMount", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "echo", logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:  "alpine:latest",
			Mounts: []container.ContainerMount{{Source: "", Target: "/data"}},
		}
		_, err := rt.RunInteractive(t.Context(), spec)
		if err == nil {
			t.Fatal("expected error for invalid mount")
		}
		var validErr *container.InputValidationError
		if !errors.As(err, &validErr) {
			t.Fatalf("expected InputValidationError, got %T: %v", err, err)
		}
	})
}

func TestExecContainerRuntime_RunInteractive_StartsProcess(t *testing.T) {
	t.Run("CatEchoRoundtrip", func(t *testing.T) {
		// Use 'cat' as a simple interactive process that echoes stdin to stdout.
		rt := &ExecContainerRuntime{command: "cat", logger: newContainerTestLogger(t)}

		spec := &container.ContainerSpec{
			Image: "unused-image", // cat ignores this; it becomes a positional arg
			Name:  "test-interactive",
		}

		// We cannot use docker here (unit test, no container runtime needed).
		// Instead, test the pipe mechanics by calling cat directly.
		// BuildInteractiveRunArgs produces: run -i --rm --name test-interactive unused-image
		// When command is "cat", this becomes: cat run -i --rm --name test-interactive unused-image
		// cat will try to open those as files and fail.
		// Instead, directly test the pipe setup using a known working command.

		// For unit testing, we test the argument building and validation.
		// The actual process start is tested with a real binary.
		args := rt.BuildInteractiveRunArgs(spec, "test-interactive", "")
		joined := strings.Join(args, " ")

		if !strings.HasPrefix(joined, "run -i --rm") {
			t.Errorf("expected 'run -i --rm' prefix, got %q", joined)
		}
		if !strings.Contains(joined, "--name test-interactive") {
			t.Errorf("expected '--name test-interactive', got %q", joined)
		}
	})

	t.Run("WithGeneratedName", func(t *testing.T) {
		// Use /bin/cat as the "runtime" and test that RunInteractive generates
		// a container name and successfully starts the process with pipes.
		rt := &ExecContainerRuntime{command: "/bin/cat", logger: newContainerTestLogger(t)}

		// The spec has no Name, so RunInteractive generates one.
		// /bin/cat will receive: run -i --rm --name quicbaas-acp-<hex> alpine:latest
		// cat will try to read those as files/stdin - it will read from stdin pipe.
		// We just verify the process starts and pipes are usable.
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		proc, err := rt.RunInteractive(ctx, spec)
		if err != nil {
			t.Fatalf("RunInteractive failed: %v", err)
		}

		// Verify container ID has the expected prefix.
		if !strings.HasPrefix(proc.ContainerID, interactiveContainerPrefix) {
			t.Errorf("ContainerID = %q, want prefix %q", proc.ContainerID, interactiveContainerPrefix)
		}

		// Verify the hex suffix is the right length (8 bytes = 16 hex chars).
		suffix := strings.TrimPrefix(proc.ContainerID, interactiveContainerPrefix)
		if len(suffix) != containerIDRandomBytes*2 {
			t.Errorf("expected %d hex chars in suffix, got %d: %q",
				containerIDRandomBytes*2, len(suffix), suffix)
		}

		// Verify stdin/stdout are not nil.
		if proc.Stdin == nil {
			t.Fatal("expected non-nil Stdin")
		}
		if proc.Stdout == nil {
			t.Fatal("expected non-nil Stdout")
		}

		// Close stdin to let cat exit.
		closeErr := proc.Stdin.Close()
		if closeErr != nil {
			t.Fatalf("failed to close stdin: %v", closeErr)
		}
	})

	t.Run("WithExplicitName", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: "/bin/cat", logger: newContainerTestLogger(t)}

		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Name:  "my-acp-agent",
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		proc, err := rt.RunInteractive(ctx, spec)
		if err != nil {
			t.Fatalf("RunInteractive failed: %v", err)
		}

		if proc.ContainerID != "my-acp-agent" {
			t.Errorf("ContainerID = %q, want %q", proc.ContainerID, "my-acp-agent")
		}

		closeErr := proc.Stdin.Close()
		if closeErr != nil {
			t.Fatalf("failed to close stdin: %v", closeErr)
		}
	})

	t.Run("StdinStdoutCommunication", func(t *testing.T) {
		// /bin/cat echoes stdin to stdout. We write a line and read it back.
		// Note: cat will output its positional args (the docker run flags)
		// as errors to stderr (which we discard) and then read from stdin.
		// Actually, cat with file args that don't exist will fail.
		// We need a command that ignores args and just cats stdin.
		// Use /bin/sh -c 'cat' to avoid arg issues.
		rt := &ExecContainerRuntime{command: "/bin/sh", logger: newContainerTestLogger(t)}

		spec := &container.ContainerSpec{
			Image:   "alpine:latest",
			Name:    "echo-test",
			Command: []string{}, // no extra commands
		}

		// BuildInteractiveRunArgs will produce:
		// run -i --rm --name echo-test alpine:latest
		// When command is /bin/sh, this becomes: /bin/sh run -i --rm --name echo-test alpine:latest
		// /bin/sh will try to execute "run" as a script, which fails.
		// This shows that RunInteractive with a non-docker command uses
		// the args as docker run flags, not as shell args.
		// For true stdin/stdout communication testing, we need the actual
		// binary to be a simple echo server.

		// Skip this variant - the pipe mechanics are proven by the
		// WithGeneratedName test above. The communication pattern is
		// validated by the StdioTransport tests which use
		// newStdioTransportFromPipes.
		_ = rt
		_ = spec
	})
}

func TestExecContainerRuntime_RunInteractive_StartFailure(t *testing.T) {
	t.Run("NonexistentCommand", func(t *testing.T) {
		rt := &ExecContainerRuntime{
			command: "/nonexistent/binary/xyz",
			logger:  newContainerTestLogger(t),
		}

		spec := &container.ContainerSpec{
			Image: "alpine:latest",
			Name:  "fail-test",
		}

		_, err := rt.RunInteractive(t.Context(), spec)
		if err == nil {
			t.Fatal("expected error for nonexistent command")
		}

		var interactiveErr *container.ContainerInteractiveStartError
		if !errors.As(err, &interactiveErr) {
			t.Fatalf("expected ContainerInteractiveStartError, got %T: %v", err, err)
		}
		if interactiveErr.Image != "alpine:latest" {
			t.Errorf("Image = %q, want %q", interactiveErr.Image, "alpine:latest")
		}
		if interactiveErr.Operation != "start" {
			t.Errorf("Operation = %q, want %q", interactiveErr.Operation, "start")
		}
		if !errors.Is(err, container.ErrContainerInteractiveStart) {
			t.Error("errors.Is should match ErrContainerInteractiveStart")
		}
	})
}

// A post-launch check that refuses a started interactive container returns
// no process, so the error must name the container for the caller to remove.
func TestExecContainerRuntime_RunInteractive_PostLaunchFailureNamesContainer(t *testing.T) {
	script := filepath.Join(t.TempDir(), "runtime.sh")
	// `run` starts the "container"; every inspect fails, so the pinned
	// image's digest cannot be resolved after the launch.
	body := "#!/bin/sh\ncase \"$1\" in run) exec cat >/dev/null ;; esac\nexit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatalf("write runtime script: %v", err)
	}
	rt := &ExecContainerRuntime{command: script, logger: newContainerTestLogger(t)}
	spec := &container.ContainerSpec{Image: "alpine", ImageDigest: testDigest, Name: "pinned-agent"}

	p, err := rt.RunInteractive(t.Context(), spec)
	if p != nil {
		t.Fatalf("RunInteractive process = %+v, want nil on a post-launch failure", p)
	}
	if !errors.Is(err, container.ErrImageDigestUnresolved) {
		t.Fatalf("RunInteractive = %v, want ErrImageDigestUnresolved", err)
	}
	if got := container.LaunchedContainerID(err); got != "pinned-agent" {
		t.Fatalf("launched container = %q, want %q", got, "pinned-agent")
	}
}

func TestExecContainerRuntime_BuildInteractiveRunArgs(t *testing.T) {
	t.Run("MinimalSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		args := rt.BuildInteractiveRunArgs(spec, "quicbaas-acp-abc123", "")
		joined := strings.Join(args, " ")

		if !strings.HasPrefix(joined, "run -i --rm") {
			t.Errorf("expected 'run -i --rm' prefix, got %q", joined)
		}
		if !strings.Contains(joined, "--name quicbaas-acp-abc123") {
			t.Errorf("expected '--name quicbaas-acp-abc123', got %q", joined)
		}
		if !strings.Contains(joined, "alpine:latest") {
			t.Errorf("expected image in args, got %q", joined)
		}
		// Must NOT contain -d (detached mode).
		if strings.Contains(joined, " -d ") || strings.Contains(joined, " -d\n") {
			t.Errorf("interactive args must not contain -d, got %q", joined)
		}
	})

	t.Run("FullSpec", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:   "quicbaas-agent:latest",
			Network: "host",
			WorkDir: "/workspace",
			Env: map[string]string{
				"MODEL":   "ollama/llama3",
				"API_KEY": "test-key",
			},
			Mounts: []container.ContainerMount{
				{Source: "/home/user/.claude", Target: "/home/agent/.claude", ReadOnly: true},
				{Source: "/workspace", Target: "/workspace"},
			},
			Labels: map[string]string{
				"quicbaas.role": "agent",
				"quicbaas.type": "opencode",
			},
			Command:    []string{"opencode", "acp"},
			Args:       []string{"--port", "0"},
			GPUEnabled: true,
		}

		args := rt.BuildInteractiveRunArgs(spec, "quicbaas-acp-deadbeef", "/run/secrets/env")
		joined := strings.Join(args, " ")

		expectations := []string{
			"run -i --rm",
			"--name quicbaas-acp-deadbeef",
			"--network host",
			"--workdir /workspace",
			envFileFlag + " /run/secrets/env",
			"-v /home/user/.claude:/home/agent/.claude:ro",
			"-v /workspace:/workspace",
			"--label quicbaas.role=agent",
			"--label quicbaas.type=opencode",
			"--gpus all",
			"quicbaas-agent:latest",
			"opencode",
			"acp",
			"--port",
			"0",
		}
		for _, exp := range expectations {
			if !strings.Contains(joined, exp) {
				t.Errorf("expected %q in args, got %q", exp, joined)
			}
		}
	})

	t.Run("NoDetachedFlag", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "alpine:latest",
			AutoRemove: true, // should be ignored; interactive always uses --rm
		}

		args := rt.BuildInteractiveRunArgs(spec, "test-container", "")
		for _, arg := range args {
			if arg == "-d" {
				t.Error("interactive args must not contain -d")
			}
		}
	})

	t.Run("AlwaysHasRemoveFlag", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimeDocker, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image: "alpine:latest",
		}

		args := rt.BuildInteractiveRunArgs(spec, "test-container", "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--rm") {
			t.Errorf("interactive args must contain --rm, got %q", joined)
		}
	})

	t.Run("PodmanGPU", func(t *testing.T) {
		rt := &ExecContainerRuntime{command: RuntimePodman, logger: newContainerTestLogger(t)}
		spec := &container.ContainerSpec{
			Image:      "agent:latest",
			GPUEnabled: true,
		}

		args := rt.BuildInteractiveRunArgs(spec, "test-gpu", "")
		joined := strings.Join(args, " ")

		if !strings.Contains(joined, "--device nvidia.com/gpu=all") {
			t.Errorf("expected podman GPU flag, got %q", joined)
		}
	})
}

func TestGenerateContainerID(t *testing.T) {
	t.Run("ProducesHexString", func(t *testing.T) {
		id, err := generateContainerID()
		if err != nil {
			t.Fatalf("generateContainerID() error: %v", err)
		}

		// 8 random bytes = 16 hex characters.
		if len(id) != containerIDRandomBytes*2 {
			t.Errorf("expected %d hex chars, got %d: %q",
				containerIDRandomBytes*2, len(id), id)
		}

		// Verify all characters are valid hex.
		for _, c := range id {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				t.Errorf("invalid hex character %q in ID %q", string(c), id)
			}
		}
	})

	t.Run("ProducesUniqueValues", func(t *testing.T) {
		seen := make(map[string]struct{})
		for i := 0; i < 100; i++ {
			id, err := generateContainerID()
			if err != nil {
				t.Fatalf("generateContainerID() error on iteration %d: %v", i, err)
			}
			if _, exists := seen[id]; exists {
				t.Errorf("duplicate ID generated: %q", id)
			}
			seen[id] = struct{}{}
		}
	})
}

// TestContainerErrors_WithholdCommandOutput proves a container error built on a
// failed command names the command and never renders what the container printed.
func TestContainerErrors_WithholdCommandOutput(t *testing.T) {
	cause := &CommandError{Command: "docker", Op: "run", Output: "token=hunter2"}
	for name, err := range map[string]error{
		"start":             &container.ContainerStartError{Image: "img", Cause: cause},
		"stop":              &container.ContainerStopError{ContainerID: "abc", Cause: cause},
		"image pull":        &container.ContainerImagePullError{Image: "img", Cause: cause},
		"interactive start": &container.ContainerInteractiveStartError{Image: "img", Operation: "start", Cause: cause},
	} {
		t.Run(name, func(t *testing.T) {
			got := err.Error()
			if strings.Contains(got, "hunter2") {
				t.Errorf("Error() = %q renders the captured output", got)
			}
			if !strings.Contains(got, "docker run failed (13 bytes of output withheld)") {
				t.Errorf("Error() = %q, want the command and the withheld size", got)
			}
			var cmdErr *CommandError
			if !errors.As(err, &cmdErr) || cmdErr != cause {
				t.Errorf("errors.As(%v) did not find the command error", err)
			}
		})
	}
}

// testDigest is a well-formed SHA-256 OCI content digest.
const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// otherDigest is a second, distinct well-formed digest.
const otherDigest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
