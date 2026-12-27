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
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requireCommandRefused runs one CLI invocation in its own process and
// requires exit code 1, the refusal of the named verb, and none of the lines
// a command prints when its verb succeeded.
func requireCommandRefused(t *testing.T, verb string, args ...string) {
	t.Helper()
	out, err := runCLIProcess(t, args...)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "the command must exit non-zero: %s", out)
	assert.Equal(t, 1, exit.ExitCode(), out)
	assert.Contains(t, out, verb)
	assert.Contains(t, out, "not yet implemented")
	for _, line := range []string{
		"Upgrade operation started", "Upgrade Started", "Upgrade Status", "Operation ID:",
	} {
		assert.NotContains(t, out, line)
	}
}

// The upgrade commands reach the real service of an embedded node, which
// refuses both verbs: each command exits non-zero and prints no operation.
func TestUpgradeCommands_RefusedExitNonZero(t *testing.T) {
	cases := map[string]struct {
		verb string
		args []string
	}{
		"start":  {"UpgradeNode", []string{"start", "v2.0.0", "--node-id", "1"}},
		"status": {"GetUpgradeStatus", []string{"status", "--operation", "upgrade-1"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--transport", "embedded", "--address", "127.0.0.1:1", "upgrade"}, tc.args...)
			requireCommandRefused(t, tc.verb, args...)
		})
	}
}
