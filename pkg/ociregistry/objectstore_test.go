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
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newObjectStorageService builds the object-storage service over a
// Pebble catalog and one go-objstore memory backend.
func newObjectStorageService(t *testing.T) service.ObjectStorageService {
	t.Helper()
	objects, _ := newObjectStorageServiceWithCatalog(t)
	return objects
}

// newObjectStorageServiceWithCatalog is newObjectStorageService that also
// returns the service's catalog storage and the KV store beneath it.
func newObjectStorageServiceWithCatalog(t *testing.T) (service.ObjectStorageService, *testCatalog) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "warn", Format: "json", Output: "stdout", Component: "ociregistry-objstore"})
	require.NoError(t, err)
	logAdapter := logger.NewAdapter(log)

	kv := catalog.NewMemoryKV()
	catalogStorage, err := catalog.NewKVStorage(kv)
	require.NoError(t, err)
	catalogManager, err := catalog.NewCatalogManager(&catalog.ManagerConfig{Storage: catalogStorage, Logger: logAdapter})
	require.NoError(t, err)

	backendManager, err := catalog.NewBackendManager(catalog.DefaultBackendManagerConfig())
	require.NoError(t, err)
	require.NoError(t, backendManager.RegisterBackend("primary", &catalog.BackendConfig{
		Type: "memory", Enabled: true, Default: true, Tier: catalog.TierHot,
	}))
	resolver := config.NewObjectStoreResolver(&config.ObjectStoreFullConfig{
		Defaults: config.ObjectStoreDefaults{PrimaryBackend: "primary", Compression: "none"},
	}, nil)

	workerManager := catalog.NewWorkerManager(logAdapter)
	objects, err := service.NewObjectStorageService(catalogManager, backendManager, resolver, workerManager, logAdapter)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, workerManager.Close())
		assert.NoError(t, backendManager.Close())
		assert.NoError(t, catalogManager.Close())
	})
	return objects, &testCatalog{Storage: catalogStorage, kv: kv}
}

// testCatalog is the catalog storage of a test service with direct access
// to its KV store, for tests that corrupt a stored record.
type testCatalog struct {
	catalog.Storage
	kv catalog.KV
}

// registryCatalogKey is the catalog key under which the object service
// stores a registry object key: main's tenant-scoped key in the registry
// scope.
func registryCatalogKey(key string) string {
	return catalog.TenantNamespacePrefix + objectscope.RegistryScope + "/" + key
}

// TestObjectStorage_ListReferrersUnreadableCatalogEntry checks, on the
// real object-storage service, that a referrer whose catalog record
// cannot be decoded fails the referrers listing instead of dropping out
// of it.
func TestObjectStorage_ListReferrersUnreadableCatalogEntry(t *testing.T) {
	ctx := context.Background()
	objects, cat := newObjectStorageServiceWithCatalog(t)
	storage, err := NewObjectStorage(objects, nil)
	require.NoError(t, err)
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })

	image := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	subject, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", "v1", manifestV1, image)
	require.NoError(t, err)
	sig := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `","artifactType":"application/vnd.example.signature",` +
		`"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},` +
		`"layers":[],"subject":{"mediaType":"` + manifestV1 + `","digest":"` + subject + `","size":` + strconv.Itoa(len(image)) + `}}`)
	sigDigest, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", sha256Digest(sig), manifestV1, sig)
	require.NoError(t, err)
	got, err := reg.ListReferrers(ctx, "apps/web", subject, "")
	require.NoError(t, err)
	require.Len(t, got, 1)

	resp, err := objects.ListObjects(objectscope.WithRegistryScope(tenantctx.WithTenant(ctx, tenantctx.SystemTenantID)), &service.ListObjectsRequest{
		Prefix: objectKey(entityTypeManifest, storage.manifestKey("apps/web:"+sigDigest)),
	})
	require.NoError(t, err)
	require.Len(t, resp.Objects, 1)
	k, err := catalog.ParseKey(registryCatalogKey(resp.Objects[0].Key))
	require.NoError(t, err, "catalog key %q", resp.Objects[0].Key)
	// The first ListReferrers read the signature through GetObject, which
	// updates the record's access time in a background goroutine. Under
	// -race that write can land after the corruption below and restore a
	// valid record, so corrupt it again until it stays corrupted.
	corrupt := []byte("not json{")
	settled := false
	for range 50 {
		batch := &catalog.KVBatch{}
		batch.Set(k.CatalogKey(), corrupt)
		require.NoError(t, cat.kv.Apply(ctx, batch))
		time.Sleep(10 * time.Millisecond)
		val, err := cat.kv.Get(ctx, k.CatalogKey())
		require.NoError(t, err)
		settled = bytes.Equal(val, corrupt)
		if settled {
			break
		}
	}
	require.True(t, settled, "the catalog record was rewritten after every corruption")

	if got, err := reg.ListReferrers(ctx, "apps/web", subject, ""); err == nil {
		t.Errorf("ListReferrers with an unreadable catalog entry = %+v, want an error", got)
	}

	// The strict policy is the registry client's context marker, not a
	// request field: a plain listing skips the unreadable entry.
	scoped := objectscope.WithRegistryScope(tenantctx.WithTenant(ctx, tenantctx.SystemTenantID))
	listReq := &service.ListObjectsRequest{Prefix: objectKey(entityTypeManifest, storage.manifestKey("apps/web:"+sigDigest))}
	_, err = objects.ListObjects(scoped, listReq)
	require.NoError(t, err, "a listing without the strict marker skips an unreadable entry")
	_, err = objects.ListObjects(objectscope.WithStrictCatalogReads(scoped), listReq)
	require.Error(t, err, "a strict listing fails on an unreadable entry")
}

