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
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ObjectStore is the part of the go-quicbaas object-storage service
// (pkg/service, which re-exports go-objstore) the registry keeps its
// blobs, manifests and tags in. service.ObjectStorageService
// satisfies it.
type ObjectStore interface {
	PutObject(ctx context.Context, req *service.PutObjectRequest) (*service.PutObjectResponse, error)
	GetObject(ctx context.Context, req *service.GetObjectRequest) (*service.GetObjectResponse, error)
	DeleteObject(ctx context.Context, req *service.DeleteObjectRequest) (*service.DeleteObjectResponse, error)
	ListObjects(ctx context.Context, req *service.ListObjectsRequest) (*service.ListObjectsResponse, error)
}

const (
	// objectContentType is the content type registry objects are
	// stored with; the registry tracks OCI media types itself.
	objectContentType = "application/octet-stream"

	// objectEmptyTag marks an object holding a zero-length value: the
	// object-storage service refuses empty values, and an empty blob
	// is a valid OCI blob.
	objectEmptyTag = "ociregistry.empty"
	// objectExpiresTag carries the expiry (Unix nanoseconds) of an
	// object stored with a TTL; only sessions are.
	objectExpiresTag = "ociregistry.expires"
)

// objectStatusActive is the catalog status of a live object.
var objectStatusActive = string(catalog.StatusActive)

// isObjectNotFound reports whether err says the object is missing. The
// object store reports every catalog lookup failure as not-found with
// the catalog error as its cause, so that wrapper is a miss only when
// the cause is a catalog entry-not-found. Otherwise a not-found code,
// or a storage key-not-found anywhere in the chain (the object store
// wraps a backend miss in a storage error), is a miss.
func isObjectNotFound(err error) bool {
	var withCause *api.NotFoundWithCauseError
	if errors.As(err, &withCause) {
		return withCause.Cause == nil || catalog.IsNotFound(withCause.Cause)
	}
	if qberrors.IsNotFound(err) {
		return true
	}
	var knf *api.StorageKeyNotFoundError
	return errors.As(err, &knf)
}

// ObjectStoreClient is the QuicBaaSStorageClient over the object-storage
// service: each (entityType, key) pair is the object "entityType:key".
// The registry always acts as the system tenant under the registry scope,
// so its objects are never an ordinary tenant's objects: who may reach the registry is
// the /v2/ gates' decision, not the object store's.
type ObjectStoreClient struct {
	objects ObjectStore
}

// ObjectStoreOption configures an ObjectStoreClient. No option may change
// the tenant the registry acts as.
type ObjectStoreOption func(*ObjectStoreClient)

// NewObjectStoreClient returns the storage client over objects.
func NewObjectStoreClient(objects ObjectStore, opts ...ObjectStoreOption) (*ObjectStoreClient, error) {
	if objects == nil {
		return nil, NilClientError{Client: "object storage"}
	}
	c := &ObjectStoreClient{objects: objects}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// NewObjectStorage returns the registry storage kept in the
// object-storage service.
func NewObjectStorage(objects ObjectStore, storageOpts []StorageOption, clientOpts ...ObjectStoreOption) (*QuicBaaSStorage, error) {
	client, err := NewObjectStoreClient(objects, clientOpts...)
	if err != nil {
		return nil, err
	}
	return NewQuicBaaSStorage(client, storageOpts...)
}

func (c *ObjectStoreClient) ctx(ctx context.Context) context.Context {
	return objectscope.WithRegistryScope(tenantctx.WithTenant(ctx, tenantctx.SystemTenantID))
}

// objectKey is the object-store key of (entityType, key): the entity
// type is the namespace and the escaped key the path.
func objectKey(entityType, key string) string {
	return objectscope.RegistryKeyspace + entityType + "/" + escapeObjectPath(key)
}

// escapeObjectPath makes a registry key a valid object path. Paths
// allow letters, digits, '-', '_', '.' and '/', and registry keys also
// carry ':' (name:tag, sha256:...) and '@' (name@sha256:... digest
// references). The escape is per character, so it is reversible and an
// escaped prefix is a prefix of the escaped key: '_' becomes "_u", ':'
// becomes "_c" and '@' becomes "_a".
func escapeObjectPath(key string) string {
	if !strings.ContainsAny(key, "_:@") {
		return key
	}
	var b strings.Builder
	b.Grow(len(key) + 8)
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '_':
			b.WriteString("_u")
		case ':':
			b.WriteString("_c")
		case '@':
			b.WriteString("_a")
		default:
			b.WriteByte(key[i])
		}
	}
	return b.String()
}

