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

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// useEmbeddedObjectCLI points the object verbs at --transport embedded with
// the real SDK client, restoring every global in t.Cleanup. The returned
// pointer holds the temporary directory of the last embedded node a verb
// started.
func useEmbeddedObjectCLI(t *testing.T, keepNode bool) *string {
	t.Helper()
	useFakeObjectSDK(t, &fakeObjectSDK{})
	origAddr, origTransport, origTimeout := address, transport, globalTimeout
	origClient := objectSDKClient
	t.Cleanup(func() {
		releaseObjectSDKClient()
		address, transport, globalTimeout = origAddr, origTransport, origTimeout
		objectSDKClient = origClient
	})
	require.NoError(t, shutdownEmbeddedServer())
	objectSDKClient = nil
	address, transport, globalTimeout = "embedded", "embedded", 30*time.Second

	var tempDir string
	objectSDKClientFactory = func() (quicbaas.ObjectStorageClient, func(), error) {
		client, release, err := createSDKObjectStorageClient()
		if es := embeddedServerHolder.Load(); es != nil {
			tempDir = es.tempDir
		}
		if err != nil || !keepNode {
			return client, release, err
		}
		// The test releases the node itself, after the last verb.
		return client, func() {}, nil
	}
	return &tempDir
}

// Finding 2: the object verbs on --transport embedded reach an object store
// on the in-process node. A put followed by a get through the CLI verbs
// returns the bytes put, instead of service-not-configured.
func TestObjectCLI_EmbeddedPutThenGet(t *testing.T) {
	tempDir := useEmbeddedObjectCLI(t, true)

	dir := t.TempDir()
	in := filepath.Join(dir, "in.bin")
	out := filepath.Join(dir, "out.bin")
	want := []byte("embedded object bytes")
	require.NoError(t, os.WriteFile(in, want, 0600))

	objectFile = in
	require.NoError(t, runObjectPutCommand(nil, []string{"docs/a.txt"}))
	objectFile, objectOutputPath = "", out
	require.NoError(t, runObjectGetCommand(nil, []string{"docs/a.txt"}))

	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	require.NotEmpty(t, *tempDir)
	releaseObjectSDKClient()
	assert.NoDirExists(t, *tempDir, "the release removes the embedded node's directory")
}

// Finding 11: a verb releases its client on success and on error, so an
// embedded invocation leaves no quicbaas-cli-embedded-* directory and no
// running node behind.
func TestObjectCLI_EmbeddedVerbReleasesNode(t *testing.T) {
	tempDir := useEmbeddedObjectCLI(t, false)

	in := filepath.Join(t.TempDir(), "in.bin")
	require.NoError(t, os.WriteFile(in, []byte("x"), 0600))
	objectFile = in
	require.NoError(t, runObjectPutCommand(nil, []string{"docs/b.txt"}))
	require.NotEmpty(t, *tempDir)
	assert.NoDirExists(t, *tempDir, "a successful verb removes the node's directory")
	assert.Nil(t, embeddedServerHolder.Load(), "a successful verb stops the node")
	assert.Nil(t, objectSDKClient, "a successful verb closes its client")

	*tempDir = ""
	objectFile, objectOutputPath = "", filepath.Join(t.TempDir(), "out.bin")
	require.Error(t, runObjectGetCommand(nil, []string{"docs/missing.txt"}))
	require.NotEmpty(t, *tempDir)
	assert.NoDirExists(t, *tempDir, "a failed verb removes the node's directory")
	assert.Nil(t, embeddedServerHolder.Load(), "a failed verb stops the node")
	assert.Nil(t, objectSDKClient, "a failed verb closes its client")
}
