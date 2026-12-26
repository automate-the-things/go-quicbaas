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

//go:build unix

package containerruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readUnitStateWithin runs readUnitState and fails the test when it has not
// returned within a few seconds: a reader that blocks would stall the sweep.
func readUnitStateWithin(t *testing.T, bundleDir, id string) (*unitState, error) {
	t.Helper()
	type result struct {
		state *unitState
		err   error
	}
	done := make(chan result, 1)
	go func() {
		state, err := readUnitState(bundleDir, id)
		done <- result{state, err}
	}()
	select {
	case got := <-done:
		return got.state, got.err
	case <-time.After(5 * time.Second):
		t.Fatal("readUnitState blocked")
		return nil, nil
	}
}

// A unit state file that is a FIFO, a symbolic link or too large is refused
// as invalid, and the read never blocks on it.
func TestUnitState_RefusesNonRegularFile(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))
	path := filepath.Join(bundleDir, unitStateFile)

	t.Run("fifo without a writer", func(t *testing.T) {
		require.NoError(t, syscall.Mkfifo(path, 0o600))
		t.Cleanup(func() { _ = os.Remove(path) })
		got, err := readUnitStateWithin(t, bundleDir, "c0ffee")
		require.ErrorIs(t, err, errUnitStateInvalid)
		assert.ErrorIs(t, err, errNotRegularFile)
		assert.Nil(t, got)
	})

	t.Run("symlink to a valid state outside the bundle", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), unitStateFile)
		data, err := json.Marshal(validUnitState(bundleDir))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(outside, data, 0o600))
		require.NoError(t, os.Symlink(outside, path))
		t.Cleanup(func() { _ = os.Remove(path) })
		got, err := readUnitStateWithin(t, bundleDir, "c0ffee")
		require.ErrorIs(t, err, errUnitStateInvalid)
		assert.ErrorIs(t, err, errNotRegularFile)
		assert.Nil(t, got)
	})

	t.Run("larger than the bound", func(t *testing.T) {
		data, err := json.Marshal(validUnitState(bundleDir))
		require.NoError(t, err)
		// Valid JSON padded with whitespace past the bound.
		data = append(data, bytes.Repeat([]byte(" "), maxUnitStateSize)...)
		require.NoError(t, os.WriteFile(path, data, 0o600))
		t.Cleanup(func() { _ = os.Remove(path) })
		got, err := readUnitStateWithin(t, bundleDir, "c0ffee")
		require.ErrorIs(t, err, errUnitStateInvalid)
		assert.Nil(t, got)
	})
}

// A log the unit state names that is a symbolic link out of the bundle, or
// anything but a regular file, makes the unit state invalid; a missing log
// does not.
func TestUnitState_RefusesLogOutsideBundle(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "c0ffee")
	require.NoError(t, os.Mkdir(bundleDir, 0o700))
	require.NoError(t, writeUnitState(bundleDir, validUnitState(bundleDir)))
	outside := filepath.Join(t.TempDir(), "outside.log")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))

	_, err := readUnitState(bundleDir, "c0ffee")
	require.NoError(t, err, "missing logs are accepted")

	for _, name := range []string{stdoutLogName, stderrLogName} {
		t.Run(name+" symlink", func(t *testing.T) {
			log := filepath.Join(bundleDir, name)
			require.NoError(t, os.Symlink(outside, log))
			t.Cleanup(func() { _ = os.Remove(log) })
			got, err := readUnitState(bundleDir, "c0ffee")
			require.ErrorIs(t, err, errUnitStateInvalid)
			assert.ErrorIs(t, err, errNotRegularFile)
			assert.Nil(t, got)
		})
		t.Run(name+" fifo", func(t *testing.T) {
			log := filepath.Join(bundleDir, name)
			require.NoError(t, syscall.Mkfifo(log, 0o600))
			t.Cleanup(func() { _ = os.Remove(log) })
			got, err := readUnitStateWithin(t, bundleDir, "c0ffee")
			require.ErrorIs(t, err, errUnitStateInvalid)
			assert.Nil(t, got)
		})
	}

	for _, name := range []string{stdoutLogName, stderrLogName} {
		require.NoError(t, os.WriteFile(filepath.Join(bundleDir, name), nil, 0o600))
	}
	_, err = readUnitState(bundleDir, "c0ffee")
	require.NoError(t, err, "regular logs in the bundle are accepted")
}

