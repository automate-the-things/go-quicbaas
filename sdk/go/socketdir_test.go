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

package quicbaas

import (
	"os"
	"testing"
)

// shortSocketDir returns a fresh directory directly under /tmp for a test
// that binds a Unix socket in it. t.TempDir() lives under TMPDIR, which on
// the CI runner (/home/runner/_work/_temp/<TestName><digits>/) is long
// enough to push a socket path past Linux's 107-byte sun_path limit, and
// bind then fails with "invalid argument". The directory is removed when
// the test ends.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "qbs")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
