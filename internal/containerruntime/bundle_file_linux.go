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
	"fmt"
	"io/fs"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// procSelfFD is the directory whose entries reopen this process's file
// descriptors. It is the kernel's proc filesystem, not procRoot: the
// descriptors are this process's own.
const procSelfFD = "/proc/self/fd"

// openRegularNoFollow opens path for reading only when it is a regular file,
// without following a symbolic link in its last element. It pins the entry
// with O_PATH, which never calls a device driver's or FIFO's open, inspects
// it, and only then opens the pinned file for I/O through /proc/self/fd, so
// the file read is the one inspected even if the entry is swapped.
func openRegularNoFollow(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = unix.Close(fd) }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, &fs.PathError{Op: "fstat", Path: path, Err: err}
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("%s: %w: file type %#o", path, errNotRegularFile, stat.Mode&unix.S_IFMT)
	}
	file, err := os.OpenFile(procSelfFD+"/"+strconv.Itoa(fd), os.O_RDONLY, 0) // #nosec G304 -- reopens the regular file just pinned in the runtime's own bundle directory.
	if err != nil {
		// The cause is not wrapped: a missing /proc entry must not read as a
		// missing bundle file.
		return nil, fmt.Errorf("reopen %s: %s", path, err.Error())
	}
	return file, nil
}
