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

package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// lockEmbeddedMarker takes the exclusive lock on the embedded CLI's marker
// file, failing at once when another holder has it. Closing f releases it.
func lockEmbeddedMarker(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

// embeddedDirUnsafe says why the embedded CLI must not keep its store in the
// directory info describes, whatever its mode, or returns "": another user owns
// it. claimEmbeddedDataDir checks the mode.
func embeddedDirUnsafe(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int64(st.Uid) != int64(os.Geteuid()) {
		return "it belongs to another user"
	}
	return ""
}
