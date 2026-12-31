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

package containerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeInitStartTime is the start time fakeUnitProc gives a pid.
const fakeInitStartTime = 98765

// fakeUnitProc fakes the proc entries newUnitState reads for pid: its
// cgroup (via fakeCgroupFS, "/mygroup") and a stat whose command name holds
// spaces and parentheses, with start time fakeInitStartTime.
func fakeUnitProc(t *testing.T, pid int) {
	t.Helper()
	fakeCgroupFS(t, pid, nil)
	stat := strconv.Itoa(pid) + " (my (init) x) S 0 1 1 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 " +
		strconv.Itoa(fakeInitStartTime) + " 1000 10 18446744073709551615\n"
	require.NoError(t, os.WriteFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"), []byte(stat), 0o644))
}

func validUnitState(bundleDir string) *unitState {
	return &unitState{
		Kind:          unitStateKind,
		Version:       unitStateVersion,
		ContainerID:   filepath.Base(bundleDir),
		InitPID:       4242,
		InitStartTime: 123456,
		CgroupPath:    filepath.Join(cgroupRoot, "quicbaas", "unit"),
		StdoutLog:     filepath.Join(bundleDir, stdoutLogName),
		StderrLog:     filepath.Join(bundleDir, stderrLogName),
	}
}

func TestUnitState_RoundTrip(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))
	state := validUnitState(bundleDir)

	require.NoError(t, writeUnitState(bundleDir, state))
	got, err := readUnitState(bundleDir, "c0ffee")
	require.NoError(t, err)
	assert.Equal(t, state, got)

	// A second write replaces the file whole and leaves no temporary
	// file beside it.
	state.InitPID = 4343
	require.NoError(t, writeUnitState(bundleDir, state))
	got, err = readUnitState(bundleDir, "c0ffee")
	require.NoError(t, err)
	assert.Equal(t, 4343, got.InitPID)

	entries, err := os.ReadDir(bundleDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the unit state file is left in the bundle")
	assert.Equal(t, unitStateFile, entries[0].Name())
	info, err := entries[0].Info()
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())

	// A bundle without the file reports it missing, not invalid.
	empty := filepath.Join(t.TempDir(), "beef")
	require.NoError(t, os.Mkdir(empty, 0o700))
	_, err = readUnitState(empty, "beef")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	assert.NotErrorIs(t, err, errUnitStateInvalid)
}

func TestUnitState_RefusesCorruptOrForeignFile(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))
	other := filepath.Join(t.TempDir(), "c0ffee")

	marshal := func(mutate func(*unitState)) []byte {
		state := validUnitState(bundleDir)
		mutate(state)
		data, err := json.Marshal(state)
		require.NoError(t, err)
		return data
	}

	cases := map[string][]byte{
		"truncated":              []byte(`{"kind":"quicbaas-unit-state","version":1,"container_id":"c0`),
		"not json":               []byte("pid=4242\n"),
		"unknown field":          []byte(`{"kind":"quicbaas-unit-state","version":1,"container_id":"c0ffee","init_pid":1,"init_start_time":1,"cgroup_path":"/x","stdout_log":"","stderr_log":"","owner":"x"}`),
		"trailing data":          append(marshal(func(*unitState) {}), []byte(`{}`)...),
		"trailing brace":         append(marshal(func(*unitState) {}), []byte(`}`)...),
		"trailing bracket":       append(marshal(func(*unitState) {}), []byte(`]`)...),
		"foreign kind":           marshal(func(s *unitState) { s.Kind = "runc-state" }),
		"newer version":          marshal(func(s *unitState) { s.Version = unitStateVersion + 1 }),
		"another container":      marshal(func(s *unitState) { s.ContainerID = "deadbeef" }),
		"no pid":                 marshal(func(s *unitState) { s.InitPID = 0 }),
		"negative pid":           marshal(func(s *unitState) { s.InitPID = -1 }),
		"no start time":          marshal(func(s *unitState) { s.InitStartTime = 0 }),
		"relative cgroup":        marshal(func(s *unitState) { s.CgroupPath = "quicbaas/unit" }),
		"cgroup outside root":    marshal(func(s *unitState) { s.CgroupPath = "/etc/quicbaas" }),
		"cgroup root itself":     marshal(func(s *unitState) { s.CgroupPath = cgroupRoot }),
		"cgroup escapes root":    marshal(func(s *unitState) { s.CgroupPath = cgroupRoot + "/a/../../etc" }),
		"cgroup sibling of root": marshal(func(s *unitState) { s.CgroupPath = cgroupRoot + "x/unit" }),
		"stdout outside bundle":  marshal(func(s *unitState) { s.StdoutLog = "/etc/shadow" }),
		"stderr in other bundle": marshal(func(s *unitState) { s.StderrLog = filepath.Join(other, stderrLogName) }),
		"stdout only, outside":   marshal(func(s *unitState) { s.StdoutLog, s.StderrLog = "/etc/shadow", "" }),
		"stderr only, outside":   marshal(func(s *unitState) { s.StdoutLog, s.StderrLog = "", "/etc/shadow" }),
		"logs swapped":           marshal(func(s *unitState) { s.StdoutLog, s.StderrLog = s.StderrLog, s.StdoutLog }),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(bundleDir, unitStateFile), data, 0o600))
			got, err := readUnitState(bundleDir, "c0ffee")
			require.ErrorIs(t, err, errUnitStateInvalid)
			assert.Nil(t, got)
		})
	}
}