// bytesMissingObjectStore is the real object-storage service, except
// that reading missKey fails as the service does when the catalog entry
// is live but the backend no longer has the bytes.
type bytesMissingObjectStore struct {
	service.ObjectStorageService
	missKey string
}

func (s *bytesMissingObjectStore) GetObject(ctx context.Context, req *service.GetObjectRequest) (*service.GetObjectResponse, error) {
	if s.missKey != "" && req.Key == s.missKey {
		return nil, api.NewStorageOperationError("objectstorage.GetObject", "read from backend",
			api.NewStorageKeyNotFoundError("MemoryStorage.Get", req.Key))
	}
	return s.ObjectStorageService.GetObject(ctx, req)
}

// TestObjectStorage_ListReferrersBytesMissing checks that a referrer
// whose catalog entry is live but whose bytes are gone fails the strict
// referrers listing instead of dropping out of it, while a non-strict
// listing skips it.
func TestObjectStorage_ListReferrersBytesMissing(t *testing.T) {
	ctx := context.Background()
	objects, _ := newObjectStorageServiceWithCatalog(t)
	store := &bytesMissingObjectStore{ObjectStorageService: objects}
	storage, err := NewObjectStorage(store, nil)
	require.NoError(t, err)
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })

	image := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	subject, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", "v1", manifestV1, image)
	require.NoError(t, err)
	sig := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `","artifactType":"application/vnd.example.signature",` +
		`"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},` +
		`"layers":[],"subject":{"mediaType":"` + manifestV1 + `","digest":"` + subject + `","size":` + strconv.Itoa(len(image)) + `}}`)
	sigDigest, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", sha256Digest(sig), manifestV1, sig)
	require.NoError(t, err)
	got, err := reg.ListReferrers(ctx, "apps/web", subject, "")
	require.NoError(t, err)
	require.Len(t, got, 1)

	store.missKey = objectKey(entityTypeManifest, storage.manifestKey("apps/web:"+sigDigest))

	if got, err := reg.ListReferrers(ctx, "apps/web", subject, ""); err == nil {
		t.Errorf("ListReferrers with a referrer's bytes missing = %+v, want an error", got)
	}
	res, err := storage.ListManifests(ctx, ListOptions{Repository: "apps/web", Strict: false})
	require.NoError(t, err)
	refs := make([]string, 0, len(res.Manifests))
	for _, m := range res.Manifests {
		refs = append(refs, m.Reference)
	}
	assert.Contains(t, refs, "apps/web:v1")
	assert.NotContains(t, refs, "apps/web:"+sigDigest)
}

// newObjectStoreRegistry is a Registry whose storage is the
// object-storage service.
func newObjectStoreRegistry(t *testing.T) (*Registry, service.ObjectStorageService) {
	t.Helper()
	objects := newObjectStorageService(t)
	storage, err := NewObjectStorage(objects, nil)
	require.NoError(t, err)
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })
	return reg, objects
}

