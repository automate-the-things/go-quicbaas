package ociregistry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testOCIManifestType = "application/vnd.oci.image.manifest.v1+json"

// validOCIManifestBody returns a well-formed OCI image manifest whose
// content varies with seed.
func validOCIManifestBody(seed string) []byte {
	cfg := sha256Digest([]byte("config-" + seed))
	layer := sha256Digest([]byte("layer-" + seed))
	return []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":7},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":%q,"size":5}]}`,
		testOCIManifestType, cfg, layer))
}

// blobLinkingRegistry is a Registry whose PutManifest first links every
// blob the manifest names to the repository, as a client's blob uploads
// would, for tests whose subject is the manifest and not its blobs.
type blobLinkingRegistry struct{ *Registry }

func withLinkedBlobs(r *Registry) blobLinkingRegistry { return blobLinkingRegistry{r} }

func (b blobLinkingRegistry) PutManifest(ctx context.Context, name, reference, mediaType string, content []byte) (string, error) {
	if m, err := decodeOCIManifest(content, mediaType); err == nil && b.storage != nil && ValidRepositoryName(name) {
		for _, d := range manifestBlobDigests(m) {
			_ = b.storage.LinkBlob(ctx, name, d)
		}
	}
	return b.Registry.PutManifest(ctx, name, reference, mediaType, content)
}

// failDigestRecordClient fails writes of manifest records under a digest
// reference while fail is set.
type failDigestRecordClient struct {
	QuicBaaSStorageClient
	fail atomic.Bool
}

func (c *failDigestRecordClient) Put(ctx context.Context, entityType, key string, value []byte, ttl time.Duration) error {
	if c.fail.Load() && entityType == entityTypeManifest && strings.Contains(key, "sha256:") {
		return errors.New("injected digest-record write failure")
	}
	return c.QuicBaaSStorageClient.Put(ctx, entityType, key, value, ttl)
}

func newRegistryOver(t *testing.T, client QuicBaaSStorageClient) *Registry {
	t.Helper()
	storage, err := NewQuicBaaSStorage(client)
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	return reg
}

// A manifest push whose digest record fails to write leaves the existing tag
// on its old digest (Codex round 13 P1, a failed push can replace a working
// tag).
func TestPutManifest_FailedDigestRecordKeepsOldTag(t *testing.T) {
	ctx := context.Background()
	client := &failDigestRecordClient{QuicBaaSStorageClient: newMockStorageClient()}
	reg := newRegistryOver(t, client)

	old, err := withLinkedBlobs(reg).PutManifest(ctx, "repo", "v1", testOCIManifestType, validOCIManifestBody("a"))
	if err != nil {
		t.Fatalf("PutManifest(a) error = %v", err)
	}
	client.fail.Store(true)
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "repo", "v1", testOCIManifestType, validOCIManifestBody("b")); err == nil {
		t.Fatal("PutManifest(b) succeeded with the digest-record write failing")
	}
	client.fail.Store(false)
	m, err := reg.storage.GetManifest(ctx, refJoin("repo", "v1"))
	if err != nil {
		t.Fatalf("GetManifest(v1) error = %v", err)
	}
	if m.ContentDigest != old {
		t.Fatalf("tag v1 names %s after the failed push, want %s", m.ContentDigest, old)
	}
}

// A concurrent tag publication and digest deletion never leave a tag that
// names a digest which does not resolve (Codex round 13 P1).
func TestDeleteManifest_ConcurrentPutManifestNeverDangles(t *testing.T) {
	ctx := context.Background()
	reg := newTestRegistry(t)
	body := validOCIManifestBody("c")
	for round := 0; round < 50; round++ {
		digest, err := withLinkedBlobs(reg).PutManifest(ctx, "repo", "base", testOCIManifestType, body)
		if err != nil {
			t.Fatalf("round %d: PutManifest(base) error = %v", round, err)
		}
		tag := fmt.Sprintf("t%d", round)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = withLinkedBlobs(reg).PutManifest(ctx, "repo", tag, testOCIManifestType, body)
		}()
		go func() { defer wg.Done(); _ = reg.DeleteManifest(ctx, "repo", digest) }()
		wg.Wait()

		m, err := reg.storage.GetManifest(ctx, refJoin("repo", tag))
		if err != nil {
			continue // the tag is gone
		}
		if _, err := reg.storage.GetManifest(ctx, refJoin("repo", m.ContentDigest)); err != nil {
			t.Fatalf("round %d: tag %s names %s, which does not resolve: %v", round, tag, m.ContentDigest, err)
		}
	}
}