// Each stream's log is recorded and validated on its own: a state naming
// either log, both or neither is accepted.
func TestUnitState_AcceptsEachLogOnItsOwn(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))
	for name, mutate := range map[string]func(*unitState){
		"both":        func(*unitState) {},
		"stdout only": func(s *unitState) { s.StderrLog = "" },
		"stderr only": func(s *unitState) { s.StdoutLog = "" },
		"neither":     func(s *unitState) { s.StdoutLog, s.StderrLog = "", "" },
	} {
		t.Run(name, func(t *testing.T) {
			state := validUnitState(bundleDir)
			mutate(state)
			require.NoError(t, writeUnitState(bundleDir, state))
			got, err := readUnitState(bundleDir, "c0ffee")
			require.NoError(t, err)
			assert.Equal(t, state, got)
		})
	}
}

func TestRuntime_WritesAndRemovesUnitState(t *testing.T) {
	ctx := context.Background()
	rt, doubles := newTestRuntimeWithBackends(t)
	// The fake engine gives the first container it starts pid 1000.
	fakeUnitProc(t, 1000)

	created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: "unit", Image: "alpine:latest"})
	require.NoError(t, err)
	bundleDir := filepath.Join(rt.bundlesDir(), created.ID)
	_, err = os.Stat(filepath.Join(bundleDir, unitStateFile))
	require.ErrorIs(t, err, fs.ErrNotExist, "a container that never started has no unit state")

	require.NoError(t, rt.StartContainer(ctx, created.ID))
	unit, err := readUnitState(bundleDir, created.ID)
	require.NoError(t, err)
	assert.Equal(t, &unitState{
		Kind:          unitStateKind,
		Version:       unitStateVersion,
		ContainerID:   created.ID,
		InitPID:       1000,
		InitStartTime: fakeInitStartTime,
		CgroupPath:    filepath.Join(cgroupRoot, "mygroup"),
		StdoutLog:     filepath.Join(bundleDir, stdoutLogName),
		StderrLog:     filepath.Join(bundleDir, stderrLogName),
	}, unit)

	// A later process of the runtime finds the unit state with the
	// container it left.
	later, err := NewRuntime(ctx, rt.config, withBackends(&backends{
		engine: newFakeEngine(),
		images: doubles.images,
		rootfs: doubles.rootfs,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, later.Close()) })
	leftovers, err := later.ListLeftovers()
	require.NoError(t, err)
	require.Len(t, leftovers, 1)
	assert.Equal(t, created.ID, leftovers[0].ID)
	assert.Equal(t, unit, leftovers[0].Unit)

	// The record keeps no copy of the unit state: it is its own file.
	record, err := os.ReadFile(filepath.Join(bundleDir, containerRecordFile))
	require.NoError(t, err)
	assert.NotContains(t, string(record), "init_pid")

	// A corrupt unit state leaves the container listed, without a unit
	// state and with the error that refused it.
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, unitStateFile), []byte("{"), 0o600))
	leftovers, err = later.ListLeftovers()
	require.NoError(t, err)
	require.Len(t, leftovers, 1)
	assert.Nil(t, leftovers[0].Unit)
	require.ErrorIs(t, leftovers[0].unitErr, errUnitStateInvalid)
	require.NoError(t, writeUnitState(bundleDir, unit))

	// Removing the container removes the unit state with the bundle.
	require.NoError(t, rt.RemoveContainer(ctx, created.ID, true))
	_, err = os.Stat(filepath.Join(bundleDir, unitStateFile))
	assert.True(t, errors.Is(err, fs.ErrNotExist), "the unit state outlived its container: %v", err)
	leftovers, err = later.ListLeftovers()
	require.NoError(t, err)
	assert.Empty(t, leftovers)
}

// A start whose init the proc filesystem does not show still runs the
// container; it writes no unit state, so no later process adopts by a
// guess.
func TestRuntime_WritesAndRemovesUnitState_NoneWhenInitUnreadable(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t)
	fakeCgroupFS(t, 1, nil) // a proc tree without pid 1000
	created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: "unread", Image: "alpine:latest"})
	require.NoError(t, err)

	require.NoError(t, rt.StartContainer(ctx, created.ID))
	_, err = os.Stat(filepath.Join(rt.bundlesDir(), created.ID, unitStateFile))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// A start whose init sits in the cgroup v2 root, with a readable stat,