// TestObjectStorage_DigestReferenceRoundTrip pushes an image by digest
// reference (name@sha256:...) through the registry into the real
// object-storage service and pulls it back by the same reference.
func TestObjectStorage_DigestReferenceRoundTrip(t *testing.T) {
	reg, _ := newObjectStoreRegistry(t)
	ctx := context.Background()

	layer := []byte("digest layer")
	require.NoError(t, reg.Push(ctx, "apps/web:v1", signTestImage(nil, layer), PushOptions{}))
	stored, err := reg.storage.GetManifest(ctx, "apps/web:v1")
	require.NoError(t, err)
	// The pinned reference names the digest of the published body.
	digest := stored.ContentDigest
	require.NotEmpty(t, digest)

	ref := "apps/web@" + digest
	// The tag push already wrote this digest record; republish it.
	require.NoError(t, reg.Push(ctx, ref, signTestImage(nil, layer), PushOptions{AllowOverwrite: true}))
	img, err := reg.Pull(ctx, ref, PullOptions{})
	require.NoError(t, err)
	require.Len(t, img.Layers, 1)
	assert.Equal(t, layer, img.Layers[0].Content)
}

// blobReadCountingStore counts the GetObject reads of one object key.
type blobReadCountingStore struct {
	service.ObjectStorageService
	mu    sync.Mutex
	key   string
	reads int
}

func (s *blobReadCountingStore) GetObject(ctx context.Context, req *service.GetObjectRequest) (*service.GetObjectResponse, error) {
	s.mu.Lock()
	if req.Key == s.key {
		s.reads++
	}
	s.mu.Unlock()
	return s.ObjectStorageService.GetObject(ctx, req)
}

func TestObjectStorage_BlobSizeWithoutRecordReadsMetadataOnly(t *testing.T) {
	ctx := context.Background()
	objects := &blobReadCountingStore{ObjectStorageService: newObjectStorageService(t)}
	storage, err := NewObjectStorage(objects, nil)
	require.NoError(t, err)
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Close() })

	for _, n := range []int{0, 3000} {
		content := bytes.Repeat([]byte{0x42}, n)
		digest := sha256Digest(content)
		require.NoError(t, reg.PutBlob(ctx, "apps/web", digest, content))
		key := reg.storage.blobKey(digest)
		// A blob stored before size records existed has none.
		require.NoError(t, reg.storage.client.Delete(ctx, entityTypeBlobSize, key))
		objects.mu.Lock()
		objects.key, objects.reads = objectKey(entityTypeBlob, key), 0
		objects.mu.Unlock()

		size, err := reg.BlobSize(ctx, "apps/web", digest)
		require.NoError(t, err)
		assert.Equal(t, int64(n), size)
		objects.mu.Lock()
		reads := objects.reads
		objects.mu.Unlock()
		assert.Zero(t, reads, "BlobSize read the blob bytes of a %d-byte blob", n)

		// The size record is backfilled.
		value, found, err := reg.storage.client.Get(ctx, entityTypeBlobSize, key)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, strconv.Itoa(n), string(value))
	}
}

