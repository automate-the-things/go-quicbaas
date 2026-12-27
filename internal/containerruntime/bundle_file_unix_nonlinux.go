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
	"fmt"
	"os"
)

// openRegularNoFollow opens path for reading only when it is a regular file,
// without following a symbolic link in its last element. Without O_PATH the
// entry is inspected with Lstat before it is opened; the open then refuses a
// symbolic link and does not block, and the caller checks the open file again.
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
