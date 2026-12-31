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
	// runCLI is what main runs: the process's own shutdown of the embedded
	// node is under test, so the helper adds none of its own.
	os.Exit(runCLI())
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

// embeddedDataDir takes an explicit --data-dir ahead of embeddedDataDirEnv
// and keeps it at exit; storage.data_dir, which a config file or the
// environment sets for a server, is never the CLI's store.
func TestEmbeddedDataDir_ExplicitOnly(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	server := filepath.Join(t.TempDir(), "server-store")
	prev, wasSet := viper.Get("storage.data_dir"), viper.IsSet("storage.data_dir")
	viper.Set("storage.data_dir", server)
	t.Cleanup(func() {
		if wasSet {
			viper.Set("storage.data_dir", prev)
		} else {
			viper.Set("storage.data_dir", nil)
		}
	})

	dir, removeOnExit, err := embeddedDataDirFrom("")
	require.NoError(t, err)
	assert.True(t, removeOnExit, "storage.data_dir alone names no CLI store")
	assert.NotEqual(t, server, dir)
	require.NoError(t, os.RemoveAll(dir))
	assert.NoDirExists(t, server)

	flag := filepath.Join(t.TempDir(), "flag")
	t.Setenv(embeddedDataDirEnv, filepath.Join(t.TempDir(), "env"))
	dir, removeOnExit, err = embeddedDataDirFrom(flag)
	require.NoError(t, err)
	assert.Equal(t, flag, dir)
	assert.False(t, removeOnExit)
}

// A named directory is narrowed to 0700, and one that holds another store,
// one issued under another trust domain, or one another invocation is using
// is refused.
func TestEmbeddedDataDir_Refusals(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	var refused *EmbeddedDataDirRefusedError

	loose := filepath.Join(t.TempDir(), "loose")
	require.NoError(t, os.Mkdir(loose, 0o755))
	_, _, err := embeddedDataDirFrom(loose)
	require.NoError(t, err)
	info, err := os.Stat(loose)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "an existing directory is narrowed")

	_, _, err = embeddedDataDirFrom(loose)
	require.ErrorAs(t, err, &refused, "a store another invocation holds is refused")
	assert.Contains(t, refused.Reason, "another invocation")
	releaseEmbeddedDataDir()
	_, _, err = embeddedDataDirFrom(loose)
	require.NoError(t, err, "released, the store is the CLI's again")
	releaseEmbeddedDataDir()

	foreign := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(foreign, "data"), 0o700))
	_, _, err = embeddedDataDirFrom(foreign)
	require.ErrorAs(t, err, &refused, "a server's store is refused")
	assert.NoFileExists(t, filepath.Join(foreign, embeddedDataDirMarker))

	other := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(other, embeddedDataDirMarker), []byte("example.org"), 0o600))
	_, _, err = embeddedDataDirFrom(other)
	require.ErrorAs(t, err, &refused, "a store of another trust domain is refused")
	assert.Contains(t, refused.Reason, "example.org")
}

// A refused directory is not the CLI's to change: it keeps the permissions it
// had, whichever check refuses it, so --data-dir naming a shared directory by
// mistake does not lock its other users out.
func TestEmbeddedDataDir_RefusalKeepsPermissions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		prepare func(t *testing.T, dir string)
		reason  string
	}{
		{
			name: "holds other data",
			prepare: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600))
			},
			reason: "not an embedded CLI store",
		},
		{
			name: "marked for another trust domain",
			prepare: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, embeddedDataDirMarker), []byte("example.org"), 0o600))
			},
			reason: "example.org",
		},
		{
			name: "used by another invocation",
			prepare: func(t *testing.T, dir string) {
				holder, err := os.Create(filepath.Join(dir, embeddedDataDirMarker))
				require.NoError(t, err)
				t.Cleanup(func() { _ = holder.Close() })
				_, err = holder.WriteString(embeddedCLITrustDomain)
				require.NoError(t, err)
				require.NoError(t, lockEmbeddedMarker(holder))
			},
			reason: "another invocation",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(releaseEmbeddedDataDir)
			dir := t.TempDir()
			tt.prepare(t, dir)
			require.NoError(t, os.Chmod(dir, 0o755))

			_, _, err := embeddedDataDirFrom(dir)
			var refused *EmbeddedDataDirRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, tt.reason)
			info, err := os.Stat(dir)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the refused directory is unchanged")
		})
	}
}

// TestEmbeddedDataDir_RefusalKeepsMode proves a refused directory is left as
// it was: only a directory the CLI goes on to use is narrowed to 0700.
func TestEmbeddedDataDir_RefusalKeepsMode(t *testing.T) {
	mode := func(dir string) os.FileMode {
		info, err := os.Stat(dir)
		require.NoError(t, err)
		return info.Mode().Perm()
	}
	for name, file := range map[string]struct{ name, content string }{
		"foreign file":         {"server.db", "a server's data"},
		"another trust domain": {embeddedDataDirMarker, "other.example"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, file.name), []byte(file.content), 0o600))
			require.NoError(t, os.Chmod(dir, 0o755))

			_, _, err := embeddedDataDirFrom(dir)

			var refused *EmbeddedDataDirRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, os.FileMode(0o755), mode(dir), "a refused directory keeps its mode")
		})
	}
	t.Run("empty, then the CLI's own", func(t *testing.T) {
		dir := t.TempDir()
		for range 2 {
			require.NoError(t, os.Chmod(dir, 0o755))
			_, _, err := embeddedDataDirFrom(dir)
			require.NoError(t, err)
			releaseEmbeddedDataDir()
			assert.Equal(t, os.FileMode(0o700), mode(dir))
		}
	})
}
