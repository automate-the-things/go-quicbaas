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
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cliHelperArgsEnv carries the CLI arguments TestEmbeddedCLIHelperProcess
// runs, as a JSON list, in a child process of the test binary.
const cliHelperArgsEnv = "QUICBAAS_TEST_CLI_HELPER_ARGS"

// TestEmbeddedCLIHelperProcess is not a test of its own: run as a child
// process with cliHelperArgsEnv set, it is one quicbaas CLI invocation, and
// the process exits when the command does.
func TestEmbeddedCLIHelperProcess(t *testing.T) {
	raw := os.Getenv(cliHelperArgsEnv)
	if raw == "" {
		t.Skip("helper process only")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		fmt.Fprintln(os.Stderr, "helper args:", err)
		os.Exit(2)
	}
	rootCmd.SetArgs(args)
	code := 0
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "command failed:", err)
		code = 1
	}
	if err := shutdownEmbeddedServer(); err != nil {
		fmt.Fprintln(os.Stderr, "shutdown:", err)
		code = 1
	}
	os.Exit(code)
}

// runCLIProcess runs one CLI invocation in its own process.
func runCLIProcess(t *testing.T, args ...string) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestEmbeddedCLIHelperProcess$")
	env := []string{cliHelperArgsEnv + "=" + string(raw)}
	for _, kv := range os.Environ() {
		// No store named by the environment: only the arguments name one.
		if len(kv) >= len(embeddedDataDirEnv) && kv[:len(embeddedDataDirEnv)] == embeddedDataDirEnv {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A put and a get in two separate CLI processes share the store --data-dir
// names; without it the second process has a fresh throwaway store and the
// document is not there.
func TestEmbeddedCLI_DataDirFlagAcrossProcesses(t *testing.T) {
	if testing.Short() {
		t.Skip("boots an embedded node in two child processes")
	}
	store := filepath.Join(t.TempDir(), "cli-store")
	base := []string{"--transport", "embedded", "--data-dir", store, "policy"}

	out, err := runCLIProcess(t, append(base, "put", "intake", "data-dir-flag", "--version", "1", "--spec", `{"intake":"open"}`)...)
	require.NoError(t, err, out)
	assert.DirExists(t, filepath.Join(store, "data"), "the store lives under --data-dir and outlives the process")

	out, err = runCLIProcess(t, append(base, "get", "intake", "data-dir-flag", "--output", "json")...)
	require.NoError(t, err, out)
	assert.Contains(t, out, `"open"`)

	out, err = runCLIProcess(t, "--transport", "embedded", "policy", "get", "intake", "data-dir-flag", "--output", "json")
	require.Error(t, err, "without --data-dir the document is not in the second process's store: %s", out)
}

// embeddedDataDir takes storage.data_dir when the invocation sets it, ahead
// of embeddedDataDirEnv, and keeps it at exit.
func TestEmbeddedDataDir_StorageDataDirFirst(t *testing.T) {
	want := filepath.Join(t.TempDir(), "configured")
	t.Setenv(embeddedDataDirEnv, filepath.Join(t.TempDir(), "env"))
	viper.Set("storage.data_dir", want)
	t.Cleanup(func() { viper.Set("storage.data_dir", nil) })
	dir, removeOnExit, err := embeddedDataDir()
	require.NoError(t, err)
	assert.Equal(t, want, dir)
	assert.False(t, removeOnExit)
	assert.DirExists(t, want)
}
