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
	"syscall"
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

// ownerOnlyDir returns an existing empty directory of mode 0700. t.TempDir()
// itself can be open to group and others, which the embedded CLI refuses.
func ownerOnlyDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "store")
	require.NoError(t, os.Mkdir(dir, 0o700))
	return dir
}

// A missing directory is made with mode 0700. An existing one that group or
// others can reach is refused with its mode left alone, as is one that holds
// another store, one issued under another trust domain, or one another
// invocation is using.
func TestEmbeddedDataDir_Refusals(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	var refused *EmbeddedDataDirRefusedError

	created := filepath.Join(t.TempDir(), "created")
	_, _, err := embeddedDataDirFrom(created)
	require.NoError(t, err)
	info, err := os.Stat(created)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "a new directory is the owner's alone")
	releaseEmbeddedDataDir()

	parent := t.TempDir()
	loose := filepath.Join(parent, "user's loose store")
	require.NoError(t, os.Mkdir(loose, 0o700))
	for _, mode := range []os.FileMode{0o755, 0o750, 0o701} {
		// Chmod, not Mkdir, sets the mode: the umask has no part in it.
		require.NoError(t, os.Chmod(loose, mode))
		_, _, err = embeddedDataDirFrom(loose)
		require.ErrorAs(t, err, &refused, "a directory of mode %04o is refused", mode)
		assert.Contains(t, refused.Reason, fmt.Sprintf("%04o", mode))
		assert.Contains(t, refused.Reason, "chmod 700 '"+parent+`/user'\''s loose store'`, "the repair can be pasted into a shell")
		assert.Contains(t, err.Error(), loose)
		info, err = os.Stat(loose)
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm(), "a refused directory keeps its mode")
		assert.NoFileExists(t, filepath.Join(loose, embeddedDataDirMarker))
	}
	require.NoError(t, os.Chmod(loose, 0o700))
	_, _, err = embeddedDataDirFrom(loose)
	require.NoError(t, err, "narrowed by its owner, the directory is accepted")

	_, _, err = embeddedDataDirFrom(loose)
	require.ErrorAs(t, err, &refused, "a store another invocation holds is refused")
	assert.Contains(t, refused.Reason, "another invocation")
	releaseEmbeddedDataDir()
	_, _, err = embeddedDataDirFrom(loose)
	require.NoError(t, err, "released, the store is the CLI's again")
	releaseEmbeddedDataDir()

	foreign := ownerOnlyDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(foreign, "data"), 0o700))
	_, _, err = embeddedDataDirFrom(foreign)
	require.ErrorAs(t, err, &refused, "a server's store is refused")
	assert.Contains(t, refused.Reason, "not an embedded CLI store")
	assert.NoFileExists(t, filepath.Join(foreign, embeddedDataDirMarker))

	other := ownerOnlyDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(other, embeddedDataDirMarker), []byte("example.org"), 0o600))
	_, _, err = embeddedDataDirFrom(other)
	require.ErrorAs(t, err, &refused, "a store of another trust domain is refused")
	assert.Contains(t, refused.Reason, "example.org")
}

// A refused directory is not the CLI's to change: it keeps the permissions it
// had, whichever check refuses it, so --data-dir naming a shared directory by
// mistake does not lock its other users out. A shared one is refused for its
// mode, whatever it holds; the other checks see only one of mode 0700.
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
			for _, step := range []struct {
				mode   os.FileMode
				reason string
			}{
				{0o755, "its mode is 0755, so group or others can reach it"},
				{0o700, tt.reason},
			} {
				require.NoError(t, os.Chmod(dir, step.mode))

				_, _, err := embeddedDataDirFrom(dir)
				var refused *EmbeddedDataDirRefusedError
				require.ErrorAs(t, err, &refused)
				assert.Contains(t, refused.Reason, step.reason)
				info, err := os.Stat(dir)
				require.NoError(t, err)
				assert.Equal(t, step.mode, info.Mode().Perm(), "the refused directory is unchanged")
			}
		})
	}
}

