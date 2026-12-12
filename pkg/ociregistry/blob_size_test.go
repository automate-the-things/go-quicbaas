package ociregistry

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
)

// countingStorageClient is the in-memory storage stand-in with a count
// of Get calls per entity type.
type countingStorageClient struct {
	*mockStorageClient
	countMu sync.Mutex
	gets    map[string]int
}

func newCountingStorageClient() *countingStorageClient {
	return &countingStorageClient{mockStorageClient: newMockStorageClient(), gets: map[string]int{}}
}

func (c *countingStorageClient) Get(ctx context.Context, entityType, key string) ([]byte, bool, error) {
	c.countMu.Lock()
	c.gets[entityType]++
	c.countMu.Unlock()
	return c.mockStorageClient.Get(ctx, entityType, key)
}

func (c *countingStorageClient) getsOf(entityType string) int {
	c.countMu.Lock()
	defer c.countMu.Unlock()
	return c.gets[entityType]
}

func (c *countingStorageClient) resetGets() {
	c.countMu.Lock()
	defer c.countMu.Unlock()
	c.gets = map[string]int{}
}

func putSizedBlob(t *testing.T, reg *Registry, name string, n int) string {
	t.Helper()
	content := bytes.Repeat([]byte{0x5a}, n)
	digest := sha256Digest(content)
	if err := reg.PutBlob(context.Background(), name, digest, content); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	return digest
}

func TestBlobSize_ReadsTheSizeRecordNotTheContent(t *testing.T) {
	client := newCountingStorageClient()
	reg := newRegistryOver(t, client)
	digest := putSizedBlob(t, reg, "apps/web", 1<<20)
	client.resetGets()

	size, err := reg.BlobSize(context.Background(), "apps/web", digest)
	if err != nil {
		t.Fatalf("BlobSize: %v", err)
	}
	if size != 1048576 {
		t.Fatalf("BlobSize = %d, want 1048576", size)
	}
	if n := client.getsOf(entityTypeBlob); n != 0 {
		t.Fatalf("BlobSize read the blob content %d times, want 0", n)
	}
}

func TestBlobSize_LegacyBlobFallsBackAndBackfills(t *testing.T) {
	ctx := context.Background()
	client := newCountingStorageClient()
	reg := newRegistryOver(t, client)
	digest := putSizedBlob(t, reg, "apps/web", 4096)
	// A blob stored before size records existed has none.
	if err := client.Delete(ctx, entityTypeBlobSize, reg.storage.blobKey(digest)); err != nil {
		t.Fatalf("delete size record: %v", err)
	}
	client.resetGets()

	size, err := reg.BlobSize(ctx, "apps/web", digest)
	if err != nil {
		t.Fatalf("BlobSize (legacy): %v", err)
	}
	if size != 4096 {
		t.Fatalf("BlobSize (legacy) = %d, want 4096", size)
	}
	if n := client.getsOf(entityTypeBlob); n != 0 {
		t.Fatalf("legacy BlobSize read the content %d times, want 0", n)
	}

	client.resetGets()
	size, err = reg.BlobSize(ctx, "apps/web", digest)
	if err != nil {
		t.Fatalf("BlobSize (backfilled): %v", err)
	}
	if size != 4096 {
		t.Fatalf("BlobSize (backfilled) = %d, want 4096", size)
	}
	if n := client.getsOf(entityTypeBlob); n != 0 {
		t.Fatalf("backfilled BlobSize read the content %d times, want 0", n)
	}
}

func TestBlobSize_UnlinkedRepoIsNotFound(t *testing.T) {
	ctx := context.Background()
	reg := newRegistryOver(t, newMockStorageClient())
	digest := putSizedBlob(t, reg, "apps/web", 128)

	_, err := reg.BlobSize(ctx, "apps/other", digest)
	var notFound BlobNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("BlobSize in an unlinked repository = %v, want BlobNotFoundError", err)
	}
	missing := sha256Digest([]byte("never stored"))
	if _, err := reg.BlobSize(ctx, "apps/web", missing); !errors.As(err, &notFound) {
		t.Fatalf("BlobSize of a missing blob = %v, want BlobNotFoundError", err)
	}
}

func TestDeleteBlob_RemovesTheSizeRecord(t *testing.T) {
	ctx := context.Background()
	client := newMockStorageClient()
	reg := newRegistryOver(t, client)
	digest := putSizedBlob(t, reg, "apps/web", 64)
	if err := reg.storage.DeleteBlob(ctx, digest); err != nil {
		t.Fatalf("DeleteBlob: %v", err)
	}
	if _, found, _ := client.Get(ctx, entityTypeBlobSize, reg.storage.blobKey(digest)); found {
		t.Fatal("DeleteBlob left the size record")
	}
	var notFound BlobNotFoundError
	if _, err := reg.storage.BlobSize(ctx, digest); !errors.As(err, &notFound) {
		t.Fatalf("BlobSize after DeleteBlob = %v, want BlobNotFoundError", err)
	}
}
