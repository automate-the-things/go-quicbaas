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

package staticset

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	imgspecv1 "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
)

const goodLayout = `{"imageLayoutVersion":"1.0.0"}`

// writeFile writes content to the slash-separated name below dir.
func writeFile(t *testing.T, dir, name string, content []byte) {
	t.Helper()
	file := filepath.Join(dir, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, content, 0o600))
}

// blobName is the name of the blob d in a layout.
func blobName(d digest.Digest) string {
	return "blobs/" + d.Algorithm().String() + "/" + d.Encoded()
}

// addBlob writes content as a blob of dir under algorithm and returns its
// descriptor.
func addBlob(t *testing.T, dir string, algorithm digest.Algorithm, content []byte) imgspecv1.Descriptor {
	t.Helper()
	d := algorithm.FromBytes(content)
	writeFile(t, dir, blobName(d), content)
	return imgspecv1.Descriptor{MediaType: imgspecv1.MediaTypeImageManifest, Digest: d, Size: int64(len(content))}
}

// writeIndex writes the index.json of dir over manifests.
func writeIndex(t *testing.T, dir string, manifests ...imgspecv1.Descriptor) {
	t.Helper()
	index := imgspecv1.Index{MediaType: imgspecv1.MediaTypeImageIndex, Manifests: manifests}
	index.SchemaVersion = indexSchemaVersion
	content, err := json.Marshal(index)
	require.NoError(t, err)
	writeFile(t, dir, "index.json", content)
}

// newLayout writes a layout with one manifest and returns its directory and
// the manifest's descriptor.
func newLayout(t *testing.T) (string, imgspecv1.Descriptor) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "oci-layout", []byte(goodLayout))
	desc := addBlob(t, dir, digest.SHA256, []byte(`{"schemaVersion":2}`))
	writeIndex(t, dir, desc)
	return dir, desc
}

// requireBlobRefused asserts err refuses the blob d for reason.
func requireBlobRefused(t *testing.T, err error, d digest.Digest, reason error) {
	t.Helper()
	require.ErrorIs(t, err, reason)
	var refused *BlobError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, d.String(), refused.Digest)
	require.Contains(t, err.Error(), d.String())
}

// requireLayoutRefused asserts err refuses the layout's file for reason.
func requireLayoutRefused(t *testing.T, err error, file string, reason error) {
	t.Helper()
	require.ErrorIs(t, err, reason)
	var refused *LayoutError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, file, refused.File)
	require.Contains(t, err.Error(), "static_units.path")
}

func TestOpen_ReadsALayout(t *testing.T) {
	dir, first := newLayout(t)
	second := addBlob(t, dir, digest.SHA512, []byte("second manifest"))
	unlisted := addBlob(t, dir, digest.SHA256, []byte("a blob a manifest names"))
	writeIndex(t, dir, first, second)

	source, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, source.Close()) })

	manifests := source.Manifests()
	require.Len(t, manifests, 2)
	require.Equal(t, first.Digest, manifests[0].Digest)
	require.Equal(t, second.Digest, manifests[1].Digest)

	for want, desc := range map[string]imgspecv1.Descriptor{
		`{"schemaVersion":2}`:     first,
		"second manifest":         second,
		"a blob a manifest names": unlisted,
	} {
		content, err := source.ReadBlob(desc)
		require.NoError(t, err)
		require.Equal(t, want, string(content))
	}
}

func TestOpen_RefusesADirectoryThatIsNotALayout(t *testing.T) {
	_, err := Open(filepath.Join(t.TempDir(), "missing"))
	requireLayoutRefused(t, err, "", ErrUnreadable)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotContains(t, err.Error(), "missing", "the path is not repeated")

	notADirectory := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADirectory, nil, 0o600))
	_, err = Open(notADirectory)
	requireLayoutRefused(t, err, "", ErrUnreadable)
	require.NotErrorIs(t, err, os.ErrNotExist)

	many := make([]imgspecv1.Descriptor, maxIndexManifests+1)
	for name, tc := range map[string]struct {
		change func(t *testing.T, dir string)
		file   string
		want   error
	}{
		"no oci-layout": {func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "oci-layout")))
		}, "oci-layout", ErrUnreadable},
		"no index": {func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "index.json")))
		}, "index.json", ErrUnreadable},
		"other layout version": {func(t *testing.T, dir string) {
			writeFile(t, dir, "oci-layout", []byte(`{"imageLayoutVersion":"2.0.0"}`))
		}, "oci-layout", ErrUnsupportedVersion},
		"other index version": {func(t *testing.T, dir string) {
			writeFile(t, dir, "index.json", []byte(`{"schemaVersion":1}`))
		}, "index.json", ErrUnsupportedVersion},
		"index that is not JSON": {func(t *testing.T, dir string) {
			writeFile(t, dir, "index.json", []byte("private words"))
		}, "index.json", ErrMalformed},
		"large oci-layout": {func(t *testing.T, dir string) {
			writeFile(t, dir, "oci-layout", []byte(goodLayout+strings.Repeat(" ", maxLayoutFileBytes)))
		}, "oci-layout", ErrTooLarge},
		"too many manifests": {func(t *testing.T, dir string) {
			writeIndex(t, dir, many...)
		}, "index.json", ErrTooManyManifests},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := newLayout(t)
			tc.change(t, dir)
			_, err := Open(dir)
			requireLayoutRefused(t, err, tc.file, tc.want)
			require.NotContains(t, err.Error(), "private")
		})
	}
}

