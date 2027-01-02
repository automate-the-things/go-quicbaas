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

package catalog

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/fips140"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	catalogGCMTestKey   = bytes.Repeat([]byte{0x24}, 16)
	catalogGCMTestNonce = []byte{11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0}
	catalogGCMTestPlain = []byte("catalog object payload")
)

// TestAES128GCM_DecryptsLegacyCiphertext checks that a ciphertext||tag sealed
// by the earlier cipher.NewGCM code path, with its nonce stored beside it,
// still decrypts.
func TestAES128GCM_DecryptsLegacyCiphertext(t *testing.T) {
	// Sealed by cipher.NewGCM. It is fixed here because FIPS 140-only mode
	// refuses to seal with a caller-chosen nonce, and must still open it.
	sealed, err := hex.DecodeString("cf80d62a4e1c69dc45bef7b6efb2ed1c124f28f1d25ccdedd0d97b583efac50df6b72d677e65")
	require.NoError(t, err)
	if !fips140.Enabled() {
		block, err := aes.NewCipher(catalogGCMTestKey)
		require.NoError(t, err)
		legacy, err := cipher.NewGCM(block)
		require.NoError(t, err)
		require.Equal(t, legacy.Seal(nil, catalogGCMTestNonce, catalogGCMTestPlain, nil), sealed)
	}

	m := &encryptionManager{}
	plaintext, err := m.decryptAES128GCM(sealed, catalogGCMTestKey, catalogGCMTestNonce)
	require.NoError(t, err)
	require.Equal(t, catalogGCMTestPlain, plaintext)
}

func TestAES128GCM_RoundTrip(t *testing.T) {
	m := &encryptionManager{}
	ciphertext, nonce, err := m.encryptAES128GCM(catalogGCMTestPlain, catalogGCMTestKey)
	require.NoError(t, err)
	require.Len(t, nonce, 12)
	require.Len(t, ciphertext, len(catalogGCMTestPlain)+16)

	plaintext, err := m.decryptAES128GCM(ciphertext, catalogGCMTestKey, nonce)
	require.NoError(t, err)
	require.Equal(t, catalogGCMTestPlain, plaintext)
}

// TestSealRandomNonce_PartsAreCapped checks that the nonce and ciphertext
// returned from one Seal buffer are capped at their own ends: appending to
// the nonce must not change the ciphertext that follows it.
func TestSealRandomNonce_PartsAreCapped(t *testing.T) {
	block, err := aes.NewCipher(catalogGCMTestKey)
	require.NoError(t, err)
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	require.NoError(t, err)

	ciphertext, nonce := sealRandomNonce(gcm, catalogGCMTestPlain)
	require.Equal(t, len(nonce), cap(nonce))
	require.Equal(t, len(ciphertext), cap(ciphertext))
	wantCiphertext := bytes.Clone(ciphertext)

	_ = append(nonce, 0xAA, 0xBB, 0xCC, 0xDD)
	require.Equal(t, wantCiphertext, ciphertext, "append to nonce changed the ciphertext")

	_ = append(ciphertext, 0xAA)
	require.Equal(t, wantCiphertext, ciphertext)

	m := &encryptionManager{}
	plaintext, err := m.decryptAES128GCM(ciphertext, catalogGCMTestKey, nonce)
	require.NoError(t, err)
	require.Equal(t, catalogGCMTestPlain, plaintext)
}

func TestAES128GCM_TamperedTagFailsDecryption(t *testing.T) {
	m := &encryptionManager{}
	ciphertext, nonce, err := m.encryptAES128GCM(catalogGCMTestPlain, catalogGCMTestKey)
	require.NoError(t, err)
	tampered := append([]byte(nil), ciphertext...)
	tampered[len(tampered)-1] ^= 0xff

	_, err = m.decryptAES128GCM(tampered, catalogGCMTestKey, nonce)
	require.Error(t, err)
	var catErr *CatalogError
	require.True(t, errors.As(err, &catErr))
	require.Equal(t, ErrCodeDecryptionFailed, catErr.Code)
	require.Equal(t, "decryption failed: decrypt", catErr.Message)
}
