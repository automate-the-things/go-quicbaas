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

//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A directory other users can write to is refused before the claim changes
// it, whether it is empty or already carries a marker: what is in it may be
// theirs.
func TestEmbeddedDataDir_RefusesOneOthersCanChange(t *testing.T) {
	for _, mode := range []os.FileMode{0o770, 0o707, 0o777} {
		for _, marked := range []bool{false, true} {
			t.Run(mode.String()+map[bool]string{false: " empty", true: " marked"}[marked], func(t *testing.T) {
				t.Cleanup(releaseEmbeddedDataDir)
				dir := t.TempDir()
				marker := filepath.Join(dir, embeddedDataDirMarker)
				if marked {
					require.NoError(t, os.WriteFile(marker, []byte(embeddedCLITrustDomain), 0o600))
				}
				require.NoError(t, os.Chmod(dir, mode))

				_, _, err := embeddedDataDirFrom(dir)
				var refused *EmbeddedDataDirRefusedError
				require.ErrorAs(t, err, &refused)
				assert.Contains(t, refused.Reason, fmt.Sprintf("its mode is %04o, so group or others can reach it", mode))
				info, err := os.Stat(dir)
				require.NoError(t, err)
				assert.Equal(t, mode, info.Mode().Perm(), "the refused directory is unchanged")
				if !marked {
					assert.NoFileExists(t, marker)
				}
			})
		}
	}
}

// A marker that is a link is refused, and the file it leads to keeps its
// content, inside the directory or outside it.
func TestEmbeddedDataDir_RefusesLinkedMarker(t *testing.T) {
	for _, tt := range []struct{ name, content string }{
		{"another file", "keep me"},
		{"a valid marker elsewhere", embeddedCLITrustDomain},
		{"an empty file", ""},
		{"no file", "-"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(releaseEmbeddedDataDir)
			dir := t.TempDir()
			require.NoError(t, os.Chmod(dir, 0o700))
			target := filepath.Join(t.TempDir(), "target")
			if tt.content != "-" {
				require.NoError(t, os.WriteFile(target, []byte(tt.content), 0o600))
			}
			require.NoError(t, os.Symlink(target, filepath.Join(dir, embeddedDataDirMarker)))

			_, _, err := embeddedDataDirFrom(dir)
			var refused *EmbeddedDataDirRefusedError
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Reason, "not a regular file")
			if tt.content == "-" {
				assert.NoFileExists(t, target)
				return
			}
			got, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.Equal(t, tt.content, string(got))
		})
	}
}

// The lock is on the marker that was checked: one put in its place after it
// was opened is not taken for it.
func TestEmbeddedDataDir_RefusesReplacedMarker(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	f, reason, err := openEmbeddedMarker(root)
	require.NoError(t, err)
	require.Empty(t, reason)
	t.Cleanup(func() { _ = f.Close() })

	marker := filepath.Join(dir, embeddedDataDirMarker)
	require.NoError(t, os.Remove(marker))
	require.NoError(t, os.WriteFile(marker, []byte(embeddedCLITrustDomain), 0o600))

	reason, _ = claimEmbeddedMarker(root, f)
	assert.Contains(t, reason, "replaced")
}

// An invocation that ended between creating the marker and writing it leaves
// an empty one: the directory is still the CLI's while nothing else is in it.
func TestEmbeddedDataDir_EmptyMarker(t *testing.T) {
	t.Cleanup(releaseEmbeddedDataDir)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	marker := filepath.Join(dir, embeddedDataDirMarker)
	require.NoError(t, os.WriteFile(marker, nil, 0o600))

	_, _, err := embeddedDataDirFrom(dir)
	require.NoError(t, err)
	got, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, embeddedCLITrustDomain, string(got))
	releaseEmbeddedDataDir()

	require.NoError(t, os.WriteFile(marker, nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "data"), 0o700))
	_, _, err = embeddedDataDirFrom(dir)
	var refused *EmbeddedDataDirRefusedError
	require.ErrorAs(t, err, &refused, "data beside an empty marker is not known to be the CLI's")
}
