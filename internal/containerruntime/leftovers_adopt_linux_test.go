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

//go:build linux && cgo

package containerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/opencontainers/cgroups"
	"github.com/opencontainers/runc/libcontainer"
	"github.com/opencontainers/runc/libcontainer/configs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// adoptTestUnit is a container an earlier runtime started and left, whose
// unit state names a real process of the test as its init.
type adoptTestUnit struct {
	id     string
	bundle string
	init   *exec.Cmd
	// waited is closed once the test's child init has been reaped.
	waited chan struct{}
	// waitErr is the reaped init's wait result.
	waitErr error

	// later is a fresh runtime on the same root, whose engine adopts by
	// pidfd through adoptInit, as the libcontainer engine does.
	later  *Runtime
	engine *fakeEngine
}

// leaveAdoptableUnit starts a container on one runtime and leaves it, with
// its unit state naming a running `sleep` child of the test that started at
// recorded (clock ticks since boot). The proc filesystem the runtime reads
// says that child started at live: a live time other than recorded is a pid
// that another process reused.
func leaveAdoptableUnit(t *testing.T, recorded, live uint64) *adoptTestUnit {
	t.Helper()
	ctx := context.Background()
	rt, doubles := newTestRuntimeWithBackends(t)
	// The fake engine gives the first container it starts pid 1000.
	fakeUnitProc(t, 1000)

	created, err := rt.CreateContainer(ctx, &ContainerConfig{
		Name:   "unit",
		Image:  "alpine:latest",
		Labels: map[string]string{"owner": "agent"},
	})
	require.NoError(t, err)
	require.NoError(t, rt.StartContainer(ctx, created.ID))
	bundle := filepath.Join(rt.bundlesDir(), created.ID)

	init := exec.Command("sleep", "600")
	require.NoError(t, init.Start())
	unit := &adoptTestUnit{id: created.ID, bundle: bundle, init: init, waited: make(chan struct{})}
	go func() {
		unit.waitErr = init.Wait()
		close(unit.waited)
	}()
	t.Cleanup(func() {
		_ = init.Process.Kill()
		<-unit.waited
	})
	pid := init.Process.Pid

	pidDir := filepath.Join(procRoot, strconv.Itoa(pid))
	require.NoError(t, os.MkdirAll(pidDir, 0o755))
	stat := strconv.Itoa(pid) + " (sleep) S 0 1 1 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 " +
		strconv.FormatUint(live, 10) + " 1000 10 18446744073709551615\n"
	require.NoError(t, os.WriteFile(filepath.Join(pidDir, "stat"), []byte(stat), 0o644))

	state, err := readUnitState(bundle, created.ID)
	require.NoError(t, err)
	state.InitPID = pid
	state.InitStartTime = recorded
	require.NoError(t, writeUnitState(bundle, state))

	unit.engine = newFakeEngine()
	unit.engine.adopt = func(id string, pid int, startTime uint64) (containerProcess, error) {
		return adoptInit(id, pid, startTime)
	}
	unit.later, err = NewRuntime(ctx, rt.config, withBackends(&backends{
		engine: unit.engine,
		images: doubles.images,
		rootfs: doubles.rootfs,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, unit.later.Close()) })
	return unit
}

// running reports whether the test's child init has not exited.
func (u *adoptTestUnit) running() bool {
	select {
	case <-u.waited:
		return false
	default:
		return true
	}
}

// A container whose init still runs with its recorded start time is adopted:
// it is registered as running under its id and name, no longer listed as a
// leftover, and stopped, waited on and removed as one this process started,
// its signals reaching the real init through the pidfd.
func TestRuntime_AdoptLeftover_RegistersContainer(t *testing.T) {
	ctx := context.Background()
	unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
	pid := unit.init.Process.Pid

	require.NoError(t, unit.later.AdoptLeftover(unit.id))
	assert.Equal(t, []string{unit.id}, unit.engine.adopted)

	for _, ref := range []string{unit.id, "unit"} {
		state, err := unit.later.InspectContainer(ctx, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, unit.id, state.ID)
		assert.Equal(t, "unit", state.Name)
		assert.Equal(t, "alpine:latest", state.Image)
		assert.Equal(t, ContainerStateRunning, state.State)
		assert.Equal(t, pid, state.PID)
		require.NotNil(t, state.Config)
		assert.Equal(t, map[string]string{"owner": "agent"}, state.Config.Labels)
	}
	leftovers, err := unit.later.ListLeftovers()
	require.NoError(t, err)
	assert.Empty(t, leftovers, "an adopted container is this process's own")
	require.Error(t, unit.later.AdoptLeftover(unit.id), "adopted twice")
	require.Error(t, unit.later.ReclaimLeftover(unit.id), "reclaimed while adopted")
	assert.True(t, unit.running(), "adoption touched the init")

	// Stop signals the real init through the pidfd, and its exit, which
	// this process did not reap, is reported with no known code.
	require.NoError(t, unit.later.StopContainer(ctx, unit.id, 5))
	select {
	case <-unit.waited:
	case <-time.After(10 * time.Second):
		t.Fatal("the init outlived the stop of its adopted container")
	}
	var exitErr *exec.ExitError
	require.True(t, errors.As(unit.waitErr, &exitErr), "%v", unit.waitErr)
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGTERM, status.Signal())

	code, err := unit.later.WaitContainer(ctx, unit.id)
	require.NoError(t, err)
	assert.Equal(t, int32(-1), code)
	state, err := unit.later.InspectContainer(ctx, unit.id)
	require.NoError(t, err)
	assert.Zero(t, state.PID)
	assert.NotNil(t, state.FinishedAt)

	require.NoError(t, unit.later.RemoveContainer(ctx, unit.id, false))
	assert.NoDirExists(t, unit.bundle)
	_, err = unit.later.InspectContainer(ctx, "unit")
	require.ErrorIs(t, err, ErrContainerNotFound)
}

