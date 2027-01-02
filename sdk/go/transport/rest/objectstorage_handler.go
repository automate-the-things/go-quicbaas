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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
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
	if err := t.refusePlaintextObjectRequest(method); err != nil {
		return nil, err
	}
	// The mark makes secretHopRoundTripper refuse any hop, the first one
	// included, that would carry the session token over plaintext http.
	// The object mark makes it refuse any hop, a redirect included, that
	// leaves https for plaintext http, credential or not.
	ctx = withObjectHop(withTenantBearerHop(ctx), method)
	if !objectStorageReadMethods[method] {
		return handler(t, ctx, req)
	}
	// Reads follow the transport's retry policy as every other verb does; a
	// write is sent once, since a retried put would store another version
	// and a retried delete can report a missing object it just removed.
	return t.withRetry(ctx, func() (interface{}, error) { return handler(t, ctx, req) })
}

// objectStorageReadMethods are the ObjectStorage verbs that change nothing,
// so a transient failure can be retried.
var objectStorageReadMethods = map[string]bool{
	"GetObject":    true,
	"HeadObject":   true,
	"ListObjects":  true,
	"ListByTenant": true,
}

// refusePlaintextObjectRequest refuses, before anything is sent, an object
// request to a remote server over anything but https: the request carries
// the object and the session token. A loopback address is not remote; its
// credentials are still refused over plaintext by the bearer-hop guard.
func (t *Transport) refusePlaintextObjectRequest(method string) error {
	u, err := url.Parse(t.baseURL)
	if err != nil {
		return errors.Wrap(err, errors.CodeInvalidInput, "rest.objectstorage."+method, "invalid base URL")
	}
	if u.Scheme == "https" || isLoopbackHost(u.Hostname()) {
		return nil
	}
	return errors.New(errors.CodeForbidden, "rest.objectstorage."+method,
		"refusing to send an object request over "+u.Scheme+" to "+u.Host+": object operations need https")
}

// isLoopbackHost reports whether host is localhost or a loopback IP.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func objectStorageInvalidRequest(method string) error {
	return errors.NewInvalidInput("rest.objectstorage."+method,
		"invalid request type, expected *objectstorage."+method+"Request")
}

// objectStorageKeyPath is the object route for key on the HTTP method,
// each path segment escaped. It refuses a key whose route the server
// dispatches to another handler, so the request never reaches the wrong
// operation: on GET and PUT a key ending in /policy reaches the object
// policy routes, and on GET the keys by-tag and by-tenant/<tenant> reach
// the listing routes.
func objectStorageKeyPath(op, method, key string) (string, error) {
	// An empty segment (a leading, trailing or doubled slash) is in no valid
	// key, and would be dropped on the way and name a different object. A dot
	// segment ("." or "..") is valid after the namespace, but would be resolved
	// on the way, escaped or not: such a key goes as one segment, its slashes
	// escaped, which is no dot segment, and the server decodes it back into the
	// key.
	segments := strings.Split(key, "/")
	dots, inPath := false, false
	for i, s := range segments {
		dot := s == "." || s == ".."
		if s == "" || (dot && !inPath) {
			return "", errors.NewInvalidInput("rest.objectstorage."+op,
				"object key "+strconv.Quote(key)+" has an empty segment, or a dot segment in its namespace")
		}
		dots = dots || dot
		inPath = inPath || strings.Contains(s, ":")
		segments[i] = url.PathEscape(s)
	}
	if dots {
		segments = []string{url.PathEscape(key)}
	}
	// A key whose path names another object route (its policy, or a
	// listing) still reaches the object: the colliding segment goes with its
	// first byte percent-encoded, which no route matches and the server
	// decodes back into the key.
	if i := objectStorageKeyCollision(method, segments); i >= 0 {
		segments[i] = fmt.Sprintf("%%%02X", segments[i][0]) + segments[i][1:]
	}
	return objectStorageObjectsPath + joinPathSegments(segments), nil
}

// objectStorageKeyCollides reports whether the escaped key segments, sent
// with method, match a server object route other than the object itself.
func objectStorageKeyCollides(method string, segments []string) bool {
	return objectStorageKeyCollision(method, segments) >= 0
}

// objectStorageKeyCollision returns the index of the escaped key segment
// that, sent as it is with method, makes the server route the request to a
// handler other than the object's: the last segment "policy" on GET and
// PUT, and on GET a key that is "by-tag" or "by-tenant/<tenant>". It
// returns -1 when the key reaches the object as it is.
func objectStorageKeyCollision(method string, segments []string) int {
	n := len(segments)
	switch method {
	case http.MethodGet, http.MethodPut:
		if n > 1 && segments[n-1] == "policy" {
			return n - 1
		}
	}
	if method == http.MethodGet {
		if n == 1 && segments[0] == "by-tag" {
			return 0
		}
		if n == 2 && segments[0] == "by-tenant" {
			return 0
		}
	}
	return -1
}