// TestObjectStorage_RegistryRoundTrip pushes blobs and manifests through
// the registry into the object-storage service and reads them back:
// blobs (an empty one included), manifests by tag and by digest, tags,
// repositories, referrers and deletion.
func TestObjectStorage_RegistryRoundTrip(t *testing.T) {
	reg, objects := newObjectStoreRegistry(t)
	ctx := context.Background()

	layer := []byte("layer bytes")
	layerDigest := sha256Digest(layer)
	require.NoError(t, reg.PutBlob(ctx, "alpine", layerDigest, layer))
	emptyDigest := sha256Digest(nil)
	require.NoError(t, reg.PutBlob(ctx, "alpine", emptyDigest, []byte{}))

	got, err := reg.GetBlob(ctx, "alpine", layerDigest)
	require.NoError(t, err)
	assert.Equal(t, layer, got)
	got, err = reg.GetBlob(ctx, "alpine", emptyDigest)
	require.NoError(t, err)
	assert.Empty(t, got)
	ok, err := reg.BlobExists(ctx, "alpine", sha256Digest([]byte("absent")))
	require.NoError(t, err)
	assert.False(t, ok)
	_, err = reg.GetBlob(ctx, "alpine", sha256Digest([]byte("absent")))
	assert.ErrorAs(t, err, &BlobNotFoundError{})

	// The blob is an object in the object-storage service.
	obj, err := objects.GetObject(objectscope.WithRegistryScope(tenantctx.WithSystem(ctx)), &service.GetObjectRequest{Key: objectKey(entityTypeBlob, "registry/blobs/"+normalizeDigest(layerDigest))})
	require.NoError(t, err)
	assert.Equal(t, layer, obj.Value)

	image := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + emptyDigest + `","size":0},` +
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":"` + layerDigest + `","size":11}]}`)
	subject, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", "v1", manifestV1, image)
	require.NoError(t, err)
	_, err = withLinkedBlobs(reg).PutManifest(ctx, "apps/web", "v2", manifestV1, image)
	require.NoError(t, err)
	sig := []byte(`{"schemaVersion":2,"mediaType":"` + manifestV1 + `","artifactType":"application/vnd.example.signature",` +
		`"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"` + emptyDigest + `","size":0},"layers":[],` +
		`"subject":{"mediaType":"` + manifestV1 + `","digest":"` + subject + `","size":1}}`)
	sigDigest, err := withLinkedBlobs(reg).PutManifest(ctx, "apps/web", sha256Digest(sig), manifestV1, sig)
	require.NoError(t, err)

	for _, ref := range []string{"v1", subject} {
		mt, body, err := reg.GetManifest(ctx, "apps/web", ref)
		require.NoError(t, err, ref)
		assert.Equal(t, manifestV1, mt)
		assert.Contains(t, string(body), layerDigest)
	}
	tags, err := reg.ListTags(ctx, "apps/web")
	require.NoError(t, err)
	assert.Equal(t, []string{"v1", "v2"}, tags)
	repos, err := reg.ListRepositories(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"apps/web"}, repos)
	refs, err := reg.ListReferrers(ctx, "apps/web", subject, "")
	require.NoError(t, err)
	require.Len(t, refs, 1)
	assert.Equal(t, sigDigest, refs[0].Digest)

	require.NoError(t, reg.DeleteManifest(ctx, "apps/web", "v2"))
	_, _, err = reg.GetManifest(ctx, "apps/web", "v2")
	assert.ErrorAs(t, err, &ManifestNotFoundError{})
	tags, err = reg.ListTags(ctx, "apps/web")
	require.NoError(t, err)
	assert.Equal(t, []string{"v1"}, tags)
	// Deleting again is not an error.
	require.NoError(t, reg.DeleteManifest(ctx, "apps/web", "v2"))
}

// TestObjectStoreClient_ListPages walks a listing across pages.
func TestObjectStoreClient_ListPages(t *testing.T) {
	client, err := NewObjectStoreClient(newObjectStorageService(t))
	require.NoError(t, err)
	ctx := context.Background()
	for _, k := range []string{"ns/a", "ns/b", "ns/c", "other/d"} {
		require.NoError(t, client.Put(ctx, entityTypeTag, k, []byte(k), 0))
	}
	require.NoError(t, client.Put(ctx, entityTypeBlob, "ns/blob", []byte("x"), 0))

	var all []string
	cursor := ""
	for {
		keys, next, more, err := client.List(ctx, entityTypeTag, "ns/", 2, cursor)
		require.NoError(t, err)
		all = append(all, keys...)
		if !more || next == "" {
			break
		}
		cursor = next
	}
	assert.ElementsMatch(t, []string{"ns/a", "ns/b", "ns/c"}, all)
}

// TestObjectStoreClient_WritesRegistryScope checks that the registry's
// objects are owned by the registry scope, so the ordinary object API does
// not reach them.
func TestObjectStoreClient_WritesRegistryScope(t *testing.T) {
	objects, cat := newObjectStorageServiceWithCatalog(t)
	client, err := NewObjectStoreClient(objects)
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, client.Put(ctx, entityTypeBlob, "ns/blob", []byte("x"), 0))

	entry, err := cat.GetEntry(ctx, registryCatalogKey(objectKey(entityTypeBlob, "ns/blob")))
	require.NoError(t, err)
	assert.Equal(t, objectscope.RegistryScope, entry.TenantID)

	_, err = objects.GetObject(tenantctx.WithSystem(ctx), &service.GetObjectRequest{Key: objectKey(entityTypeBlob, "ns/blob")})
	require.Error(t, err)
}

