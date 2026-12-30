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

package ociregistry

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestStoreBlobStream_VerifiesTheDigest checks that a blob streamed into
// object storage is stored with its size when its bytes hash to its digest,
// and is refused and left absent when they do not.
func TestStoreBlobStream_VerifiesTheDigest(t *testing.T) {
	reg, _ := newObjectStoreRegistry(t)
	ctx := context.Background()
	content := bytes.Repeat([]byte("streamed blob "), 100)
	digest := mustDigest(t, "sha256", content)

	other := mustDigest(t, "sha256", []byte("other"))
	err := reg.storage.StoreBlobStream(ctx, other, bytes.NewReader(content), int64(len(content)))
	var mismatch DigestMismatchError
	require.True(t, errors.As(err, &mismatch), "%v", err)
	exists, err := reg.storage.BlobExists(ctx, other)
	require.NoError(t, err)
	require.False(t, exists, "a blob that does not hash to its digest was kept")

	require.NoError(t, reg.storage.StoreBlobStream(ctx, digest, bytes.NewReader(content), int64(len(content))))
	got, err := reg.storage.GetBlob(ctx, digest)
	require.NoError(t, err)
	require.Equal(t, content, got)
	size, err := reg.storage.BlobSize(ctx, digest)
	require.NoError(t, err)
	require.Equal(t, int64(len(content)), size)
}

// TestStoreBlobStream_MismatchNeverTouchesTheBlobKey checks that bytes
// streamed under a digest they do not hash to are refused before they are
// visible under the blob's content-addressed key: a blob already stored
// there (one written before size records existed, so the stream is not
// skipped) is still served, for SHA-256 and SHA-512 digests alike.
func TestStoreBlobStream_MismatchNeverTouchesTheBlobKey(t *testing.T) {
	for _, algorithm := range []string{"sha256", "sha512"} {
		t.Run(algorithm, func(t *testing.T) {
			reg, _ := newObjectStoreRegistry(t)
			ctx := context.Background()
			content := bytes.Repeat([]byte("stored blob "), 50)
			digest := mustDigest(t, algorithm, content)
			require.NoError(t, reg.storage.client.Put(ctx, entityTypeBlob, reg.storage.blobKey(digest), content, 0))

			forged := bytes.Repeat([]byte("forged blob "), 50)
			// The stored blob object, not a size record, is what skips a
			// stream: the forged bytes are never read.
			require.NoError(t, reg.storage.StoreBlobStream(ctx, digest, bytes.NewReader(forged), int64(len(forged))))
			unstored := mustDigest(t, algorithm, []byte("never stored"))
			require.NoError(t, reg.storage.putBlobSize(ctx, unstored, int64(len(forged))), "a size record without its blob")
			err := reg.storage.StoreBlobStream(ctx, unstored, bytes.NewReader(forged), int64(len(forged)))
			_, gerr := reg.storage.GetBlob(ctx, unstored)
			require.ErrorAs(t, gerr, &BlobNotFoundError{}, "a refused stream was stored")
			var mismatch DigestMismatchError
			require.True(t, errors.As(err, &mismatch), "%v", err)
			require.Equal(t, unstored, mismatch.Expected)

			got, err := reg.storage.GetBlob(ctx, digest)
			require.NoError(t, err, "a refused stream removed the stored blob")
			require.Equal(t, content, got)
		})
	}
}

// TestRegistry_CommitUploadStreamsStagedParts checks that the parts staged
// for an upload are streamed, in order, into the blob and linked to the
// repository, and that discarding the upload deletes them.
func TestRegistry_CommitUploadStreamsStagedParts(t *testing.T) {
	reg, _ := newObjectStoreRegistry(t)
	ctx := context.Background()
	parts := [][]byte{[]byte("first part, "), []byte("second part, "), []byte("third")}
	content := bytes.Join(parts, nil)
	digest := mustDigest(t, "sha512", content)
	const id = "0123456789abcdef0123456789abcdef"

	for i, p := range parts {
		require.NoError(t, reg.StageUploadPart(ctx, id, i, p))
	}
	require.NoError(t, reg.CommitUpload(ctx, "apps/web", id, len(parts), digest, int64(len(content))))
	got, err := reg.GetBlob(ctx, "apps/web", digest)
	require.NoError(t, err)
	require.Equal(t, content, got)

	require.NoError(t, reg.DiscardUpload(ctx, id, len(parts)))
	keys, _, _, err := reg.storage.client.List(ctx, entityTypeUploadPart, "", 10, "")
	require.NoError(t, err)
	require.Empty(t, keys)

	require.Error(t, reg.StageUploadPart(ctx, "../escape", 0, []byte("x")), "an upload ID that is not hex names no part")
}

// TestRegistry_ListUploadsFindsStagedParts checks that every upload with
// parts staged is listed with the parts count that discards all of them.
func TestRegistry_ListUploadsFindsStagedParts(t *testing.T) {
	reg, _ := newObjectStoreRegistry(t)
	ctx := context.Background()
	const three = "0123456789abcdef0123456789abcdef"
	const one = "fedcba9876543210fedcba9876543210"
	for i := 0; i < 3; i++ {
		require.NoError(t, reg.StageUploadPart(ctx, three, i, []byte("part")))
	}
	require.NoError(t, reg.StageUploadPart(ctx, one, 0, []byte("part")))

	uploads, err := reg.ListUploads(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int{three: 3, one: 1}, uploads)

	for id, parts := range uploads {
		require.NoError(t, reg.DiscardUpload(ctx, id, parts))
	}
	uploads, err = reg.ListUploads(ctx)
	require.NoError(t, err)
	require.Empty(t, uploads)
}

func mustDigest(t *testing.T, algorithm string, content []byte) string {
	t.Helper()
	d, err := ComputeDigest(algorithm, content)
	require.NoError(t, err)
	return d
}
