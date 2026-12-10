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

// Package main provides extended coverage for init.go: every PEM block
// type, every signing algorithm, the writeFileSecure permission contract,
// and the enroll-external-officer ReadFile error branches.
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// writeFileSecure: 0600 permission contract
// =============================================================================

// TestWriteFileSecure_PermsAre0600 verifies the file is created with mode
// 0600 (owner read/write only) so credential material does not leak. The
// runtime is Unix in CI; on the off chance umask trims a bit, mask the
// FileMode to permission bits before comparing.
func TestWriteFileSecure_PermsAre0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.bin")
	require.NoError(t, writeFileSecure(path, []byte("topsecret")))

	st, err := os.Stat(path)
	require.NoError(t, err)
	// Mask off the file-type bits; only the permission bits matter.
	mode := st.Mode().Perm()
	assert.Equal(t, os.FileMode(0o600), mode,
		"writeFileSecure must create mode-0600 files, got %v", mode)

	// And confirm the contents round-trip.
	got, rerr := os.ReadFile(path)
	require.NoError(t, rerr)
	assert.Equal(t, "topsecret", string(got))
}

// TestWriteFileSecure_WrapsWriteError wraps an os.WriteFile failure in
// the typed InitWriteFileError when the parent directory does not exist.
func TestWriteFileSecure_WrapsWriteError(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "missing", "file.bin")
	err := writeFileSecure(bad, []byte("x"))
	require.Error(t, err)
	var typed *InitWriteFileError
	require.ErrorAs(t, err, &typed)
	assert.Equal(t, bad, typed.Path)
}
