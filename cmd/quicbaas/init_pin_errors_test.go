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
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runInitPINErrorCommand executes cmd with args and returns everything the
// command wrote to stderr together with the error it returned. Cobra's own
// error printing is silenced, so anything on stderr came from the command.
func runInitPINErrorCommand(t *testing.T, cmd *cobra.Command, args []string) (string, error) {
	t.Helper()
	clearPINEnv(t)
	resetInitCeremonyFlags()
	t.Cleanup(resetInitCeremonyFlags)

	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var execErr error
	stderr := captureStderr(t, func() {
		execErr = cmd.Execute()
	})
	return stderr, execErr
}

func TestInitSignCSR_PINErrorPrintedThroughFormatError(t *testing.T) {
	empty := writePINFile(t, "so-pin", "")
	stderr, err := runInitPINErrorCommand(t, newInitSignCSRCommand(),
		[]string{"--username", "alice", "--so-pin-file", empty})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--so-pin-file is empty")
	assert.Contains(t, stderr, "--so-pin-file is empty")
}

func TestInitInitialize_PINErrorPrintedThroughFormatError(t *testing.T) {
	empty := writePINFile(t, "so-pin", "")
	stderr, err := runInitPINErrorCommand(t, newInitInitializeCommand(),
		[]string{"--so-pin-file", empty})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--so-pin-file is empty")
	assert.Contains(t, stderr, "--so-pin-file is empty")
}