// A recorded pid that now names a process with another start time was
// reused: the container is refused as such, nothing is registered, the
// process is not signalled, and the container stays listed for its clean-up.
func TestRuntime_AdoptLeftover_RefusesReusedPid(t *testing.T) {
	ctx := context.Background()
	unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime+1)

	err := unit.later.AdoptLeftover(unit.id)
	require.ErrorIs(t, err, ErrUnitPidReused)
	require.NotErrorIs(t, err, ErrUnitGone)
	var adoptErr *UnitAdoptError
	require.ErrorAs(t, err, &adoptErr)
	assert.Equal(t, unit.id, adoptErr.ContainerID)

	assert.Empty(t, unit.engine.adopted)
	_, err = unit.later.InspectContainer(ctx, unit.id)
	require.ErrorIs(t, err, ErrContainerNotFound)
	_, err = unit.later.InspectContainer(ctx, "unit")
	require.ErrorIs(t, err, ErrContainerNotFound)
	leftovers, err := unit.later.ListLeftovers()
	require.NoError(t, err)
	require.Len(t, leftovers, 1)
	assert.Equal(t, unit.id, leftovers[0].ID)

	time.Sleep(100 * time.Millisecond)
	assert.True(t, unit.running(), "the process that reused the pid was signalled")
	require.NoError(t, unix.Kill(unit.init.Process.Pid, 0))
}

// An init that has exited is gone, and a unit state, record or configuration
// that is missing or unusable is unreadable: each is refused before or by
// the engine, and nothing is registered. So are a path for an id, a
// container of this process's own, and a name this process already uses.
func TestRuntime_AdoptLeftover_RefusesGoneOrUnreadable(t *testing.T) {
	ctx := context.Background()

	t.Run("gone", func(t *testing.T) {
		unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
		require.NoError(t, unit.init.Process.Kill())
		<-unit.waited

		err := unit.later.AdoptLeftover(unit.id)
		require.ErrorIs(t, err, ErrUnitGone)
		require.NotErrorIs(t, err, ErrUnitPidReused)
		assert.Empty(t, unit.engine.adopted)
		_, err = unit.later.InspectContainer(ctx, unit.id)
		require.ErrorIs(t, err, ErrContainerNotFound)
	})

	for name, spoil := range map[string]func(t *testing.T, bundle string){
		"no unit state": func(t *testing.T, bundle string) {
			require.NoError(t, os.Remove(filepath.Join(bundle, unitStateFile)))
		},
		"corrupt unit state": func(t *testing.T, bundle string) {
			require.NoError(t, os.WriteFile(filepath.Join(bundle, unitStateFile), []byte("{"), 0o600))
		},
		"foreign record": func(t *testing.T, bundle string) {
			require.NoError(t, os.WriteFile(filepath.Join(bundle, containerRecordFile), []byte(`{"id":"other"}`), 0o600))
		},
		"no configuration": func(t *testing.T, bundle string) {
			require.NoError(t, os.Remove(filepath.Join(bundle, "config.json")))
		},
		"configuration without a process": func(t *testing.T, bundle string) {
			require.NoError(t, os.WriteFile(filepath.Join(bundle, "config.json"), []byte(`{"ociVersion":"1.0.2"}`), 0o600))
		},
		"configuration through a symbolic link": func(t *testing.T, bundle string) {
			target := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.Rename(filepath.Join(bundle, "config.json"), target))
			require.NoError(t, os.Symlink(target, filepath.Join(bundle, "config.json")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
			spoil(t, unit.bundle)

			err := unit.later.AdoptLeftover(unit.id)
			require.ErrorIs(t, err, ErrUnitStateUnreadable)
			var adoptErr *UnitAdoptError
			require.ErrorAs(t, err, &adoptErr)
			assert.Equal(t, unit.id, adoptErr.ContainerID)
			assert.Empty(t, unit.engine.adopted, "the engine was asked to adopt")
			_, err = unit.later.InspectContainer(ctx, unit.id)
			require.ErrorIs(t, err, ErrContainerNotFound)
			assert.True(t, unit.running())
		})
	}

	t.Run("engine refusal", func(t *testing.T) {
		unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
		cause := errors.New("engine state disagrees")
		unit.engine.adopt = func(string, int, uint64) (containerProcess, error) { return nil, cause }

		err := unit.later.AdoptLeftover(unit.id)
		require.ErrorIs(t, err, ErrUnitStateUnreadable)
		require.ErrorIs(t, err, cause)
		_, err = unit.later.InspectContainer(ctx, unit.id)
		require.ErrorIs(t, err, ErrContainerNotFound)
	})

	t.Run("ids and names", func(t *testing.T) {
		unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
		for _, id := range []string{"", ".", "..", "../escape", "a/b"} {
			require.ErrorIs(t, unit.later.AdoptLeftover(id), ErrContainerNotFound, "adopted %q", id)
		}

		own, err := unit.later.CreateContainer(ctx, &ContainerConfig{Name: "unit", Image: "alpine:latest"})
		require.NoError(t, err)
		require.Error(t, unit.later.AdoptLeftover(own.ID), "adopted a container of its own")
		require.ErrorIs(t, unit.later.AdoptLeftover(unit.id), ErrContainerAlreadyExists, "adopted over a name in use")
		assert.Empty(t, unit.engine.adopted)
		state, err := unit.later.InspectContainer(ctx, "unit")
		require.NoError(t, err)
		assert.Equal(t, own.ID, state.ID)
	})
}

