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

package pinnedkey_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/internal/pinnedkey"
)

func encode(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

// classicalKey returns a new ECDSA key: its public PEM, the DER in it, and its
// private PEM.
func classicalKey(t *testing.T) (public string, der []byte, private string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err = x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return encode("PUBLIC KEY", der), der, encode("PRIVATE KEY", privateDER)
}

// postQuantumKey returns the public PEM of a new ML-DSA key and the DER in it.
func postQuantumKey(t *testing.T) (public string, der []byte) {
	t.Helper()
	key, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	der, err = x509.MarshalPKIXPublicKey(key.PublicKey())
	require.NoError(t, err)
	return encode("PUBLIC KEY", der), der
}

func TestParse_OneKey(t *testing.T) {
	public, der, _ := classicalKey(t)

	keys, err := pinnedkey.Parse("\n  " + public + "\n\n")
	require.NoError(t, err)
	require.Equal(t, [][]byte{der}, keys.DER())
	sum := sha256.Sum256(der)
	require.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), keys.Digest())

	keys.DER()[0][0] ^= 0xff
	require.Equal(t, [][]byte{der}, keys.DER(), "a caller cannot change the pin")
}

func TestParse_HybridPair(t *testing.T) {
	classical, classicalDER, _ := classicalKey(t)
	postQuantum, postQuantumDER := postQuantumKey(t)

	keys, err := pinnedkey.Parse(classical + "\n" + postQuantum)
	require.NoError(t, err)
	require.Equal(t, [][]byte{classicalDER, postQuantumDER}, keys.DER())

	swapped, err := pinnedkey.Parse(postQuantum + classical)
	require.NoError(t, err)
	require.Equal(t, keys.Digest(), swapped.Digest(), "the order of a pair does not change the pin")

	alone, err := pinnedkey.Parse(classical)
	require.NoError(t, err)
	require.NotEqual(t, keys.Digest(), alone.Digest())

	_, err = pinnedkey.Parse(classical + classical)
	require.ErrorIs(t, err, pinnedkey.ErrRepeatedKey)
}

func TestParse_RefusesAPrivateKeyAThirdBlockAndText(t *testing.T) {
	public, der, private := classicalKey(t)
	second, _ := postQuantumKey(t)
	third, _, _ := classicalKey(t)
	broken := "-----BEGIN PUBLIC KEY-----\n!\n-----END PUBLIC KEY-----\n"

	for name, tc := range map[string]struct {
		text string
		want error
	}{
		"private key":               {private, pinnedkey.ErrPrivateKey},
		"private key after a key":   {public + private, pinnedkey.ErrPrivateKey},
		"private key of one kind":   {encode("EC PRIVATE KEY", der), pinnedkey.ErrPrivateKey},
		"third key":                 {public + second + third, pinnedkey.ErrTooManyKeys},
		"blank":                     {" \n", pinnedkey.ErrNotPublicKey},
		"text":                      {"not a key", pinnedkey.ErrNotPublicKey},
		"text before":               {"key: " + public, pinnedkey.ErrNotPublicKey},
		"text between":              {public + "and\n" + second, pinnedkey.ErrNotPublicKey},
		"text after":                {public + "end", pinnedkey.ErrNotPublicKey},
		"certificate":               {encode("CERTIFICATE", der), pinnedkey.ErrNotPublicKey},
		"certificate after a key":   {public + encode("CERTIFICATE", der), pinnedkey.ErrNotPublicKey},
		"broken block before":       {broken + public, pinnedkey.ErrNotPublicKey},
		"broken block after":        {public + broken, pinnedkey.ErrNotPublicKey},
		"block that is not a key":   {encode("PUBLIC KEY", []byte("x")), pinnedkey.ErrNotPublicKey},
		"empty block":               {encode("PUBLIC KEY", nil), pinnedkey.ErrNotPublicKey},
		"bytes after the key":       {encode("PUBLIC KEY", append(append([]byte{}, der...), 0)), pinnedkey.ErrNotPublicKey},
		"block with a PEM header":   {strings.Replace(public, "KEY-----\n", "KEY-----\nName: value\n\n", 1), pinnedkey.ErrNotPublicKey},
		"block without an END line": {strings.SplitAfter(public, "\n")[0], pinnedkey.ErrNotPublicKey},
	} {
		t.Run(name, func(t *testing.T) {
			keys, err := pinnedkey.Parse(tc.text)
			require.ErrorIs(t, err, tc.want)
			require.Empty(t, keys.DER())
		})
	}
}
