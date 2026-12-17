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

//go:build unix && !linux

package containerruntime

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// openRegularNoFollow opens path for reading only when it is a regular file,
// without following a symbolic link in its last element. Without O_PATH the
// entry is inspected with Lstat before the open, and the open adds
// O_NONBLOCK so an entry swapped for a FIFO in between never blocks it;
// openBundleFile checks the opened file's type again.
func openRegularNoFollow(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w: mode %s", path, errNotRegularFile, info.Mode().Type())
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- callers pass a file in the runtime's own bundle directory.
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%s: %w: a symbolic link", path, errNotRegularFile)
	}
	return file, err
}