// The runtime opens and reads a bundle's logs only as regular files in the
// bundle: a symbolic link is neither written through nor read through, and
// a FIFO never blocks.
func TestContainerLogs_StayInBundle(t *testing.T) {
	bundleDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.log")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	log := filepath.Join(bundleDir, stdoutLogName)
	require.NoError(t, os.Symlink(outside, log))

	_, err := openContainerLogs(bundleDir)
	require.ErrorIs(t, err, errNotRegularFile)
	_, err = readContainerLog(log)
	require.ErrorIs(t, err, errNotRegularFile)
	data, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "secret", string(data), "nothing was written through the link")

	require.NoError(t, os.Remove(log))
	require.NoError(t, syscall.Mkfifo(log, 0o600))
	done := make(chan error, 1)
	go func() {
		_, err := readContainerLog(log)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorIs(t, err, errNotRegularFile)
	case <-time.After(5 * time.Second):
		t.Fatal("readContainerLog blocked on a FIFO")
	}
	_, err = openContainerLogs(bundleDir)
	require.Error(t, err, "a FIFO log without a reader is not opened")
}

// A leftover whose unit state is a FIFO no process writes is still listed,
// without a unit state: the sweep reaches its clean-up.
func TestListLeftovers_FIFOUnitStateDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	rt, doubles := newTestRuntimeWithBackends(t)
	created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: "fifo", Image: "alpine:latest"})
	require.NoError(t, err)
	require.NoError(t, syscall.Mkfifo(filepath.Join(rt.bundlesDir(), created.ID, unitStateFile), 0o600))

	later, err := NewRuntime(ctx, rt.config, withBackends(&backends{
		engine: newFakeEngine(),
		images: doubles.images,
		rootfs: doubles.rootfs,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, later.Close()) })

	done := make(chan struct{})
	var leftovers []LeftoverContainer
	go func() {
		defer close(done)
		leftovers, err = later.ListLeftovers()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ListLeftovers blocked on a FIFO unit state")
	}
	require.NoError(t, err)
	require.Len(t, leftovers, 1)
	assert.Nil(t, leftovers[0].Unit)
	assert.ErrorIs(t, leftovers[0].unitErr, errUnitStateInvalid)
}

// A container record that is a FIFO or a symbolic link is refused: the
// listing neither blocks on it nor reads through it, and reports the error.
func TestListLeftovers_RecordThatIsNotARegularFileIsRefused(t *testing.T) {
	for name, replace := range map[string]func(t *testing.T, path string){
		"fifo": func(t *testing.T, path string) {
			require.NoError(t, os.Remove(path))
			require.NoError(t, syscall.Mkfifo(path, 0o600))
		},
		"symlink": func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			outside := filepath.Join(t.TempDir(), containerRecordFile)
			require.NoError(t, os.WriteFile(outside, data, 0o600))
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Symlink(outside, path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rt, doubles := newTestRuntimeWithBackends(t)
			created, err := rt.CreateContainer(ctx, &ContainerConfig{Name: name, Image: "alpine:latest"})
			require.NoError(t, err)
			replace(t, filepath.Join(rt.bundlesDir(), created.ID, containerRecordFile))

			later, err := NewRuntime(ctx, rt.config, withBackends(&backends{
				engine: newFakeEngine(),
				images: doubles.images,
				rootfs: doubles.rootfs,
			}))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, later.Close()) })

			done := make(chan error, 1)
			go func() {
				_, listErr := later.ListLeftovers()
				done <- listErr
			}()
			select {
			case listErr := <-done:
				require.ErrorIs(t, listErr, errNotRegularFile)
			case <-time.After(5 * time.Second):
				t.Fatal("ListLeftovers blocked on the container record")
			}
		})
	}
}