// The libcontainer engine finds no container under its state directory for
// an id it never created: that unit is gone.
func TestLibcontainerEngine_Adopt_UnknownContainerIsGone(t *testing.T) {
	engine := newLibcontainerEngine(t.TempDir())
	_, err := engine.Adopt("absent", os.Getpid(), 1)
	require.ErrorIs(t, err, ErrUnitGone)
	var adoptErr *UnitAdoptError
	require.ErrorAs(t, err, &adoptErr)
	assert.Equal(t, "absent", adoptErr.ContainerID)
}

// adoptInit refuses a pid or start time a unit state never records, and the
// process it returns signals through its pidfd only while the init lives.
func TestAdoptInit_SignalsOnlyTheLiveInit(t *testing.T) {
	for _, bad := range []struct {
		pid       int
		startTime uint64
	}{{0, 1}, {-1, 1}, {1, 0}} {
		_, err := adoptInit("c", bad.pid, bad.startTime)
		require.ErrorIs(t, err, ErrUnitStateUnreadable, "%+v", bad)
	}

	fakeUnitProc(t, 1000)
	init := exec.Command("sleep", "600")
	require.NoError(t, init.Start())
	pid := init.Process.Pid
	t.Cleanup(func() { _ = init.Process.Kill(); _, _ = init.Process.Wait() })
	pidDir := filepath.Join(procRoot, strconv.Itoa(pid))
	require.NoError(t, os.MkdirAll(pidDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pidDir, "stat"),
		[]byte(strconv.Itoa(pid)+" (sleep) S 0 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 777 0 0 0\n"), 0o644))

	process, err := adoptInit("c", pid, 777)
	require.NoError(t, err)
	assert.Equal(t, pid, process.Pid())
	assert.Nil(t, process.Console())
	require.Error(t, process.Signal(fakeSignal{}), "a signal that is not a syscall signal")

	require.NoError(t, process.Release())
	code, err := process.Wait()
	require.NoError(t, err)
	assert.Equal(t, -1, code)
	state, err := init.Process.Wait()
	require.NoError(t, err)
	status, ok := state.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.Equal(t, syscall.SIGKILL, status.Signal())

	assert.Zero(t, process.Pid())
	require.ErrorIs(t, process.Signal(syscall.SIGTERM), os.ErrProcessDone)
	require.NoError(t, process.Release(), "release of an exited init")
	code, err = process.Wait()
	require.NoError(t, err)
	assert.Equal(t, -1, code)
}

