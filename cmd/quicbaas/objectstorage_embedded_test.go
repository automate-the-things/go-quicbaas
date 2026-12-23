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
	origClient := objectSDKClient
	t.Cleanup(func() {
		releaseObjectSDKClient()
		address, transport, globalTimeout, dataDir = origAddr, origTransport, origTimeout, origDataDir
		objectSDKClient = origClient
	})
	require.NoError(t, shutdownEmbeddedServer())
	objectSDKClient = nil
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