func TestOpen_RefusesABlobThatDoesNotMatchItsDigest(t *testing.T) {
	t.Run("changed content", func(t *testing.T) {
		dir, desc := newLayout(t)
		writeFile(t, dir, blobName(desc.Digest), []byte(`{"schemaVersion":3}`))
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrDigestMismatch)
	})
	t.Run("other size", func(t *testing.T) {
		dir, desc := newLayout(t)
		desc.Size++
		writeIndex(t, dir, desc)
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrSizeMismatch)
	})
	t.Run("missing", func(t *testing.T) {
		dir, desc := newLayout(t)
		require.NoError(t, os.Remove(filepath.Join(dir, filepath.FromSlash(blobName(desc.Digest)))))
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrUnreadable)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("changed after open", func(t *testing.T) {
		dir, desc := newLayout(t)
		source, err := Open(dir)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, source.Close()) })
		writeFile(t, dir, blobName(desc.Digest), []byte(`{"schemaVersion":3}`))
		_, err = source.ReadBlob(desc)
		requireBlobRefused(t, err, desc.Digest, ErrDigestMismatch)
	})
}

func TestOpen_RefusesALinkAndAPathOutsideTheLayout(t *testing.T) {
	// replaceWithLink moves name out of dir and leaves a link to it.
	replaceWithLink := func(t *testing.T, dir, name, to string) {
		t.Helper()
		file := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.Rename(file, to))
		require.NoError(t, os.Symlink(to, file))
	}

	for _, name := range []string{"oci-layout", "index.json"} {
		t.Run("link to "+name+" outside", func(t *testing.T) {
			dir, _ := newLayout(t)
			replaceWithLink(t, dir, name, filepath.Join(t.TempDir(), "moved"))
			_, err := Open(dir)
			requireLayoutRefused(t, err, name, ErrNotRegular)
		})
	}
	for _, name := range []string{"blobs", "blobs/sha256"} {
		t.Run("link to "+name+" outside", func(t *testing.T) {
			dir, desc := newLayout(t)
			replaceWithLink(t, dir, name, filepath.Join(t.TempDir(), "moved"))
			_, err := Open(dir)
			requireBlobRefused(t, err, desc.Digest, ErrNotRegular)
		})
	}
	t.Run("link to a blob inside", func(t *testing.T) {
		dir, desc := newLayout(t)
		file := filepath.Join(dir, filepath.FromSlash(blobName(desc.Digest)))
		require.NoError(t, os.Rename(file, filepath.Join(dir, "moved")))
		require.NoError(t, os.Symlink("../../moved", file))
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrNotRegular)
	})
	t.Run("directory in place of a blob", func(t *testing.T) {
		dir, desc := newLayout(t)
		file := filepath.Join(dir, filepath.FromSlash(blobName(desc.Digest)))
		require.NoError(t, os.Remove(file))
		require.NoError(t, os.Mkdir(file, 0o750))
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrNotRegular)
	})

	for name, unusable := range map[string]digest.Digest{
		"digest with a path":        "sha256:../../../outside",
		"algorithm with a path":     "../outside:" + digest.Digest(strings.Repeat("a", 64)),
		"digest of other algorithm": "md5:" + digest.Digest(strings.Repeat("a", 32)),
		"no digest":                 "",
	} {
		t.Run(name, func(t *testing.T) {
			dir, desc := newLayout(t)
			desc.Digest = unusable
			writeIndex(t, dir, desc)
			_, err := Open(dir)
			require.ErrorIs(t, err, ErrInvalidDigest)
			require.NotContains(t, err.Error(), "outside")
		})
	}
}

func TestOpen_RefusesAnOversizedBlob(t *testing.T) {
	t.Run("at the limit", func(t *testing.T) {
		dir, _ := newLayout(t)
		writeIndex(t, dir, addBlob(t, dir, digest.SHA256, bytes.Repeat([]byte("x"), maxDocumentBytes)))
		source, err := Open(dir)
		require.NoError(t, err)
		require.NoError(t, source.Close())
	})

	large := bytes.Repeat([]byte("x"), maxDocumentBytes+1)
	t.Run("size given", func(t *testing.T) {
		dir, _ := newLayout(t)
		desc := addBlob(t, dir, digest.SHA256, large)
		writeIndex(t, dir, desc)
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrTooLarge)
	})
	t.Run("smaller size given", func(t *testing.T) {
		dir, _ := newLayout(t)
		desc := addBlob(t, dir, digest.SHA256, large)
		desc.Size = 1
		writeIndex(t, dir, desc)
		_, err := Open(dir)
		requireBlobRefused(t, err, desc.Digest, ErrTooLarge)
	})
}