// TestObjectPathEscape checks that the escape makes valid object paths,
// inverts, keeps prefixes and never maps two keys to one path.
func TestObjectPathEscape(t *testing.T) {
	keys := []string{
		"registry/manifests/apps/web:v1",
		"registry/manifests/apps/web:sha256:" + repeat64("a"),
		"registry/blobs/sha256/" + repeat64("b"),
		"registry/tags/my_app:v_1",
		"a_c", "a:", "a_u", "a_",
		"registry/manifests/apps/web@sha256:" + repeat64("a"),
		"a@", "a_a",
	}
	seen := map[string]string{}
	for _, k := range keys {
		p := escapeObjectPath(k)
		assert.True(t, catalog.IsValidPath(p), "%q -> %q is not a valid object path", k, p)
		back, ok := unescapeObjectPath(p)
		assert.True(t, ok, k)
		assert.Equal(t, k, back)
		if other, dup := seen[p]; dup {
			t.Errorf("%q and %q both escape to %q", k, other, p)
		}
		seen[p] = k
		assert.True(t, strings.HasPrefix(p, escapeObjectPath(k[:len(k)/2])), "prefix of %q", k)
	}
	for _, bad := range []string{"a_", "a_x", "_"} {
		_, ok := unescapeObjectPath(bad)
		assert.False(t, ok, bad)
	}
}

// TestObjectStoreClient_Errors covers the client's refusals and the
// object store's failures.
func TestObjectStoreClient_Errors(t *testing.T) {
	_, err := NewObjectStoreClient(nil)
	assert.ErrorAs(t, err, &NilClientError{})
	_, err = NewObjectStorage(nil, nil)
	assert.ErrorAs(t, err, &NilClientError{})

	client, err := NewObjectStoreClient(newObjectStorageService(t))
	require.NoError(t, err)
	err = client.Put(context.Background(), entityTypeBlob, "k", []byte("v"), time.Minute)
	assert.ErrorAs(t, err, &ObjectStoreTTLError{})
	err = client.Put(context.Background(), sessionEntityType, "k", []byte("v"), -time.Minute)
	assert.ErrorAs(t, err, &ObjectStoreTTLError{})

	boom := errors.New("object store down")
	failing, err := NewObjectStoreClient(failingObjectStore{err: boom})
	require.NoError(t, err)
	_, _, err = failing.Get(context.Background(), entityTypeBlob, "k")
	assert.ErrorIs(t, err, boom)
	assert.ErrorIs(t, failing.Delete(context.Background(), entityTypeBlob, "k"), boom)
	_, _, _, err = failing.List(context.Background(), entityTypeBlob, "", 1, "")
	assert.ErrorIs(t, err, boom)
}

// TestObjectStoreClient_AttestedSession drives a challenge, an attestation
// and a session reuse through the auth handler over the object-store
// adapter, and checks a stored session stops resolving at its TTL.
func TestObjectStoreClient_AttestedSession(t *testing.T) {
	ctx := context.Background()
	client, err := NewObjectStoreClient(newObjectStorageService(t))
	require.NoError(t, err)

	handler, err := NewRegistryAuthHandler(&mockAttestor{}, &mockPolicyEngine{}, client)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/v2/test/manifests/latest", nil)
	req.Header.Set(HeaderAttestationEvidence, createTestEvidence(t, handler, "client-a"))
	session, err := handler.Authenticate(ctx, req)
	require.NoError(t, err)

	reused, err := handler.LookupSession(ctx, session.SessionID)
	require.NoError(t, err)
	assert.Equal(t, "client-a", reused.ClientID)

	require.NoError(t, client.Put(ctx, sessionEntityType, "short", []byte("v"), 50*time.Millisecond))
	value, found, err := client.Get(ctx, sessionEntityType, "short")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []byte("v"), value)
	time.Sleep(100 * time.Millisecond)
	_, found, err = client.Get(ctx, sessionEntityType, "short")
	require.NoError(t, err)
	assert.False(t, found, "a session past its TTL must read as absent")
}