// TestEmbeddedDataDir_RefusalKeepsMode proves a refused directory is left as
// it was, and that its mode is judged before anything in it is read: open to
// group or others, a directory is refused for its mode and not for what it
// holds.
func TestEmbeddedDataDir_RefusalKeepsMode(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	mode := func(t *testing.T, dir string) os.FileMode {
		t.Helper()
		info, err := os.Stat(dir)
		require.NoError(t, err)
		return info.Mode().Perm()
	}
	for name, tc := range map[string]struct{ file, content, reason string }{
		"foreign file":         {"server.db", "a server's data", "not an embedded CLI store"},
		"another trust domain": {embeddedDataDirMarker, "other.example", "other.example"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := ownerOnlyDir(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0o600))
			var refused *EmbeddedDataDirRefusedError

			require.NoError(t, os.Chmod(dir, 0o755))
			_, _, err := embeddedDataDirFrom(dir)
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, "0755")
			assert.Contains(t, refused.Reason, "chmod 700")
			assert.NotContains(t, refused.Reason, tc.reason, "the mode is checked before the directory is read")
			assert.Equal(t, os.FileMode(0o755), mode(t, dir), "a refused directory keeps its mode")

			require.NoError(t, os.Chmod(dir, 0o700))
			_, _, err = embeddedDataDirFrom(dir)
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, tc.reason)
			assert.Equal(t, os.FileMode(0o700), mode(t, dir), "a refused directory keeps its mode")
		})
	}
	t.Run("empty, then the CLI's own", func(t *testing.T) {
		dir := ownerOnlyDir(t)
		require.NoError(t, os.Chmod(dir, 0o755))
		_, _, err := embeddedDataDirFrom(dir)
		var refused *EmbeddedDataDirRefusedError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Reason, "chmod 700")
		assert.Equal(t, os.FileMode(0o755), mode(t, dir), "a refused directory keeps its mode")
		assert.NoFileExists(t, filepath.Join(dir, embeddedDataDirMarker))

		require.NoError(t, os.Chmod(dir, 0o700))
		for range 2 {
			_, _, err := embeddedDataDirFrom(dir)
			require.NoError(t, err)
			releaseEmbeddedDataDir()
			assert.Equal(t, os.FileMode(0o700), mode(t, dir))
			assert.FileExists(t, filepath.Join(dir, embeddedDataDirMarker))
		}
	})
}

// TestEmbeddedDataDir_OwnerCannotUse proves a directory its owner cannot write
// to is refused with the command that repairs it, whether it was there before
// or the umask narrowed the one the CLI made. It is not parallel: the umask is
// the whole process's, and a parallel test waits until this one has ended.
func TestEmbeddedDataDir_OwnerCannotUse(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	requireRefused := func(t *testing.T, dir string) {
		t.Helper()
		// Writable again, so the temporary directory can be removed.
		t.Cleanup(func() { assert.NoError(t, os.Chmod(dir, 0o700)) })
		_, _, err := embeddedDataDirFrom(dir)
		var refused *EmbeddedDataDirRefusedError
		require.ErrorAs(t, err, &refused)
		assert.Equal(t, "its mode is 0500, so its owner cannot use it; run: chmod 700 '"+dir+"'", refused.Reason)
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o500), info.Mode().Perm(), "a refused directory keeps its mode")
		assert.NoFileExists(t, filepath.Join(dir, embeddedDataDirMarker))
	}
	t.Run("existing", func(t *testing.T) {
		dir := ownerOnlyDir(t)
		require.NoError(t, os.Chmod(dir, 0o500))
		requireRefused(t, dir)
	})
	t.Run("new, narrowed by the umask", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "store")
		old := syscall.Umask(0o200)
		t.Cleanup(func() { syscall.Umask(old) })
		requireRefused(t, dir)
	})
}

// TestEmbeddedDataDir_DashPath proves the command a refusal names works for a
// relative path that starts with a dash, which chmod would read as an option.
func TestEmbeddedDataDir_DashPath(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	t.Chdir(t.TempDir())
	const dir = "-store"
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o755))

	_, _, err := embeddedDataDirFrom(dir)

	var refused *EmbeddedDataDirRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "its mode is 0755, so group or others can reach it; run: chmod 700 './-store'", refused.Reason)
	assert.Equal(t, dir, refused.Dir, "the error names the directory as given")
}
