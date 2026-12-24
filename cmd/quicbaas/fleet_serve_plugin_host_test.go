//go:build linux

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
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost"
)

// servePluginHostCommand is serveWorkDirCommand with a config file that holds
// body.
func servePluginHostCommand(t *testing.T, workDir, body string) *cobra.Command {
	t.Helper()
	cmd := serveWorkDirCommand(t, workDir)
	if err := cmd.Flags().Set("config", writeServeConfig(t, body)); err != nil {
		t.Fatalf("set --config: %v", err)
	}
	return cmd
}

// TestRunFleetServe_PluginHostSwitch holds the work dir, so a serve that gets
// past the switch stops at the lock.
func TestRunFleetServe_PluginHostSwitch(t *testing.T) {
	workDir := t.TempDir()
	held, err := fleet.LockWorkDir(workDir)
	if err != nil {
		t.Fatalf("LockWorkDir: %v", err)
	}
	t.Cleanup(func() {
		if err := held.Release(); err != nil {
			t.Errorf("Release: %v", err)
		}
	})

	for name, tc := range map[string]struct {
		body    string
		refused bool
	}{
		"on":  {body: "plugin_host:\n  enabled: true\n", refused: !pluginhost.Enabled},
		"off": {body: "plugin_host:\n  enabled: false\n"},
	} {
		t.Run(name, func(t *testing.T) {
			err := runFleetServe(servePluginHostCommand(t, workDir, tc.body), nil)
			if tc.refused {
				if !errors.Is(err, pluginhost.ErrNotBuilt) {
					t.Fatalf("err = %v; want pluginhost.ErrNotBuilt", err)
				}
				if !strings.Contains(err.Error(), "plugin_host.enabled") {
					t.Fatalf("err = %v; want it to name plugin_host.enabled", err)
				}
				return
			}
			var locked *fleet.WorkDirLockedError
			if !errors.As(err, &locked) {
				t.Fatalf("err = %v; want *fleet.WorkDirLockedError", err)
			}
		})
	}
}
