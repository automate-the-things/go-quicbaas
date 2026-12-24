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

//go:build linux

package containerruntime

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// openRegularNoFollowWithin runs openRegularNoFollow and fails the test when
// it has not returned within a few seconds.
func openRegularNoFollowWithin(t *testing.T, path string) (*os.File, error) {
	t.Helper()
	type result struct {
		file *os.File
		err  error
	}
	done := make(chan result, 1)
	go func() {
		file, err := openRegularNoFollow(path)
		done <- result{file, err}
	}()
	select {
	case got := <-done:
		return got.file, got.err
	case <-time.After(5 * time.Second):
		t.Fatal("openRegularNoFollow blocked")
		return nil, nil
	}
}

// On Linux the entry is inspected before it is opened for I/O: a FIFO
// without a writer, whose blocking open would never return, is refused
// without being opened, as is a device node, and a regular file is read.
func TestOpenRegularNoFollow_InspectsBeforeOpening(t *testing.T) {
	dir := t.TempDir()

	t.Run("regular file", func(t *testing.T) {
		path := filepath.Join(dir, "regular")
		require.NoError(t, os.WriteFile(path, []byte("state"), 0o600))
		file, err := openRegularNoFollowWithin(t, path)
		require.NoError(t, err)
		data, err := io.ReadAll(file)
		require.NoError(t, errors.Join(err, file.Close()))
		assert.Equal(t, "state", string(data))
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := openRegularNoFollowWithin(t, filepath.Join(dir, "missing"))
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("fifo without a writer", func(t *testing.T) {
		path := filepath.Join(dir, "fifo")
		require.NoError(t, syscall.Mkfifo(path, 0o600))
		file, err := openRegularNoFollowWithin(t, path)
		assert.ErrorIs(t, err, errNotRegularFile)
		assert.Nil(t, file)
	})

	t.Run("symlink to a regular file", func(t *testing.T) {
		target := filepath.Join(dir, "target")
		require.NoError(t, os.WriteFile(target, []byte("outside"), 0o600))
		path := filepath.Join(dir, "link")
		require.NoError(t, os.Symlink(target, path))
		file, err := openRegularNoFollowWithin(t, path)
		assert.ErrorIs(t, err, errNotRegularFile)
		assert.Nil(t, file)
	})

	t.Run("device node", func(t *testing.T) {
		path := filepath.Join(dir, "device")
		// The null device: harmless if it were opened, refused all the same.
		if err := unix.Mknod(path, unix.S_IFCHR|0o600, int(unix.Mkdev(1, 3))); err != nil {
			t.Skipf("cannot create a device node here: %v", err)
		}
		file, err := openRegularNoFollowWithin(t, path)
		assert.ErrorIs(t, err, errNotRegularFile)
		assert.Nil(t, file)
	})
}
