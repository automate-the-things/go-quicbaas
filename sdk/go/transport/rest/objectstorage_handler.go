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

package rest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const (
	// objectStorageObjectsPath is the server's object route: the object key
	// follows it, and the listing is served at the path itself.
	objectStorageObjectsPath = "/api/v1/objects/"
	// objectStorageByTenantPath lists one tenant's objects.
	objectStorageByTenantPath = "/api/v1/objects/by-tenant/"

	objectStorageTenantHeader = "X-Tenant-ID"
	objectStorageDefaultType  = "application/octet-stream"
)

// isObjectStorageService reports whether service names the ObjectStorage
// service the objectstorage SDK client sends.
func isObjectStorageService(service string) bool {
	return trimRESTServicePrefix(service) == "ObjectStorage"
}

// objectStorageRequestHandler handles one ObjectStorage verb.
type objectStorageRequestHandler func(t *Transport, ctx context.Context, req interface{}) (interface{}, error)

// objectStorageRequestHandlers are the ObjectStorage verbs the REST API serves.
var objectStorageRequestHandlers = map[string]objectStorageRequestHandler{
	"PutObject":    handleObjectStoragePutObject,
	"GetObject":    handleObjectStorageGetObject,
	"DeleteObject": handleObjectStorageDeleteObject,
	"HeadObject":   handleObjectStorageHeadObject,
	"ListObjects":  handleObjectStorageListObjects,
	"ListByTenant": handleObjectStorageListByTenant,
}

// handleObjectStorageRequest sends one ObjectStorage verb to its
// /api/v1/objects route and returns the objectstorage client's reply type.
func (t *Transport) handleObjectStorageRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	handler, ok := objectStorageRequestHandlers[method]
	if !ok {
		return nil, errors.New(errors.CodeUnimplemented, "rest.objectstorage."+method,
			"ObjectStorage method is not served by the REST API")
	}
	return handler(t, ctx, req)
}

func objectStorageInvalidRequest(method string) error {
	return errors.NewInvalidInput("rest.objectstorage."+method,
		"invalid request type, expected *objectstorage."+method+"Request")
}

// objectStorageKeyPath is the object route for key, each path segment
// escaped.
func objectStorageKeyPath(key string) string {
	segments := splitPathSegments(key)
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return objectStorageObjectsPath + joinPathSegments(segments)
}

// objectStorageTenantHeaders carries the request's tenant, when it names one.
func objectStorageTenantHeaders(tenantID string) map[string]string {
	headers := map[string]string{}
	if tenantID != "" {
		headers[objectStorageTenantHeader] = tenantID
	}
	return headers
}

// objectStoragePagingQuery encodes the listing parameters the server reads.
func objectStoragePagingQuery(q url.Values, limit int, cursor string, includeTags bool) string {
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if includeTags {
		q.Set("include_tags", "true")
	}
	if encoded := q.Encode(); encoded != "" {
		return "?" + encoded
	}
	return ""
}

func handleObjectStoragePutObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.PutObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("PutObject")
	}
	if r.ReplicationPolicy != nil || r.ArchivePolicy != nil || r.RetentionPolicy != nil {
		return nil, errors.New(errors.CodeUnimplemented, "rest.objectstorage.PutObject",
			"per-object policies are not accepted by the REST object upload")
	}

	headers := objectStorageTenantHeaders(r.TenantID)
	headers["Content-Type"] = objectStorageDefaultType
	if r.ContentType != "" {
		headers["Content-Type"] = r.ContentType
	}
	if r.TargetBackend != "" {
		headers["X-Target-Backend"] = r.TargetBackend
	}
	if r.ShardID != 0 {
		headers["X-Shard-ID"] = strconv.FormatUint(r.ShardID, 10)
	}
	if len(r.Checksum) > 0 {
		headers["X-Checksum-SHA256"] = hex.EncodeToString(r.Checksum)
	}

	endpoint := objectStorageKeyPath(r.Key)
	if len(r.Tags) > 0 {
		tags, err := json.Marshal(r.Tags)
		if err != nil {
			return nil, errors.Wrap(err, errors.CodeInvalidInput, "rest.objectstorage.PutObject", "failed to encode tags")
		}
		endpoint += "?" + url.Values{"tags": {string(tags)}}.Encode()
	}

	raw, err := t.doRawRequest(ctx, http.MethodPut, endpoint, r.Value, headers)
	if err != nil {
		return nil, err
	}
	var resp objectstorage.PutObjectResponse
	if err := json.Unmarshal(raw.Body, &resp); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "rest.objectstorage.PutObject", "failed to decode response")
	}
	return &resp, nil
}

func handleObjectStorageGetObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.GetObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("GetObject")
	}
	endpoint := objectStorageKeyPath(r.Key)
	if r.IncludeMetadata {
		endpoint += "?metadata=true"
	}
	headers := objectStorageTenantHeaders(r.TenantID)
	headers["Accept"] = "*/*"
	raw, err := t.doRawRequest(ctx, http.MethodGet, endpoint, nil, headers)
	if err != nil {
		return nil, err
	}
	return &objectstorage.GetObjectResponse{
		Key:         r.Key,
		Value:       raw.Body,
		ContentType: raw.Header.Get("Content-Type"),
		Size:        int64(len(raw.Body)),
		Checksum:    objectStorageETag(raw.Header),
		Version:     objectStorageVersion(raw.Header),
		TenantID:    r.TenantID,
		ModifiedAt:  objectStorageLastModified(raw.Header),
	}, nil
}

func handleObjectStorageDeleteObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.DeleteObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("DeleteObject")
	}
	var resp objectstorage.DeleteObjectResponse
	if err := t.doJSONRequestWithHeaders(ctx, http.MethodDelete, objectStorageKeyPath(r.Key), nil, &resp,
		objectStorageTenantHeaders(r.TenantID)); err != nil {
		return nil, err
	}
	return &resp, nil
}

func handleObjectStorageHeadObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.HeadObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("HeadObject")
	}
	raw, err := t.doRawRequestAnyStatus(ctx, http.MethodHead, objectStorageKeyPath(r.Key), nil,
		objectStorageTenantHeaders(r.TenantID))
	if err != nil {
		return nil, err
	}
	// The service answers a missing object (or another tenant's) with
	// Exists false, which the server sends as 404.
	if raw.StatusCode == http.StatusNotFound {
		return &objectstorage.HeadObjectResponse{Key: r.Key, Exists: false}, nil
	}
	if raw.StatusCode >= http.StatusBadRequest {
		return nil, t.parseErrorResponse(raw.StatusCode, raw.Body)
	}
	size, _ := strconv.ParseInt(raw.Header.Get("Content-Length"), 10, 64)
	replicas, _ := strconv.Atoi(raw.Header.Get("X-Replica-Count"))
	tenantID := raw.Header.Get(objectStorageTenantHeader)
	if tenantID == "" {
		tenantID = r.TenantID
	}
	return &objectstorage.HeadObjectResponse{
		Key:          r.Key,
		Exists:       true,
		ContentType:  raw.Header.Get("Content-Type"),
		Size:         size,
		Checksum:     objectStorageETag(raw.Header),
		Version:      objectStorageVersion(raw.Header),
		TenantID:     tenantID,
		Status:       raw.Header.Get("X-Object-Status"),
		ModifiedAt:   objectStorageLastModified(raw.Header),
		ReplicaCount: replicas,
	}, nil
}

func handleObjectStorageListObjects(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.ListObjectsRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("ListObjects")
	}
	q := url.Values{}
	if r.Prefix != "" {
		q.Set("prefix", r.Prefix)
	}
	endpoint := objectStorageObjectsPath + objectStoragePagingQuery(q, r.Limit, r.Cursor, r.IncludeTags)
	var resp objectstorage.ListObjectsResponse
	if err := t.doJSONRequestWithHeaders(ctx, http.MethodGet, endpoint, nil, &resp,
		objectStorageTenantHeaders(r.TenantID)); err != nil {
		return nil, err
	}
	return &resp, nil
}

// handleObjectStorageListByTenant sends ListByTenant to the by-tenant route.
// The tenant goes only in the URL path: the server reads it from the path for
// this route, so the handler sets no X-Tenant-ID header.
func handleObjectStorageListByTenant(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.ListByTenantRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("ListByTenant")
	}
	endpoint := objectStorageByTenantPath + url.PathEscape(r.TenantID) +
		objectStoragePagingQuery(url.Values{}, r.Limit, r.Cursor, r.IncludeTags)
	var resp objectstorage.ListByTenantResponse
	if err := t.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// objectStorageETag decodes the hex checksum the server sends as the ETag.
func objectStorageETag(h http.Header) []byte {
	sum, err := hex.DecodeString(strings.Trim(h.Get("ETag"), `"`))
	if err != nil || len(sum) == 0 {
		return nil
	}
	return sum
}

func objectStorageVersion(h http.Header) uint64 {
	v, _ := strconv.ParseUint(h.Get("X-Object-Version"), 10, 64)
	return v
}

// objectStorageLastModified is the Last-Modified header in Unix nanoseconds,
// or 0 when it is absent.
func objectStorageLastModified(h http.Header) int64 {
	ts, err := http.ParseTime(h.Get("Last-Modified"))
	if err != nil {
		return 0
	}
	return ts.UnixNano()
}
