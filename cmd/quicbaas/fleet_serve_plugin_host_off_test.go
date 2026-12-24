//go:build linux && !quicbaas_plugin_host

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

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

func TestRunFleetServe_PluginHostRefusalWritesNothing(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "work")
	err := runFleetServe(servePluginHostCommand(t, workDir, "plugin_host:\n  enabled: true\n"), nil)
	if !errors.Is(err, pluginhost.ErrNotBuilt) {
		t.Fatalf("err = %v; want pluginhost.ErrNotBuilt", err)
	}
	if _, err := os.Lstat(workDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat(work dir) = %v; want fs.ErrNotExist", err)
	}
}
