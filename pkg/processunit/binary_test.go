package processunit

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyBinary(t *testing.T) {
	dir := t.TempDir()
	content := []byte("#!/bin/true\nprocess unit binary\n")
	bin := filepath.Join(dir, "agent")
	require.NoError(t, os.WriteFile(bin, content, 0o755))

	s256 := sha256.Sum256(content)
	s384 := sha512.Sum384(content)
	s512 := sha512.Sum512(content)
	digests := map[string]string{
		"sha256": "sha256:" + hex.EncodeToString(s256[:]),
		"sha384": "sha384:" + hex.EncodeToString(s384[:]),
		"sha512": "sha512:" + hex.EncodeToString(s512[:]),
	}
	for alg, d := range digests {
		t.Run("match "+alg, func(t *testing.T) {
			require.NoError(t, VerifyBinary(bin, d))
		})
	}

	t.Run("mismatch", func(t *testing.T) {
		err := VerifyBinary(bin, testDigest256)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrBinaryMismatch))
		var me *BinaryMismatchError
		require.True(t, errors.As(err, &me))
		assert.Equal(t, bin, me.Path)
		assert.Equal(t, testDigest256, me.Want)
		assert.Equal(t, digests["sha256"], me.Got)
	})

	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		require.NoError(t, os.Symlink(bin, link))
		err := VerifyBinary(link, digests["sha256"])
		require.Error(t, err)
		assert.False(t, errors.Is(err, ErrBinaryMismatch))
		assert.Contains(t, err.Error(), "symlink")
	})

	t.Run("directory", func(t *testing.T) {
		err := VerifyBinary(dir, digests["sha256"])
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a regular file")
	})

	t.Run("missing file", func(t *testing.T) {
		err := VerifyBinary(filepath.Join(dir, "absent"), digests["sha256"])
		require.Error(t, err)
		assert.True(t, errors.Is(err, os.ErrNotExist))
	})

	t.Run("invalid digest", func(t *testing.T) {
		err := VerifyBinary(bin, "md5:00")
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrInvalidTemplate))
	})
}