// unescapeObjectPath inverts escapeObjectPath ("_u" is '_', "_c" is ':'
// and "_a" is '@'); ok is false for a path escapeObjectPath cannot have
// produced.
func unescapeObjectPath(path string) (string, bool) {
	if !strings.Contains(path, "_") {
		return path, true
	}
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		if path[i] != '_' {
			b.WriteByte(path[i])
			continue
		}
		if i+1 == len(path) {
			return "", false
		}
		i++
		switch path[i] {
		case 'u':
			b.WriteByte('_')
		case 'c':
			b.WriteByte(':')
		case 'a':
			b.WriteByte('@')
		default:
			return "", false
		}
	}
	return b.String(), true
}

// Put stores value under (entityType, key). The object store keeps
// objects until they are deleted, so ttl must be zero, except for an
// attested session: its expiry is stored with it and Get reads an
// expired session as absent.
func (c *ObjectStoreClient) Put(ctx context.Context, entityType, key string, value []byte, ttl time.Duration) error {
	if ttl != 0 && (entityType != sessionEntityType || ttl < 0) {
		return ObjectStoreTTLError{TTL: ttl}
	}
	req := &service.PutObjectRequest{
		Key:         objectKey(entityType, key),
		Value:       value,
		ContentType: objectContentType,
	}
	if len(value) == 0 {
		req.Value = []byte{0}
		req.Tags = map[string]string{objectEmptyTag: "true"}
	}
	if ttl > 0 {
		if req.Tags == nil {
			req.Tags = map[string]string{}
		}
		req.Tags[objectExpiresTag] = strconv.FormatInt(time.Now().Add(ttl).UnixNano(), 10)
	}
	_, err := c.objects.PutObject(c.ctx(ctx), req)
	return err
}

// PutStream stores size bytes read from r under key without holding the
// value in memory when the object service streams; otherwise it reads the
// value and stores it with Put. A body that is not exactly size bytes, or
// that verify (when set) refuses once it is read, is never stored under
// key.
func (c *ObjectStoreClient) PutStream(ctx context.Context, entityType, key string, r io.Reader, size int64, verify func() error) error {
	streamer, ok := c.objects.(service.PutObjectStreamer)
	if !ok || size <= 0 {
		value, err := io.ReadAll(io.LimitReader(r, size+1))
		if err != nil {
			return err
		}
		if int64(len(value)) != size {
			return &service.StreamSizeMismatchError{Declared: size, Read: int64(len(value))}
		}
		if verify != nil {
			if err := verify(); err != nil {
				return err
			}
		}
		return c.Put(ctx, entityType, key, value, 0)
	}
	_, err := streamer.PutObjectStream(c.ctx(ctx), &service.PutObjectStreamRequest{
		PutObjectRequest: service.PutObjectRequest{
			Key:         objectKey(entityType, key),
			ContentType: objectContentType,
		},
		Body:   r,
		Size:   size,
		Verify: verify,
	})
	return err
}

