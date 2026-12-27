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

//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockEmbeddedMarker takes the exclusive lock on the embedded CLI's marker
// file, failing at once when another holder has it. Closing f releases it.
//
// A Windows lock also stops other handles reading the locked bytes, so it
// covers one byte far past the marker's content: another invocation can still
// read the marker and reach the lock.
func lockEmbeddedMarker(f *os.File) error {
	beyondContent := &windows.Overlapped{OffsetHigh: 1}
	return windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, beyondContent)
}

// embeddedDirUnsafe finds no fault on Windows: a FileInfo does not carry the
// access list that decides who can write to the directory.
func embeddedDirUnsafe(os.FileInfo) string { return "" }