// TestObjectStoreClient_BackendKeyNotFound covers the object store
// wrapping a backend key miss in a storage-coded error: the client and
// the registry storage read it as a missing object, while any other
// storage failure still surfaces.
func TestObjectStoreClient_BackendKeyNotFound(t *testing.T) {
	ctx := context.Background()
	miss := api.NewStorageOperationError("objectstorage.GetObject", "read from backend",
		api.NewStorageKeyNotFoundError("MemoryStorage.Get", "k"))

	client, err := NewObjectStoreClient(failingObjectStore{err: miss})
	require.NoError(t, err)
	value, found, err := client.Get(ctx, entityTypeBlob, "k")
	var bytesMissing ObjectBytesMissingError
	assert.ErrorAs(t, err, &bytesMissing)
	var knf *api.StorageKeyNotFoundError
	assert.ErrorAs(t, err, &knf)
	assert.ErrorIs(t, err, knf)
	assert.False(t, found)
	assert.Nil(t, value)
	assert.NoError(t, client.Delete(ctx, entityTypeBlob, "k"))

	storage, err := NewObjectStorage(failingObjectStore{err: miss}, nil)
	require.NoError(t, err)
	_, err = storage.GetManifest(ctx, "apps/web:v2")
	assert.ErrorAs(t, err, &ManifestNotFoundError{})
	digest := sha256Digest([]byte("x"))
	_, err = storage.GetBlob(ctx, digest)
	assert.ErrorAs(t, err, &BlobNotFoundError{})
	// A catalog entry whose bytes are missing is not an absent manifest:
	// the no-overwrite guard must not replace it.
	exists, err := storage.ManifestExists(ctx, "apps/web:v2")
	assert.ErrorAs(t, err, &ErrStorageError{})
	assert.ErrorAs(t, err, &ObjectBytesMissingError{})
	assert.False(t, exists)
	exists, err = storage.BlobExists(ctx, digest)
	require.NoError(t, err)
	assert.False(t, exists)

	disk := errors.New("disk")
	broken := api.NewStorageOperationError("objectstorage.GetObject", "read from backend", disk)
	failing, err := NewObjectStoreClient(failingObjectStore{err: broken})
	require.NoError(t, err)
	_, found, err = failing.Get(ctx, entityTypeBlob, "k")
	assert.ErrorIs(t, err, disk)
	assert.False(t, found)

	brokenStorage, err := NewObjectStorage(failingObjectStore{err: broken}, nil)
	require.NoError(t, err)
	_, err = brokenStorage.GetManifest(ctx, "apps/web:v2")
	assert.ErrorAs(t, err, &ErrStorageError{})
	assert.False(t, errors.As(err, &ManifestNotFoundError{}))
}

// TestObjectStoreClient_CatalogFailureIsNotAbsence covers the object
// store reporting every catalog lookup failure as not-found: only a
// catalog entry-not-found cause is a missing object.
func TestObjectStoreClient_CatalogFailureIsNotAbsence(t *testing.T) {
	ctx := context.Background()
	corrupt := errors.New("corrupt entry")
	broken := api.NewNotFoundWithCauseError("objectstorage.GetObject", "object",
		catalog.NewDecodingError("k", corrupt))

	client, err := NewObjectStoreClient(failingObjectStore{err: broken})
	require.NoError(t, err)
	_, found, err := client.Get(ctx, entityTypeManifest, "k")
	assert.ErrorIs(t, err, corrupt)
	assert.False(t, found)
	assert.ErrorIs(t, client.Delete(ctx, entityTypeManifest, "k"), corrupt)

	storage, err := NewObjectStorage(failingObjectStore{err: broken}, nil)
	require.NoError(t, err)
	exists, err := storage.ManifestExists(ctx, "apps/web:v2")
	assert.ErrorAs(t, err, &ErrStorageError{})
	assert.False(t, exists)

	miss := api.NewNotFoundWithCauseError("objectstorage.GetObject", "object",
		catalog.NewEntryNotFoundError("k"))
	missing, err := NewObjectStoreClient(failingObjectStore{err: miss})
	require.NoError(t, err)
	value, found, err := missing.Get(ctx, entityTypeManifest, "k")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Nil(t, value)
	assert.NoError(t, missing.Delete(ctx, entityTypeManifest, "k"))
}

type failingObjectStore struct{ err error }

func (f failingObjectStore) PutObject(context.Context, *service.PutObjectRequest) (*service.PutObjectResponse, error) {
	return nil, f.err
}

func (f failingObjectStore) GetObject(context.Context, *service.GetObjectRequest) (*service.GetObjectResponse, error) {
	return nil, f.err
}

func (f failingObjectStore) DeleteObject(context.Context, *service.DeleteObjectRequest) (*service.DeleteObjectResponse, error) {
	return nil, f.err
}

func (f failingObjectStore) ListObjects(context.Context, *service.ListObjectsRequest) (*service.ListObjectsResponse, error) {
	return nil, f.err
}
