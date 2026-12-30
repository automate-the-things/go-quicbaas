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

//go:build integration && linux && cgo && containers_image_openpgp && exclude_graphdriver_btrfs

package containerruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/jeremyhahn/go-quicbaas/internal/containerruntime"
)

// The environment of the leftover-reclaim owner process: the directory that
// holds its runtime, the image it runs and the mode, running or exited.
const (
	leftoverOwnerDirEnv   = "CONTAINERRUNTIME_LEFTOVER_OWNER_DIR"
	leftoverOwnerImageEnv = "CONTAINERRUNTIME_LEFTOVER_OWNER_IMAGE"
	leftoverOwnerModeEnv  = "CONTAINERRUNTIME_LEFTOVER_OWNER_MODE"
)

// leftoverRuntimeConfig is the runtime layout the owner process and the
// reclaiming test share under dir. The caller writes dir/policy.json.
func leftoverRuntimeConfig(dir, registry string) *containerruntime.RuntimeConfig {
	return &containerruntime.RuntimeConfig{
		Root:                filepath.Join(dir, "root"),
		RunRoot:             filepath.Join(dir, "run"),
		TmpDir:              filepath.Join(dir, "tmp"),
		VolumePath:          filepath.Join(dir, "volumes"),
		GraphDriverName:     "vfs",
		InsecureRegistries:  []string{registry},
		SignaturePolicyPath: filepath.Join(dir, "policy.json"),
	}
}

// ownerReport is what the owner process tells the test about its container.
type ownerReport struct {
	ID  string `json:"id"`
	PID int    `json:"pid"`
}

// leftoverCommand is the container command for each owner mode.
func leftoverCommand(mode string) ([]string, error) {
	switch mode {
	case "running":
		return []string{"/bin/sh", "-c", "exec /bin/busybox sleep 600"}, nil
	case "exited":
		return []string{"/bin/sh", "-c", "exit 0"}, nil
	default:
		return nil, fmt.Errorf("unknown owner mode %q", mode)
	}
}

// runLeftoverOwner is the owner process: it starts a container, reports it in
// owner.json and blocks until it is killed. It never closes its runtime or
// removes the container, which is the crash the test simulates.
func runLeftoverOwner() int {
	if err := startLeftoverOwner(); err != nil {
		fmt.Fprintln(os.Stderr, "leftover owner:", err)
		return 2
	}
	select {}
}

func startLeftoverOwner() error {
	dir := os.Getenv(leftoverOwnerDirEnv)
	image := os.Getenv(leftoverOwnerImageEnv)
	mode := os.Getenv(leftoverOwnerModeEnv)
	command, err := leftoverCommand(mode)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	rt, err := containerruntime.NewRuntime(ctx, leftoverRuntimeConfig(dir, os.Getenv(registryEnv)))
	if err != nil {
		return fmt.Errorf("open runtime: %w", err)
	}
	if err := rt.PullImage(ctx, image); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	created, err := rt.CreateContainer(ctx, &containerruntime.ContainerConfig{
		Name:    "leftover-" + mode,
		Image:   image,
		Command: command,
	})
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}
	if err := rt.StartContainer(ctx, created.ID); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	// The PID is read before an exited container is waited for: the
	// runtime clears it once the init has exited.
	state, err := rt.InspectContainer(ctx, created.ID)
	if err != nil {
		return fmt.Errorf("inspect: %w", err)
	}
	report := ownerReport{ID: state.ID, PID: state.PID}
	if mode == "exited" {
		if _, err := rt.WaitContainer(ctx, created.ID); err != nil {
			return fmt.Errorf("wait: %w", err)
		}
	}

	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "owner.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "owner.json"))
}

// procState is the state field of /proc/<pid>/stat, and whether the process
// exists.
func procState(pid int) (string, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", false
	}
	stat := string(data)
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return "", true
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) == 0 {
		return "", true
	}
	return fields[0], true
}

// requireAlive fails unless pid is a live, non-zombie process.
func requireAlive(t *testing.T, pid int, when string) {
	t.Helper()
	state, ok := procState(pid)
	require.True(t, ok, "init %d is gone %s", pid, when)
	require.NotEqual(t, "Z", state, "init %d is a zombie %s", pid, when)
}

// reclaimAll reclaims every leftover under config, best effort, so a failed
// run leaves no container behind in the runner.
func reclaimAll(config *containerruntime.RuntimeConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	rt, err := containerruntime.NewRuntime(ctx, config)
	if err != nil {
		return
	}
	defer func() { _ = rt.Close() }()
	leftovers, err := rt.ListLeftovers()
	if err != nil {
		return
	}
	for _, leftover := range leftovers {
		_ = rt.ReclaimLeftover(leftover.ID)
	}
}

