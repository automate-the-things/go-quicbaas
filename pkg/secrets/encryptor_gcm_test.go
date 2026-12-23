// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package secrets

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/fips140"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

var (
	gcmTestKey   = bytes.Repeat([]byte{0x42}, 16)
	gcmTestNonce = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	gcmTestAAD   = []byte("secret/path")
	gcmTestPlain = []byte("the stored secret value")
)

// TestAES128GCMAEAD_DecryptsLegacyCiphertext checks that a ciphertext sealed
// by the earlier cipher.NewGCM code path, with its nonce and tag stored
// beside it, still decrypts.
func TestAES128GCMAEAD_DecryptsLegacyCiphertext(t *testing.T) {
	// Sealed by cipher.NewGCM. It is fixed here because FIPS 140-only mode
	// refuses to seal with a caller-chosen nonce, and must still open it.
	sealed, err := hex.DecodeString("d1ae370e9bffbf3d81f7aa693930f1a26eabe91b41b7cc5d9dc7957e1f6f4cabb6e4e219c8b6a4")
	require.NoError(t, err)
	if !fips140.Enabled() {
		block, err := aes.NewCipher(gcmTestKey)
		require.NoError(t, err)
		legacy, err := cipher.NewGCM(block)
		require.NoError(t, err)
		require.Equal(t, legacy.Seal(nil, gcmTestNonce, gcmTestPlain, gcmTestAAD), sealed)
	}
	ciphertext := sealed[:len(sealed)-16]
	tag := sealed[len(sealed)-16:]

	plaintext, err := decryptAES128GCMAEAD(gcmTestKey, gcmTestNonce, ciphertext, tag, gcmTestAAD)
	require.NoError(t, err)
	require.Equal(t, gcmTestPlain, plaintext)
}

func TestAES128GCMAEAD_RoundTrip(t *testing.T) {
	nonce, ciphertext, tag, err := encryptAES128GCMAEAD(gcmTestKey, gcmTestPlain, gcmTestAAD)
	require.NoError(t, err)
	require.Len(t, nonce, 12)
	require.Len(t, tag, 16)
	require.Len(t, ciphertext, len(gcmTestPlain))

	plaintext, err := decryptAES128GCMAEAD(gcmTestKey, nonce, ciphertext, tag, gcmTestAAD)
	require.NoError(t, err)
	require.Equal(t, gcmTestPlain, plaintext)
}

// TestSealRandomNonce_PartsAreCapped checks that the nonce, ciphertext and tag
// returned from one Seal buffer are capped at their own ends: appending to the
// nonce must not change the ciphertext, and appending to the ciphertext must
// not change the tag.
func TestSealRandomNonce_PartsAreCapped(t *testing.T) {
	block, err := aes.NewCipher(gcmTestKey)
	require.NoError(t, err)
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	require.NoError(t, err)

	nonce, ciphertext, tag := sealRandomNonce(gcm, gcmTestPlain, gcmTestAAD)
	require.Equal(t, len(nonce), cap(nonce))
	require.Equal(t, len(ciphertext), cap(ciphertext))
	require.Equal(t, len(tag), cap(tag))
	wantCiphertext := bytes.Clone(ciphertext)
	wantTag := bytes.Clone(tag)

	_ = append(nonce, 0xAA, 0xBB, 0xCC, 0xDD)
	require.Equal(t, wantCiphertext, ciphertext, "append to nonce changed the ciphertext")

	_ = append(ciphertext, 0xAA, 0xBB, 0xCC, 0xDD)
	require.Equal(t, wantTag, tag, "append to ciphertext changed the tag")

	plaintext, err := decryptAES128GCMAEAD(gcmTestKey, nonce, ciphertext, tag, gcmTestAAD)
	require.NoError(t, err)
	require.Equal(t, gcmTestPlain, plaintext)
}

func TestAES128GCMAEAD_TamperedTagFailsAuthentication(t *testing.T) {
	nonce, ciphertext, tag, err := encryptAES128GCMAEAD(gcmTestKey, gcmTestPlain, gcmTestAAD)
	require.NoError(t, err)
	tampered := append([]byte(nil), tag...)
	tampered[0] ^= 0xff

	_, err = decryptAES128GCMAEAD(gcmTestKey, nonce, ciphertext, tampered, gcmTestAAD)
	require.Error(t, err)
	var qbErr *dberrors.QBError
	require.True(t, errors.As(err, &qbErr))
	require.Equal(t, dberrors.ErrDecryption, qbErr.Code)
	require.Equal(t, "secrets.encryptor.decryptAEAD", qbErr.Op)
}