// objectStorageTenantHeaders carries the target tenant: the request's, else
// the one bound to ctx by transport.ContextWithTenant. A request and a
// context naming different tenants are refused before anything is sent.
func objectStorageTenantHeaders(ctx context.Context, method, tenantID string) (map[string]string, error) {
	bound := transport.TenantFromContext(ctx)
	if tenantID != "" && bound != "" && tenantID != bound {
		return nil, errors.NewInvalidInput("rest.objectstorage."+method,
			"the request names tenant "+strconv.Quote(tenantID)+" and the context is bound to tenant "+strconv.Quote(bound))
	}
	if tenantID == "" {
		tenantID = bound
	}
	headers := map[string]string{}
	if tenantID != "" {
		headers[objectStorageTenantHeader] = tenantID
	}
	return headers, nil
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

// doObjectRequest sends an object request and returns the answer only when it
// is a success.
func (t *Transport) doObjectRequest(ctx context.Context, op, method, endpoint string, body []byte, headers map[string]string) (*rawResponse, error) {
	raw, err := t.doRawRequestAnyStatus(ctx, method, endpoint, body, headers)
	if err != nil {
		return nil, err
	}
	if err := t.requireObjectSuccess(op, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// doObjectJSONRequest is doObjectRequest without a body, with the answer
// decoded into result.
func (t *Transport) doObjectJSONRequest(ctx context.Context, op, method, endpoint string, result interface{}, headers map[string]string) error {
	raw, err := t.doObjectRequest(ctx, op, method, endpoint, nil, headers)
	if err != nil {
		return err
	}
	if len(raw.Body) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw.Body, result); err != nil {
		return errors.Wrap(err, errors.CodeInternal, "rest.objectstorage."+op, "failed to decode response")
	}
	return nil
}

// requireObjectSuccess refuses an answer that is no success, a redirect
// included: a client whose redirect policy hands it back has not reached the
// object, and the redirect's body is not the object's.
func (t *Transport) requireObjectSuccess(op string, raw *rawResponse) error {
	switch {
	case raw.StatusCode >= http.StatusBadRequest:
		return t.parseErrorResponse(raw.StatusCode, raw.Body)
	case raw.StatusCode < http.StatusOK || raw.StatusCode >= http.StatusMultipleChoices:
		return errors.New(errors.CodeUnknown, "rest.objectstorage."+op,
			"HTTP "+strconv.Itoa(raw.StatusCode)+" is not an answer about the object")
	}
	return nil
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

	headers, err := objectStorageTenantHeaders(ctx, "PutObject", r.TenantID)
	if err != nil {
		return nil, err
	}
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

	endpoint, err := objectStorageKeyPath("PutObject", http.MethodPut, r.Key)
	if err != nil {
		return nil, err
	}
	if len(r.Tags) > 0 {
		tags, err := json.Marshal(r.Tags)
		if err != nil {
			return nil, errors.Wrap(err, errors.CodeInvalidInput, "rest.objectstorage.PutObject", "failed to encode tags")
		}
		endpoint += "?" + url.Values{"tags": {string(tags)}}.Encode()
	}

	raw, err := t.doObjectRequest(ctx, "PutObject", http.MethodPut, endpoint, r.Value, headers)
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
	endpoint, err := objectStorageKeyPath("GetObject", http.MethodGet, r.Key)
	if err != nil {
		return nil, err
	}
	if r.IncludeMetadata {
		endpoint += "?metadata=true"
	}
	headers, err := objectStorageTenantHeaders(ctx, "GetObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	headers["Accept"] = "*/*"
	raw, err := t.doObjectRequest(ctx, "GetObject", http.MethodGet, endpoint, nil, headers)
	if err != nil {
		return nil, err
	}
	tags, err := objectStorageTags("GetObject", raw.Header)
	if err != nil {
		return nil, err
	}
	return &objectstorage.GetObjectResponse{
		Tags:        tags,
		Key:         r.Key,
		Value:       raw.Body,
		ContentType: raw.Header.Get("Content-Type"),
		Size:        int64(len(raw.Body)),
		Checksum:    objectStorageETag(raw.Header),
		Version:     objectStorageVersion(raw.Header),
		TenantID:    raw.Header.Get(objectStorageTenantHeader),
		CreatedAt:   objectStorageCreatedAt(raw.Header),
		ModifiedAt:  objectStorageLastModified(raw.Header),
		Backend:     raw.Header.Get(objectStorageBackendHeader),
	}, nil
}

// errSoftDeleteUnsupported refuses a DeleteObject without Permanent: the
// server keeps no soft-deleted copy.
var errSoftDeleteUnsupported = errors.NewInvalidInput("rest.objectstorage.DeleteObject",
	"soft delete is not supported: set Permanent to delete the object and its backend copies")

func handleObjectStorageDeleteObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.DeleteObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("DeleteObject")
	}
	// The DELETE route has no field for it and always deletes for good, so the
	// soft delete is refused here, before any request is sent.
	if !r.Permanent {
		return nil, errSoftDeleteUnsupported
	}
	endpoint, err := objectStorageKeyPath("DeleteObject", http.MethodDelete, r.Key)
	if err != nil {
		return nil, err
	}
	headers, err := objectStorageTenantHeaders(ctx, "DeleteObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	var resp objectstorage.DeleteObjectResponse
	if err := t.doObjectJSONRequest(ctx, "DeleteObject", http.MethodDelete, endpoint, &resp, headers); err != nil {
		return nil, err
	}
	return &resp, nil
}

func handleObjectStorageHeadObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*objectstorage.HeadObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageInvalidRequest("HeadObject")
	}
	endpoint, err := objectStorageKeyPath("HeadObject", http.MethodHead, r.Key)
	if err != nil {
		return nil, err
	}
	headers, err := objectStorageTenantHeaders(ctx, "HeadObject", r.TenantID)
	if err != nil {
		return nil, err
	}
	raw, err := t.doRawRequestAnyStatus(ctx, http.MethodHead, endpoint, nil, headers)
	if err != nil {
		return nil, err
	}
	// The service answers a missing object (or another tenant's) with
	// Exists false, which the server sends as 404.
	if raw.StatusCode == http.StatusNotFound {
		return &objectstorage.HeadObjectResponse{Key: r.Key, Exists: false}, nil
	}
	if err := t.requireObjectSuccess("HeadObject", raw); err != nil {
		return nil, err
	}
	tags, err := objectStorageTags("HeadObject", raw.Header)
	if err != nil {
		return nil, err
	}
	size, _ := strconv.ParseInt(raw.Header.Get("Content-Length"), 10, 64)
	replicas, _ := strconv.Atoi(raw.Header.Get("X-Replica-Count"))
	tenantID := raw.Header.Get(objectStorageTenantHeader)
	return &objectstorage.HeadObjectResponse{
		Key:          r.Key,
		Exists:       true,
		ContentType:  raw.Header.Get("Content-Type"),
		Size:         size,
		Checksum:     objectStorageETag(raw.Header),
		Version:      objectStorageVersion(raw.Header),
		TenantID:     tenantID,
		Status:       raw.Header.Get("X-Object-Status"),
		CreatedAt:    objectStorageCreatedAt(raw.Header),
		ModifiedAt:   objectStorageLastModified(raw.Header),
		Backend:      raw.Header.Get(objectStorageBackendHeader),
		ReplicaCount: replicas,
		Tags:         tags,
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
	headers, err := objectStorageTenantHeaders(ctx, "ListObjects", r.TenantID)
	if err != nil {
		return nil, err
	}
	var resp objectstorage.ListObjectsResponse
	if err := t.doObjectJSONRequest(ctx, "ListObjects", http.MethodGet, endpoint, &resp, headers); err != nil {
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
	// The listed tenant is the request's, else the one bound to ctx; the two
	// naming different tenants are refused like every other object verb.
	headers, err := objectStorageTenantHeaders(ctx, "ListByTenant", r.TenantID)
	if err != nil {
		return nil, err
	}
	tenantID := headers[objectStorageTenantHeader]
	endpoint := objectStorageByTenantPath + url.PathEscape(tenantID) +
		objectStoragePagingQuery(url.Values{}, r.Limit, r.Cursor, r.IncludeTags)
	var resp objectstorage.ListByTenantResponse
	if err := t.doObjectJSONRequest(ctx, "ListByTenant", http.MethodGet, endpoint, &resp, nil); err != nil {
		return nil, err
	}
	return &resp, nil
}

// objectStorageTagsHeader carries an object's tags on get and head, as a JSON
// object, base64-encoded (standard alphabet, padded) so every tag byte is
// header-safe.
const objectStorageTagsHeader = "X-Object-Tags"

// objectStorageTags decodes the object's tags; an object without tags has no
// header and decodes as nil.
func objectStorageTags(op string, h http.Header) (map[string]string, error) {
	encoded := h.Get(objectStorageTagsHeader)
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "rest.objectstorage."+op, "failed to decode the object tags")
	}
	var tags map[string]string
	if err := json.Unmarshal(raw, &tags); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, "rest.objectstorage."+op, "failed to decode the object tags")
	}
	return tags, nil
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

// objectStorageBackendHeader and objectStorageCreatedAtHeader carry the
// backend that served the object and its creation time (RFC 3339), which a
// GET or HEAD has no standard header for.
const (
	objectStorageBackendHeader   = "X-Object-Backend"
	objectStorageCreatedAtHeader = "X-Object-Created-At"
)

// objectStorageCreatedAt reads the creation time the server sends, as Unix
// nanoseconds; an absent or unreadable value is 0, as the other transports
// report an unknown time.
func objectStorageCreatedAt(h http.Header) int64 {
	ts, err := time.Parse(time.RFC3339Nano, h.Get(objectStorageCreatedAtHeader))
	if err != nil {
		return 0
	}
	return ts.UnixNano()
}
