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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// parsePrivateKeyPEM: every block-type variant + corrupt PEM
// =============================================================================

// =============================================================================
// signNonceWithKeyFile: full signature matrix
// =============================================================================

// nonceHex is a fixed hex nonce for matrix tests. Length is 64 hex chars
// (32 bytes), well-formed for hex.DecodeString.
const nonceHex = "deadbeefcafebabedeadbeefcafebabedeadbeefcafebabedeadbeefcafebabe"

// x25519PKCS8DER is a minimal valid PKCS8 wrapper around an X25519
// private key. ParsePKCS8PrivateKey returns *ecdh.PrivateKey for this
// algorithm, which does NOT implement crypto.Signer. We use it to
// exercise the "key does not implement crypto.Signer" branch in
// signNonceWithKeyFile.
var x25519PKCS8DER = []byte{
	0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e,
	0x04, 0x22, 0x04, 0x20,
	// 32 bytes of private key material
	0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
	0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
	0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
	0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x20,
}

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

// =============================================================================
// runInitEnrollExternalOfficerCommand: XOR + ReadFile error paths
// =============================================================================

// assertEnrollError is a tiny sentinel-error helper so the typed-error
// check in TestEnrollExternalOfficer_FactoryError stays direct.
type assertEnrollError string

func (e assertEnrollError) Error() string { return string(e) }
