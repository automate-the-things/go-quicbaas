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
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// useEmbeddedObjectCLI points the object verbs at --transport embedded with
// the real SDK client and the production release, with storage.data_dir in a
// temporary directory and no store named by --data-dir or
// QUICBAAS_EMBEDDED_DATA_DIR, restoring every global in t.Cleanup. It returns
// the state directory the embedded node keeps its catalog and objects in.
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
	// An earlier test may have parsed --data-dir, and a changed flag names the
	// store ahead of the environment and the object verbs' own directory.
	t.Setenv(embeddedDataDirEnv, "")
	flag := rootCmd.PersistentFlags().Lookup("data-dir")
	changed := flag.Changed
	t.Cleanup(func() { flag.Changed = changed })
	flag.Changed = false
	require.NoError(t, shutdownEmbeddedServer())
	objectSDKClient = nil
	cfg = nil // no loaded configuration: dataDir decides
	address, transport, globalTimeout = "embedded", "embedded", 30*time.Second
	dataDir = t.TempDir()
	objectSDKClientFactory = createSDKObjectStorageClient
	// --tenant at its default: the embedded caller acts for the system tenant.
	tenantFlag := rootCmd.PersistentFlags().Lookup("tenant")
	tenantChanged := tenantFlag.Changed
	t.Cleanup(func() { tenantFlag.Changed = tenantChanged })
	globalTenantID, tenantFlag.Changed = qrdbsdk.SystemTenantID, false
	return embeddedObjectStateDir()
}

// putEmbeddedObject runs one object put invocation storing content under key.
func putEmbeddedObject(t *testing.T, key, content string) {
	t.Helper()
	in := filepath.Join(t.TempDir(), "in.bin")
	require.NoError(t, os.WriteFile(in, []byte(content), 0600))
	objectFile, objectOutputPath = in, ""
	require.NoError(t, runObjectPutCommand(nil, []string{key}))
}

// getEmbeddedObject runs one object get invocation and returns what it read.
func getEmbeddedObject(t *testing.T, key string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.bin")
	objectFile, objectOutputPath = "", out
	require.NoError(t, runObjectGetCommand(nil, []string{key}))
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	return string(got)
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

// The objects an embedded store keeps on disk are encrypted: no file under
// objects/ holds the content that was put, and a get returns it, also from a
// node started afresh over the same store.
func TestObjectCLI_EmbeddedObjectsEncryptedOnDisk(t *testing.T) {
	stateDir := useEmbeddedObjectCLI(t)
	const content = "plaintext-marker-the-disk-must-not-hold"
	putEmbeddedObject(t, "docs/secret.txt", content)

	files := 0
	require.NoError(t, filepath.WalkDir(filepath.Join(stateDir, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		assert.NotContains(t, string(raw), content, "%s holds the plaintext", path)
		return nil
	}))
	assert.Positive(t, files, "the object is a file under objects/")

	assert.Equal(t, content, getEmbeddedObject(t, "docs/secret.txt"))
}

// P1: the embedded node keeps its objects under the configured
// storage.data_dir, whether QUICBAAS_STORAGE_DATA_DIR or the config file sets
// it, and --data-dir on the command line still wins and names the store.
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
	putThenGet := func(t *testing.T, store string) {
		t.Helper()
		putEmbeddedObject(t, "docs/c.txt", "configured")
		assert.Equal(t, "configured", getEmbeddedObject(t, "docs/c.txt"))
		assert.DirExists(t, filepath.Join(store, "objects"))
		assert.NoDirExists(t, filepath.Join(dataDir, "embedded"), "nothing goes to the flag's default")
	}

	t.Run("environment", func(t *testing.T) {
		dir := t.TempDir()
		loadConfig(t, "{}\n", dir)
		putThenGet(t, filepath.Join(dir, "embedded"))
	})
	t.Run("config file", func(t *testing.T) {
		dir := t.TempDir()
		loadConfig(t, "storage:\n  data_dir: "+dir+"\n", "")
		putThenGet(t, filepath.Join(dir, "embedded"))
	})
	t.Run("flag wins", func(t *testing.T) {
		flag := rootCmd.PersistentFlags().Lookup("data-dir")
		orig, dir := flag.Value.String(), ownerOnlyDir(t)
		t.Cleanup(func() { require.NoError(t, flag.Value.Set(orig)) })
		loadConfig(t, "{}\n", "")
		require.NoError(t, rootCmd.PersistentFlags().Set("data-dir", dir))
		configured := t.TempDir()
		t.Setenv("QUICBAAS_STORAGE_DATA_DIR", configured)
		require.NoError(t, viper.Unmarshal(cfg))
		assert.Equal(t, filepath.Join(dir, "embedded"), embeddedObjectStateDir())

		putThenGet(t, dir) // the flag names the store itself
		entries, err := os.ReadDir(configured)
		require.NoError(t, err)
		assert.Empty(t, entries, "nothing goes to the configured storage.data_dir")
	})
}

