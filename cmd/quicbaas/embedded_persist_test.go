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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEmbeddedDataDir_TempUnlessConfigured pins that the embedded node's store
// is a throwaway temporary directory unless QUICBAAS_EMBEDDED_DATA_DIR names
// one, which is created when missing and never removed.
func TestEmbeddedDataDir_TempUnlessConfigured(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		t.Setenv(embeddedDataDirEnv, "")
		dir, removeOnExit, err := embeddedDataDir()
		require.NoError(t, err)
		t.Cleanup(func() { os.RemoveAll(dir) })
		assert.True(t, removeOnExit)
		assert.DirExists(t, dir)
	})
	t.Run("set", func(t *testing.T) {
		want := filepath.Join(t.TempDir(), "nested", "store")
		t.Setenv(embeddedDataDirEnv, want)
		t.Cleanup(releaseEmbeddedDataDir)
		dir, removeOnExit, err := embeddedDataDir()
		require.NoError(t, err)
		assert.False(t, removeOnExit)
		assert.Equal(t, want, dir)
		assert.DirExists(t, dir)
	})
}

// TestEmbeddedServerConfig_KMSEnabled pins that the CLI's embedded node runs
// KMS, without which the policy document service answers Unavailable.
func TestEmbeddedServerConfig_KMSEnabled(t *testing.T) {
	assert.True(t, embeddedServerConfig(t.TempDir()).KMS.Enabled)
}

// TestEmbeddedCLI_PolicyPutGetAcrossInvocations drives quicbaas policy put
// and get on the embedded transport as two separate invocations: the embedded
// node is shut down between them, as the CLI process exits, and the get reads
// the signed document the put stored in the persistent store.
func TestEmbeddedCLI_PolicyPutGetAcrossInvocations(t *testing.T) {
	// Each invocation is a fresh process: no SDK client and no embedded node
	// carried over from an earlier one.
	endInvocation := func() {
		resetSDKClient()
		require.NoError(t, shutdownEmbeddedServer())
	}
	endInvocation()
	store := ownerOnlyDir(t)
	t.Setenv(embeddedDataDirEnv, store)

	origTransport := transport
	transport = "embedded"
	origFactory := policyDocumentsClientFactory
	policyDocumentsClientFactory = createSDKPolicyDocumentsClient
	t.Cleanup(func() {
		transport = origTransport
		policyDocumentsClientFactory = origFactory
		resetSDKClient()
		_ = shutdownEmbeddedServer()
	})

	out, err := runPolicyCommand("put", "intake", "embedded-persist", "--version", "1", "--spec", `{"intake":"open"}`)
	require.NoError(t, err, out)
	endInvocation()
	assert.DirExists(t, filepath.Join(store, "data"), "shutdown must keep a persistent store")

	out, err = runPolicyCommand("get", "intake", "embedded-persist", "--output", "json")
	require.NoError(t, err, out)
	assert.Contains(t, out, `"intake"`)
	assert.Contains(t, out, `"open"`)
}