// lockedBuffer is a bytes.Buffer that a test may read while the os/exec
// copy goroutine writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitForOwnerReport waits for the owner's owner.json, failing if the owner
// exits first.
func waitForOwnerReport(t *testing.T, dir string, exited <-chan error, stderr *lockedBuffer) ownerReport {
	t.Helper()
	path := filepath.Join(dir, "owner.json")
	deadline := time.Now().Add(testTimeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			var report ownerReport
			require.NoError(t, json.Unmarshal(data, &report))
			return report
		}
		require.True(t, errors.Is(err, os.ErrNotExist), "read owner.json: %v", err)
		select {
		case err := <-exited:
			require.FailNow(t, "the owner exited before it reported", "%v\n%s", err, stderr.String())
		case <-time.After(100 * time.Millisecond):
		}
		require.True(t, time.Now().Before(deadline), "no owner.json after %s\n%s", testTimeout, stderr.String())
	}
}

// A container left by a process that was killed with SIGKILL is listed and
// reclaimed by a fresh runtime on the same root: its init process, its
// libcontainer state, its rootfs layer and its bundle are all gone.
func TestReclaimLeftover_ContainerOfAKilledOwner(t *testing.T) {
	for _, mode := range []string{"running", "exited"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.json"), []byte(acceptAnythingPolicy), 0o600))
			config := leftoverRuntimeConfig(dir, registryHost(t))
			image, _ := pushShellImage(t, "containerruntime/leftover-"+mode)

			exe, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.Command(exe, "-test.run=^$")
			cmd.Env = append(os.Environ(),
				leftoverOwnerDirEnv+"="+dir,
				leftoverOwnerImageEnv+"="+image,
				leftoverOwnerModeEnv+"="+mode,
			)
			var stderr lockedBuffer
			cmd.Stderr = &stderr
			require.NoError(t, cmd.Start())
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			ownerDone := false
			t.Cleanup(func() {
				if !ownerDone {
					_ = cmd.Process.Signal(syscall.SIGKILL)
					<-exited
				}
				reclaimAll(config)
			})

			report := waitForOwnerReport(t, dir, exited, &stderr)
			require.NotEmpty(t, report.ID)
			require.Positive(t, report.PID)
			if mode == "running" {
				requireAlive(t, report.PID, "before its owner was killed")
			}

			require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
			<-exited
			ownerDone = true
			if mode == "running" {
				requireAlive(t, report.PID, "after its owner was killed")
			}

			layersDir := filepath.Join(config.Root, "storage", "vfs", "dir")
			before := layerEntries(t, layersDir)
			require.Len(t, before, 2, "the image layer and the container's rootfs")
			stateDir := filepath.Join(config.RunRoot, "libcontainer", report.ID)
			bundleDir := filepath.Join(config.RunRoot, "bundles", report.ID)
			require.DirExists(t, stateDir)
			require.FileExists(t, filepath.Join(bundleDir, "container.json"))

			rt, err := containerruntime.NewRuntime(testContext(t), config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, rt.Close()) })

			leftovers, err := rt.ListLeftovers()
			require.NoError(t, err)
			require.Len(t, leftovers, 1)
			assert.Equal(t, report.ID, leftovers[0].ID)
			assert.Equal(t, "leftover-"+mode, leftovers[0].Name)
			assert.Equal(t, image, leftovers[0].Image)

			require.NoError(t, rt.ReclaimLeftover(report.ID))

			if mode == "running" {
				// The runner's test binary is PID 1 of its container and
				// reaps no orphans, so the killed init it inherited may stay
				// a zombie; that counts as gone.
				if state, ok := procState(report.PID); ok {
					assert.Equal(t, "Z", state, "init %d still runs after reclaim", report.PID)
				}
				_, _ = unix.Wait4(report.PID, nil, unix.WNOHANG, nil)
			}
			assert.NoDirExists(t, stateDir)
			assert.NoDirExists(t, bundleDir)

			after := layerEntries(t, layersDir)
			require.Len(t, after, 1, "only the image layer is left")
			assert.Contains(t, before, after[0])

			leftovers, err = rt.ListLeftovers()
			require.NoError(t, err)
			assert.Empty(t, leftovers)

			require.NoError(t, rt.ReclaimLeftover(report.ID), "reclaim is idempotent")
		})
	}
}

// killedOwnerContainer runs an owner process that starts a container in mode
// and kills it with SIGKILL once it has reported, as a crashed or restarted
// agent leaves its units. It returns the runtime layout the owner used and
// its report. Whatever the test leaves is reclaimed at its end.
func killedOwnerContainer(t *testing.T, mode string) (*containerruntime.RuntimeConfig, ownerReport) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "policy.json"), []byte(acceptAnythingPolicy), 0o600))
	config := leftoverRuntimeConfig(dir, registryHost(t))
	image, _ := pushShellImage(t, "containerruntime/adopt-"+mode)

	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(),
		leftoverOwnerDirEnv+"="+dir,
		leftoverOwnerImageEnv+"="+image,
		leftoverOwnerModeEnv+"="+mode,
	)
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	ownerDone := false
	t.Cleanup(func() {
		if !ownerDone {
			_ = cmd.Process.Signal(syscall.SIGKILL)
			<-exited
		}
		reclaimAll(config)
	})

	report := waitForOwnerReport(t, dir, exited, &stderr)
	require.NotEmpty(t, report.ID)
	require.Positive(t, report.PID)
	require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
	<-exited
	ownerDone = true
	return config, report
}