// isBackendKeyMiss reports whether err is the backend missing the key of
// an object whose catalog entry was read: the object store reads the
// catalog and the backend under one key lock, so this is lost bytes
// behind a live entry, not a concurrent delete.
func isBackendKeyMiss(err error) bool {
	var withCause *api.NotFoundWithCauseError
	if errors.As(err, &withCause) {
		return false
	}
	var knf *api.StorageKeyNotFoundError
	return errors.As(err, &knf)
}

// Get returns the value under (entityType, key); found is false when
// the catalog has no entry for it. A catalog entry whose bytes the
// backend no longer has is an ObjectBytesMissingError, not absence.
func (c *ObjectStoreClient) Get(ctx context.Context, entityType, key string) ([]byte, bool, error) {
	resp, err := c.objects.GetObject(c.ctx(ctx), &service.GetObjectRequest{
		Key:             objectKey(entityType, key),
		IncludeMetadata: true,
	})
	if err != nil {
		if isBackendKeyMiss(err) {
			return nil, false, ObjectBytesMissingError{EntityType: entityType, Key: key, Cause: err}
		}
		if isObjectNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if expires, ok := resp.Tags[objectExpiresTag]; ok {
		// An unreadable expiry is read as expired: a session never
		// outlives the time it was stored with.
		at, perr := strconv.ParseInt(expires, 10, 64)
		if perr != nil || time.Now().UnixNano() >= at {
			_ = c.Delete(ctx, entityType, key)
			return nil, false, nil
		}
	}
	if resp.Tags[objectEmptyTag] == "true" {
		return []byte{}, true, nil
	}
	return resp.Value, true, nil
}

// objectHeader is the optional metadata read of an ObjectStore.
type objectHeader interface {
	HeadObject(ctx context.Context, req *service.HeadObjectRequest) (*service.HeadObjectResponse, error)
}

// Size returns the stored size of the object under (entityType, key) from
// its metadata, without reading its bytes. An object stored empty reports 0.
func (c *ObjectStoreClient) Size(ctx context.Context, entityType, key string) (int64, bool, error) {
	header, ok := c.objects.(objectHeader)
	if !ok {
		return 0, false, errBlobSizeUnavailable
	}
	resp, err := header.HeadObject(c.ctx(ctx), &service.HeadObjectRequest{Key: objectKey(entityType, key)})
	if err != nil {
		if isObjectNotFound(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if resp == nil || !resp.Exists {
		return 0, false, nil
	}
	if resp.Tags[objectEmptyTag] == "true" {
		return 0, true, nil
	}
	return resp.Size, true, nil
}

// Delete removes (entityType, key); removing what is not there is not
// an error.
func (c *ObjectStoreClient) Delete(ctx context.Context, entityType, key string) error {
	_, err := c.objects.DeleteObject(c.ctx(ctx), &service.DeleteObjectRequest{Key: objectKey(entityType, key)})
	if err != nil && !isObjectNotFound(err) {
		return err
	}
	return nil
}

// List returns the live keys of entityType that begin with prefix. A
// listed key whose catalog record cannot be read fails the listing
// rather than dropping out of it.
func (c *ObjectStoreClient) List(ctx context.Context, entityType, prefix string, limit int, cursor string) ([]string, string, bool, error) {
	resp, err := c.objects.ListObjects(objectscope.WithStrictCatalogReads(c.ctx(ctx)), &service.ListObjectsRequest{
		Prefix: objectKey(entityType, prefix),
		Limit:  limit,
		Cursor: cursor,
	})
	if err != nil {
		return nil, "", false, err
	}
	keys := make([]string, 0, len(resp.Objects))
	for _, o := range resp.Objects {
		if o == nil || (o.Status != "" && o.Status != objectStatusActive) {
			continue
		}
		path, ok := strings.CutPrefix(o.Key, objectscope.RegistryKeyspace+entityType+"/")
		if !ok {
			continue
		}
		key, ok := unescapeObjectPath(path)
		if !ok {
			continue
		}
		keys = append(keys, key)
	}
	return keys, resp.NextCursor, resp.HasMore, nil
}