// still runs the container but writes no unit state: the hierarchy root is
// never published as the unit's cgroup.
func TestRuntime_WritesAndRemovesUnitState_NoneWhenInitInCgroupRoot(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t)
	// The fake engine gives the first container it starts pid 1000.
	fakeUnitProc(t, 1000)
	require.NoError(t, os.WriteFile(filepath.Join(procRoot, "1000", "cgroup"), []byte("0::/\n"), 0o644))
	created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: "rootcg", Image: "alpine:latest"})
	require.NoError(t, err)

	require.NoError(t, rt.StartContainer(ctx, created.ID))
	_, err = os.Stat(filepath.Join(rt.bundlesDir(), created.ID, unitStateFile))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// A unit state file that is corrupt, foreign or unreadable costs its own
// container its unit state, never its place in the listing: the clean-up
// reaches a container only through the listing.
func TestListLeftovers_KeepsContainerWithBadUnitState(t *testing.T) {
	ctx := context.Background()
	rt, doubles := newTestRuntimeWithBackends(t)

	ids := map[string]string{}
	for _, name := range []string{"healthy", "malformed", "foreign", "unreadable"} {
		created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: name, Image: "alpine:latest"})
		require.NoError(t, err)
		ids[name] = created.ID
	}
	bundle := func(name string) string { return filepath.Join(rt.bundlesDir(), ids[name]) }

	healthy := validUnitState(bundle("healthy"))
	require.NoError(t, writeUnitState(bundle("healthy"), healthy))
	require.NoError(t, os.WriteFile(filepath.Join(bundle("malformed"), unitStateFile), []byte(`{"kind":`), 0o600))
	foreign := validUnitState(bundle("foreign"))
	foreign.Version = unitStateVersion + 1
	data, err := json.Marshal(foreign)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(bundle("foreign"), unitStateFile), data, 0o600))
	// A directory in the file's place cannot be read, even by root.
	require.NoError(t, os.Mkdir(filepath.Join(bundle("unreadable"), unitStateFile), 0o700))

	later, err := NewRuntime(ctx, rt.config, withBackends(&backends{
		engine: newFakeEngine(),
		images: doubles.images,
		rootfs: doubles.rootfs,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, later.Close()) })

	leftovers, err := later.ListLeftovers()
	require.NoError(t, err)
	require.Len(t, leftovers, 4, "every container with a valid record is listed")
	byID := map[string]LeftoverContainer{}
	for _, leftover := range leftovers {
		byID[leftover.ID] = leftover
	}

	got := byID[ids["healthy"]]
	assert.Equal(t, healthy, got.Unit)
	assert.NoError(t, got.unitErr)

	for _, name := range []string{"malformed", "foreign", "unreadable"} {
		got, ok := byID[ids[name]]
		require.True(t, ok, "%s container listed", name)
		assert.Nil(t, got.Unit, "%s container offers no unit state", name)
		assert.Error(t, got.unitErr, "%s container carries its unit state error", name)
		assert.NotErrorIs(t, got.unitErr, fs.ErrNotExist, name)
	}
	assert.ErrorIs(t, byID[ids["malformed"]].unitErr, errUnitStateInvalid)
	assert.ErrorIs(t, byID[ids["foreign"]].unitErr, errUnitStateInvalid)
}

// An attached start sends the init's stdout to the caller and leaves its
// stderr on the bundle's log, so its unit state names the stderr log only.
func TestRuntime_AttachedStartRecordsStderrLogOnly(t *testing.T) {
	ctx := context.Background()
	rt, _ := newTestRuntimeWithBackends(t)
	fakeUnitProc(t, 1000)

	created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: "attached", Image: "alpine:latest"})
	require.NoError(t, err)
	attached, err := rt.StartAttached(ctx, created.ID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = attached.Stdin.Close(); _ = attached.Stdout.Close() })

	unit, err := readUnitState(filepath.Join(rt.bundlesDir(), created.ID), created.ID)
	require.NoError(t, err)
	assert.Equal(t, 1000, unit.InitPID)
	assert.Empty(t, unit.StdoutLog)
	assert.Equal(t, filepath.Join(rt.bundlesDir(), created.ID, stderrLogName), unit.StderrLog)
}

// A failure after the rename published the file leaves no record a later
// process could adopt by.
func TestWriteUnitState_FailureAfterRenameLeavesNoUsableRecord(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))

	syncErr := errors.New("sync failed")
	saved := syncUnitStateDir
	syncUnitStateDir = func(string) error { return syncErr }
	t.Cleanup(func() { syncUnitStateDir = saved })

	err := writeUnitState(bundleDir, validUnitState(bundleDir))
	require.ErrorIs(t, err, syncErr)

	got, err := readUnitState(bundleDir, "c0ffee")
	assert.Nil(t, got)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	entries, err := os.ReadDir(bundleDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing of the write is left in the bundle")
}
