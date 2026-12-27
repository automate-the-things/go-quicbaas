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

//go:build !unix

package containerruntime

import (
	"fmt"
	"io/fs"
	"os"
)

// openNoFollow opens path with flag, refusing a symbolic link in its last
// element. Without O_NOFOLLOW the check is made before the open.
func openNoFollow(path string, flag int, perm fs.FileMode) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w: a symbolic link", path, errNotRegularFile)
	}
	return os.OpenFile(path, flag, perm) // #nosec G304 -- callers pass a file in the runtime's own bundle directory.
}

// openRegularNoFollow opens path for reading only when it is a regular file
// and not a symbolic link. The entry is inspected before it is opened.
func openRegularNoFollow(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w: mode %s", path, errNotRegularFile, info.Mode().Type())
	}
	return openNoFollow(path, os.O_RDONLY, 0)
}