// reapInit reaps an adopted init the test binary inherited: the runner's
// test binary is PID 1 of its container, so the killed owner's container
// init is reparented to it and stays a zombie until reaped.
func reapInit(pid int) {
	_, _ = unix.Wait4(pid, nil, unix.WNOHANG, nil)
}

// A container whose owner was killed with SIGKILL keeps running and is
// adopted by a fresh runtime on the same root: it is registered as running
// with the same init, no longer a leftover, and is stopped and removed as a
// container of the new runtime, its libcontainer state, bundle and rootfs
// layer with it. A container whose init had exited is refused as gone and
// is still reclaimed.
func TestAdoptLeftover_ContainerOfAKilledOwner(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		config, report := killedOwnerContainer(t, "running")
		requireAlive(t, report.PID, "after its owner was killed")

		rt, err := containerruntime.NewRuntime(testContext(t), config)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, rt.Close()) })

		leftovers, err := rt.ListLeftovers()
		require.NoError(t, err)
		require.Len(t, leftovers, 1)
		require.NotNil(t, leftovers[0].Unit, "the owner recorded no unit state")
		assert.Equal(t, report.PID, leftovers[0].Unit.InitPID)

		require.NoError(t, rt.AdoptLeftover(report.ID))
		requireAlive(t, report.PID, "after its adoption")

		state, err := rt.InspectContainer(testContext(t), "leftover-running")
		require.NoError(t, err)
		assert.Equal(t, report.ID, state.ID)
		assert.Equal(t, containerruntime.ContainerStateRunning, state.State)
		assert.Equal(t, report.PID, state.PID)
		leftovers, err = rt.ListLeftovers()
		require.NoError(t, err)
		assert.Empty(t, leftovers, "an adopted container is the runtime's own")

		layersDir := filepath.Join(config.Root, "storage", "vfs", "dir")
		stateDir := filepath.Join(config.RunRoot, "libcontainer", report.ID)
		bundleDir := filepath.Join(config.RunRoot, "bundles", report.ID)

		require.NoError(t, rt.StopContainer(testContext(t), report.ID, 1))
		if state, ok := procState(report.PID); ok {
			assert.Equal(t, "Z", state, "init %d still runs after stop", report.PID)
		}
		reapInit(report.PID)
		require.NoError(t, rt.RemoveContainer(testContext(t), report.ID, false))
		assert.NoDirExists(t, stateDir)
		assert.NoDirExists(t, bundleDir)
		assert.Len(t, layerEntries(t, layersDir), 1, "only the image layer is left")
	})

	t.Run("exited", func(t *testing.T) {
		config, report := killedOwnerContainer(t, "exited")

		rt, err := containerruntime.NewRuntime(testContext(t), config)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, rt.Close()) })

		err = rt.AdoptLeftover(report.ID)
		require.ErrorIs(t, err, containerruntime.ErrUnitGone)
		_, err = rt.InspectContainer(testContext(t), report.ID)
		require.ErrorIs(t, err, containerruntime.ErrContainerNotFound)

		leftovers, err := rt.ListLeftovers()
		require.NoError(t, err)
		require.Len(t, leftovers, 1, "a refused container stays listed for its clean-up")
		require.NoError(t, rt.ReclaimLeftover(report.ID))
		assert.NoDirExists(t, filepath.Join(config.RunRoot, "bundles", report.ID))
	})
}

// An adopted container's init that exits on its own, here killed from
// outside the runtime, is reported: a wait on the container returns, with
// code -1 since the init is not the runtime's child, and the container is
// exited with no pid.
func TestAdoptLeftover_ReportsExit(t *testing.T) {
	config, report := killedOwnerContainer(t, "running")
	requireAlive(t, report.PID, "after its owner was killed")

	rt, err := containerruntime.NewRuntime(testContext(t), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rt.Close()) })
	require.NoError(t, rt.AdoptLeftover(report.ID))

	type waited struct {
		code int32
		err  error
	}
	done := make(chan waited, 1)
	go func() {
		code, err := rt.WaitContainer(testContext(t), report.ID)
		done <- waited{code, err}
	}()
	select {
	case w := <-done:
		require.FailNow(t, "the wait returned while the init ran", "%+v", w)
	case <-time.After(200 * time.Millisecond):
	}

	require.NoError(t, unix.Kill(report.PID, unix.SIGKILL))
	select {
	case w := <-done:
		require.NoError(t, w.err)
		assert.Equal(t, int32(-1), w.code)
	case <-time.After(testTimeout):
		t.Fatal("the adopted container's exit was never reported")
	}
	reapInit(report.PID)

	state, err := rt.InspectContainer(testContext(t), report.ID)
	require.NoError(t, err)
	assert.Equal(t, containerruntime.ContainerStateExited, state.State)
	assert.Zero(t, state.PID)
	assert.NotNil(t, state.FinishedAt)
	require.NoError(t, rt.RemoveContainer(testContext(t), report.ID, false))
	assert.NoDirExists(t, filepath.Join(config.RunRoot, "bundles", report.ID))
}

// layerEntries lists the vfs layer directories under dir.
func layerEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