// writeFakeStat makes procRoot/<pid>/stat give the pid the start time.
func writeFakeStat(t *testing.T, pid int, startTime uint64) {
	t.Helper()
	pidDir := filepath.Join(procRoot, strconv.Itoa(pid))
	require.NoError(t, os.MkdirAll(pidDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pidDir, "stat"),
		[]byte(strconv.Itoa(pid)+" (sleep) S 0 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 "+
			strconv.FormatUint(startTime, 10)+" 0 0 0\n"), 0o644))
}

func TestAdoptInit_RefusesAnExitedUnreapedInit(t *testing.T) {
	fakeUnitProc(t, 1000)
	init := exec.Command("sleep", "600")
	require.NoError(t, init.Start())
	pid := init.Process.Pid
	t.Cleanup(func() { _ = init.Process.Kill(); _, _ = init.Process.Wait() })
	writeFakeStat(t, pid, 777)

	require.NoError(t, init.Process.Kill())
	// The child has exited and is a zombie until the cleanup reaps it.
	require.NoError(t, waitExited(pid))

	_, err := adoptInit("c", pid, 777)
	require.ErrorIs(t, err, ErrUnitGone)
	assert.NotErrorIs(t, err, ErrUnitPidReused)
}

func TestRuntime_LeftoverAdoptAndReclaimAreSerialized(t *testing.T) {
	t.Run("adopt then reclaim", func(t *testing.T) {
		unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
		entered := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
		unit.engine.adopt = func(id string, pid int, startTime uint64) (containerProcess, error) {
			close(entered)
			<-release
			return adoptInit(id, pid, startTime)
		}

		adopted := make(chan error, 1)
		go func() { adopted <- unit.later.AdoptLeftover(unit.id) }()
		<-entered
		reclaimed := make(chan error, 1)
		go func() { reclaimed <- unit.later.ReclaimLeftover(unit.id) }()
		select {
		case err := <-reclaimed:
			t.Fatalf("the reclaim finished while the adoption ran: %v", err)
		case <-time.After(100 * time.Millisecond):
		}

		releaseOnce.Do(func() { close(release) })
		require.NoError(t, <-adopted)
		err := <-reclaimed
		require.Error(t, err)
		assert.Contains(t, err.Error(), "the container belongs to this process")

		unit.engine.mu.Lock()
		assert.Empty(t, unit.engine.reclaimed)
		unit.engine.mu.Unlock()
		assert.True(t, unit.running())
		assert.DirExists(t, unit.bundle)
	})

	t.Run("reclaim then adopt", func(t *testing.T) {
		unit := leaveAdoptableUnit(t, fakeInitStartTime, fakeInitStartTime)
		require.NoError(t, unit.later.ReclaimLeftover(unit.id))
		err := unit.later.AdoptLeftover(unit.id)
		require.ErrorIs(t, err, ErrUnitStateUnreadable)
		unit.engine.mu.Lock()
		assert.Empty(t, unit.engine.adopted)
		unit.engine.mu.Unlock()
	})
}

func TestLibcontainerEngine_Adopt_RefusesARecordThatDisagrees(t *testing.T) {
	for _, tc := range []struct {
		name string
		// recordSelf makes the engine record name this process as the init.
		recordSelf bool
		statStart  uint64
	}{
		{name: "another pid", recordSelf: true, statStart: 777},
		{name: "another start time", statStart: 778},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			engine := newLibcontainerEngine(root)
			fakeUnitProc(t, 1000)
			init := exec.Command("sleep", "600")
			require.NoError(t, init.Start())
			pid := init.Process.Pid
			t.Cleanup(func() { _ = init.Process.Kill(); _, _ = init.Process.Wait() })
			writeFakeStat(t, pid, tc.statStart)

			const id = "disagrees"
			recordPid := pid
			if tc.recordSelf {
				recordPid = os.Getpid()
			}
			record := libcontainer.State{BaseState: libcontainer.BaseState{
				ID:                   id,
				InitProcessPid:       recordPid,
				InitProcessStartTime: 777,
				Created:              time.Now().UTC(),
				Config: configs.Config{Cgroups: &cgroups.Cgroup{
					Path:      "/adopt-test",
					Resources: &cgroups.Resources{},
				}},
			}}
			data, err := json.Marshal(record)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Join(root, id), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(root, id, "state.json"), data, 0o600))

			_, err = engine.Adopt(id, pid, tc.statStart)
			require.ErrorIs(t, err, ErrUnitStateUnreadable)
			assert.Contains(t, err.Error(), "engine records init")
			engine.mu.Lock()
			assert.Empty(t, engine.containers)
			engine.mu.Unlock()
			require.NoError(t, init.Process.Signal(syscall.Signal(0)), "the child still runs")
		})
	}
}

// fakeSignal is an os.Signal that is not a syscall.Signal.
type fakeSignal struct{}

func (fakeSignal) String() string { return "fake" }
func (fakeSignal) Signal()        {}