// The caller of an embedded object verb does not follow --tenant: over one
// store, a second invocation that only changes the flag reads, lists and
// deletes nothing of another tenant, and the object stays for its owner.
func TestObjectCLI_EmbeddedTenantFlagIsNotTheCaller(t *testing.T) {
	useEmbeddedObjectCLI(t)
	putEmbeddedObject(t, "docs/a.txt", "the operator's")

	flag := rootCmd.PersistentFlags().Lookup("tenant")
	origTenant, origChanged := globalTenantID, flag.Changed
	origPermanent := objectDeletePermanent
	t.Cleanup(func() { globalTenantID, flag.Changed, objectDeletePermanent = origTenant, origChanged, origPermanent })
	in := filepath.Join(t.TempDir(), "in.bin")
	require.NoError(t, os.WriteFile(in, []byte("planted"), 0600))
	objectOutputPath, objectDeletePermanent = filepath.Join(t.TempDir(), "out.bin"), true
	globalTenantID, flag.Changed = "tenant-b", true
	for name, verb := range map[string]func() error{
		"put":            func() error { objectFile = in; return runObjectPutCommand(nil, []string{"docs/b.txt"}) },
		"get":            func() error { objectFile = ""; return runObjectGetCommand(nil, []string{"docs/a.txt"}) },
		"head":           func() error { return runObjectHeadCommand(nil, []string{"docs/a.txt"}) },
		"delete":         func() error { return runObjectDeleteCommand(nil, []string{"docs/a.txt"}) },
		"list":           func() error { return runObjectListCommand(nil, []string{"docs"}) },
		"list-by-tenant": func() error { return runObjectListByTenantCommand(nil, nil) },
	} {
		err := verb()
		assert.Error(t, err, name)
		assert.True(t, sdkerrors.IsForbidden(err), "%s: got %v, want a refusal of the other tenant", name, err)
	}

	globalTenantID, flag.Changed = origTenant, origChanged
	assert.Equal(t, "the operator's", getEmbeddedObject(t, "docs/a.txt"))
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

// The object verbs and the other verbs share the store that
// QUICBAAS_EMBEDDED_DATA_DIR names: neither refuses what the other wrote, and
// both read their own data back.
func TestObjectCLI_EmbeddedSharesNamedStore(t *testing.T) {
	stateDir := useEmbeddedObjectCLI(t)
	store := ownerOnlyDir(t)
	t.Setenv(embeddedDataDirEnv, store)
	origFactory := policyDocumentsClientFactory
	policyDocumentsClientFactory = createSDKPolicyDocumentsClient
	// The object verbs release their node; a policy verb leaves that to the
	// process, so its invocation ends here.
	endInvocation := func() {
		resetSDKClient()
		require.NoError(t, shutdownEmbeddedServer())
	}
	t.Cleanup(func() {
		policyDocumentsClientFactory = origFactory
		endInvocation()
	})
	resetSDKClient()

	putEmbeddedObject(t, "docs/shared.txt", "shared store")
	assert.DirExists(t, filepath.Join(store, "objects"), "the objects live in the named store")
	assert.NoDirExists(t, stateDir, "the object verbs' own directory is not used")

	out, err := runPolicyCommand("put", "intake", "shared-store", "--version", "1", "--spec", `{"intake":"open"}`)
	require.NoError(t, err, out)
	endInvocation()
	out, err = runPolicyCommand("get", "intake", "shared-store", "--output", "json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"open"`)
	endInvocation()

	assert.Equal(t, "shared store", getEmbeddedObject(t, "docs/shared.txt"))
}

// With no store named, the object verbs claim their own directory like any
// other persistent store: it carries the marker, and a verb is refused while
// another holder has its lock.
func TestObjectCLI_EmbeddedClaimsOwnStore(t *testing.T) {
	stateDir := useEmbeddedObjectCLI(t)
	putEmbeddedObject(t, "docs/claimed.txt", "claimed")

	marker := filepath.Join(stateDir, embeddedDataDirMarker)
	content, err := os.ReadFile(marker)
	require.NoError(t, err, "the store carries the marker")
	assert.Equal(t, embeddedCLITrustDomain, string(content))

	holder, err := os.OpenFile(marker, os.O_RDWR, 0600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Close() })
	require.NoError(t, lockEmbeddedMarker(holder))
	objectFile, objectOutputPath = "", filepath.Join(t.TempDir(), "out.bin")
	err = runObjectGetCommand(nil, []string{"docs/claimed.txt"})
	require.ErrorContains(t, err, "another invocation is using it")

	require.NoError(t, holder.Close())
	assert.Equal(t, "claimed", getEmbeddedObject(t, "docs/claimed.txt"))
}
