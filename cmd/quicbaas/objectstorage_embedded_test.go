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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useEmbeddedObjectCLI points the object verbs at --transport embedded with
// the real SDK client and the production release, with --data-dir in a
// temporary directory, restoring every global in t.Cleanup. It returns the
// state directory the embedded node keeps its catalog and objects in.
func useEmbeddedObjectCLI(t *testing.T) string {
	t.Helper()
	useFakeObjectSDK(t, &fakeObjectSDK{})
	origAddr, origTransport, origTimeout, origDataDir := address, transport, globalTimeout, dataDir
	origClient, origCfg := objectSDKClient, cfg
	t.Cleanup(func() {
		releaseObjectSDKClient()
		cfg = origCfg
		address, transport, globalTimeout, dataDir = origAddr, origTransport, origTimeout, origDataDir
		objectSDKClient = origClient
	})
	require.NoError(t, shutdownEmbeddedServer())
	objectSDKClient = nil
	cfg = nil // no loaded configuration: --data-dir decides
	address, transport, globalTimeout = "embedded", "embedded", 30*time.Second
	dataDir = t.TempDir()
	objectSDKClientFactory = createSDKObjectStorageClient
	return embeddedObjectStateDir()
}

// P0: an object put by one embedded invocation is there for the next. Each
// verb runs the production release, which stops the in-process node, so the
// get below runs on a node started afresh over the same data directory.
func TestObjectCLI_EmbeddedPutThenGet(t *testing.T) {
	stateDir := useEmbeddedObjectCLI(t)

	dir := t.TempDir()
	in := filepath.Join(dir, "in.bin")
	out := filepath.Join(dir, "out.bin")
	want := []byte("embedded object bytes")
	require.NoError(t, os.WriteFile(in, want, 0600))

	objectFile = in
	require.NoError(t, runObjectPutCommand(nil, []string{"docs/a.txt"}))
	require.Nil(t, embeddedServerHolder.Load(), "the put's release stops the node")

	objectFile, objectOutputPath = "", out
	require.NoError(t, runObjectGetCommand(nil, []string{"docs/a.txt"}))
	require.Nil(t, embeddedServerHolder.Load(), "the get's release stops the node")

	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.DirExists(t, filepath.Join(stateDir, "objects"), "the objects live under the data directory")
}

// P1: the embedded node keeps its objects under the configured
// storage.data_dir, whether QUICBAAS_STORAGE_DATA_DIR or the config file sets
// it, and --data-dir on the command line still wins.
func TestObjectCLI_EmbeddedUsesConfiguredDataDir(t *testing.T) {
	loadConfig := func(t *testing.T, file, env string) {
		t.Helper()
		useEmbeddedObjectCLI(t)
		rebind := func() {
			resetViper(t) // also restores cfgFile when the test ends
			for key, flag := range map[string]string{
				"logging.level": "log-level", "logging.file": "log-file",
				"security.fips_mode": "fips", "storage.data_dir": "data-dir",
			} {
				require.NoError(t, viper.BindPFlag(key, rootCmd.PersistentFlags().Lookup(flag)))
			}
		}
		// The cleanup leaves the global viper as init() did, so a later test
		// sees neither this test's file nor a viper without its bindings.
		t.Cleanup(rebind)
		rebind()
		// An earlier test may have parsed --data-dir, and a changed flag
		// outranks the environment and the file.
		flag := rootCmd.PersistentFlags().Lookup("data-dir")
		changed := flag.Changed
		t.Cleanup(func() { flag.Changed = changed })
		flag.Changed = false
		cfgFile = filepath.Join(t.TempDir(), "config.yaml")
		require.NoError(t, os.WriteFile(cfgFile, []byte(file), 0600))
		if env != "" {
			t.Setenv("QUICBAAS_STORAGE_DATA_DIR", env)
		}
		// initConfig resolves the server address from the flag's default, as a
		// real --transport embedded invocation does; keep the embedded one.
		origAddr, origTransport := address, transport
		address = rootCmd.PersistentFlags().Lookup("address").DefValue
		require.NoError(t, initConfig(rootCmd))
		address, transport = origAddr, origTransport
	}
	putThenGet := func(t *testing.T, dir string) {
		t.Helper()
		in, out := filepath.Join(t.TempDir(), "in.bin"), filepath.Join(t.TempDir(), "out.bin")
		require.NoError(t, os.WriteFile(in, []byte("configured"), 0600))
		objectFile = in
		require.NoError(t, runObjectPutCommand(nil, []string{"docs/c.txt"}))
		objectFile, objectOutputPath = "", out
		require.NoError(t, runObjectGetCommand(nil, []string{"docs/c.txt"}))
		got, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, "configured", string(got))
		assert.DirExists(t, filepath.Join(dir, "embedded", "objects"))
		assert.NoDirExists(t, filepath.Join(dataDir, "embedded"), "nothing goes to the flag's default")
	}

	t.Run("environment", func(t *testing.T) {
		dir := t.TempDir()
		loadConfig(t, "{}\n", dir)
		putThenGet(t, dir)
	})
	t.Run("config file", func(t *testing.T) {
		dir := t.TempDir()
		loadConfig(t, "storage:\n  data_dir: "+dir+"\n", "")
		putThenGet(t, dir)
	})
	t.Run("flag wins", func(t *testing.T) {
		flag := rootCmd.PersistentFlags().Lookup("data-dir")
		orig, dir := flag.Value.String(), t.TempDir()
		t.Cleanup(func() { require.NoError(t, flag.Value.Set(orig)) })
		loadConfig(t, "{}\n", "")
		require.NoError(t, rootCmd.PersistentFlags().Set("data-dir", dir))
		t.Setenv("QUICBAAS_STORAGE_DATA_DIR", t.TempDir())
		require.NoError(t, viper.Unmarshal(cfg))
		assert.Equal(t, filepath.Join(dir, "embedded"), embeddedObjectStateDir())
	})
}

// A verb releases its client on success and on error: the node stops and the
// client closes, and the node's state directory stays for the next verb.
func TestObjectCLI_EmbeddedVerbReleasesNode(t *testing.T) {
	stateDir := useEmbeddedObjectCLI(t)

	in := filepath.Join(t.TempDir(), "in.bin")
	require.NoError(t, os.WriteFile(in, []byte("x"), 0600))
	objectFile = in
	require.NoError(t, runObjectPutCommand(nil, []string{"docs/b.txt"}))
	assert.DirExists(t, stateDir, "a successful verb keeps the node's state")
	assert.Nil(t, embeddedServerHolder.Load(), "a successful verb stops the node")
	assert.Nil(t, objectSDKClient, "a successful verb closes its client")
	assert.Empty(t, embeddedStateDir, "a released verb leaves no state dir for other commands")

	objectFile, objectOutputPath = "", filepath.Join(t.TempDir(), "out.bin")
	require.Error(t, runObjectGetCommand(nil, []string{"docs/missing.txt"}))
	assert.Nil(t, embeddedServerHolder.Load(), "a failed verb stops the node")
	assert.Nil(t, objectSDKClient, "a failed verb closes its client")
}
