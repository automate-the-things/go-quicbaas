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

// Tests for the ObjectStorage REST handler. Each verb the CLI uses is driven
// through the real objectstorage SDK client over this transport against an
// httptest server that serves the /api/v1/objects routes the way the
// server's handlers do: JSON replies are the pkg/service response types, so
// a field the SDK cannot decode fails here.

package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// objectStorageSeen is one request the fake server received.
type objectStorageSeen struct {
	method, path, rawQuery, tenant, contentType, shard, backend, checksum string
	body                                                                  string
}

var osModified = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

// osCreated carries sub-second precision, which the creation-time header
// keeps and Last-Modified does not.
var osCreated = time.Date(2026, 12, 1, 9, 30, 0, 123456789, time.UTC)

// osServingBackend is the store the fake server reports as serving reads.
const osServingBackend = "replica-warm"

// osOwner is the owning tenant the fake server reports on get and head; the
// requests name another tenant, so a reply carrying the requested tenant
// instead fails.
const osOwner = "tenant-owner"

func newObjectStorageRESTClient(t *testing.T, handler http.HandlerFunc) objectstorage.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	tr := newTestTransport(t, server)
	t.Cleanup(func() { _ = tr.Close() })
	return objectstorage.NewClient(tr)
}

func writeOSJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode: %v", err)
	}
}

// fakeObjectsServer serves the object routes and records each request.
func fakeObjectsServer(t *testing.T, seen *[]objectStorageSeen) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*seen = append(*seen, objectStorageSeen{
			method: r.Method, path: r.URL.EscapedPath(), rawQuery: r.URL.RawQuery,
			tenant: r.Header.Get("X-Tenant-ID"), contentType: r.Header.Get("Content-Type"),
			shard: r.Header.Get("X-Shard-ID"), backend: r.Header.Get("X-Target-Backend"),
			checksum: r.Header.Get("X-Checksum-SHA256"), body: string(body),
		})
		summary := &service.ObjectSummary{
			Key: "docs:a", Size: 4, ContentType: "text/plain", Version: 2, Status: "active",
			Tags: map[string]string{"k": "v"}, CreatedAt: 1, ModifiedAt: 2,
		}
		switch {
		case r.Method == http.MethodPut:
			writeOSJSON(t, w, http.StatusCreated, &service.PutObjectResponse{
				Key: "docs:a/b", ObjectID: 7, Checksum: []byte{1, 2}, Size: 4, Backend: "local", Version: 3, CreatedAt: 5,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/objects/by-tenant/"):
			writeOSJSON(t, w, http.StatusOK, &service.ListByTenantResponse{
				Objects: []*service.ObjectSummary{summary}, NextCursor: "next", HasMore: true, TotalCount: 1, Timestamp: 6,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/objects/":
			writeOSJSON(t, w, http.StatusOK, &service.ListObjectsResponse{
				Objects: []*service.ObjectSummary{summary}, NextCursor: "next", HasMore: true, TotalCount: 9, Timestamp: 6,
			})
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("ETag", `"0a0b"`)
			w.Header().Set("X-Object-Version", "2")
			w.Header().Set("X-Tenant-ID", osOwner)
			w.Header().Set("Last-Modified", osModified.Format(http.TimeFormat))
			w.Header().Set("X-Object-Backend", osServingBackend)
			w.Header().Set("X-Object-Created-At", osCreated.Format(time.RFC3339Nano))
			_, _ = w.Write([]byte("data"))
		case r.Method == http.MethodHead:
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", "4")
			w.Header().Set("ETag", `"0a0b"`)
			w.Header().Set("X-Object-Version", "2")
			w.Header().Set("X-Object-Status", "active")
			w.Header().Set("X-Replica-Count", "2")
			w.Header().Set("X-Tenant-ID", osOwner)
			w.Header().Set("Last-Modified", osModified.Format(http.TimeFormat))
			w.Header().Set("X-Object-Backend", osServingBackend)
			w.Header().Set("X-Object-Created-At", osCreated.Format(time.RFC3339Nano))
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete:
			writeOSJSON(t, w, http.StatusOK, &service.DeleteObjectResponse{Key: "docs:a/b", Success: true, Size: 4, Timestamp: 8})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

func TestObjectStorageRESTRoutes(t *testing.T) {
	ctx := context.Background()
	var seen []objectStorageSeen
	client := newObjectStorageRESTClient(t, fakeObjectsServer(t, &seen))
	last := func() objectStorageSeen { return seen[len(seen)-1] }
	check := func(verb string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", verb, got, want)
		}
	}

	put, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{
		Key: "docs:a/b", Value: []byte("data"), ContentType: "text/plain", TenantID: "acme",
		ShardID: 4, Tags: map[string]string{"k": "v"}, TargetBackend: "local", Checksum: []byte{0x0a},
	})
	if err != nil {
		t.Fatalf("PutObject: %v", err)
	}
	check("PutObject request", last(), objectStorageSeen{
		method: http.MethodPut, path: "/api/v1/objects/docs:a/b", rawQuery: "tags=%7B%22k%22%3A%22v%22%7D",
		tenant: "acme", contentType: "text/plain", shard: "4", backend: "local", checksum: "0a", body: "data",
	})
	check("PutObject reply", put, &objectstorage.PutObjectResponse{
		Key: "docs:a/b", ObjectID: 7, Checksum: []byte{1, 2}, Size: 4, Backend: "local", Version: 3, CreatedAt: 5,
	})

	if _, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:c", Value: []byte("x")}); err != nil {
		t.Fatalf("PutObject without a content type: %v", err)
	}
	check("PutObject default content type", last().contentType, "application/octet-stream")

	get, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a/b", TenantID: "acme", IncludeMetadata: true})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	check("GetObject request", last(), objectStorageSeen{
		method: http.MethodGet, path: "/api/v1/objects/docs:a/b", rawQuery: "metadata=true",
		tenant: "acme", contentType: "application/json",
	})
	check("GetObject reply", get, &objectstorage.GetObjectResponse{
		Key: "docs:a/b", Value: []byte("data"), ContentType: "text/plain", Size: 4, Checksum: []byte{0x0a, 0x0b},
		Version: 2, TenantID: osOwner, ModifiedAt: osModified.UnixNano(),
		CreatedAt: osCreated.UnixNano(), Backend: osServingBackend,
	})

	del, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a/b", TenantID: "acme", Permanent: true})
	if err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	check("DeleteObject request", last(), objectStorageSeen{
		method: http.MethodDelete, path: "/api/v1/objects/docs:a/b", tenant: "acme", contentType: "application/json",
	})
	check("DeleteObject reply", del, &objectstorage.DeleteObjectResponse{Key: "docs:a/b", Success: true, Size: 4, Timestamp: 8})

	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a/b", TenantID: "acme"})
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	check("HeadObject request", last(), objectStorageSeen{
		method: http.MethodHead, path: "/api/v1/objects/docs:a/b", tenant: "acme", contentType: "application/json",
	})
	check("HeadObject reply", head, &objectstorage.HeadObjectResponse{
		Key: "docs:a/b", Exists: true, ContentType: "text/plain", Size: 4, Checksum: []byte{0x0a, 0x0b},
		Version: 2, TenantID: osOwner, Status: "active", ModifiedAt: osModified.UnixNano(), ReplicaCount: 2,
		CreatedAt: osCreated.UnixNano(), Backend: osServingBackend,
	})

	wantSummary := []*objectstorage.ObjectSummary{{
		Key: "docs:a", Size: 4, ContentType: "text/plain", Version: 2, Status: "active",
		Tags: map[string]string{"k": "v"}, CreatedAt: 1, ModifiedAt: 2,
	}}
	list, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{
		Prefix: "docs:", TenantID: "acme", Limit: 10, Cursor: "c1", IncludeTags: true,
	})
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	check("ListObjects request", last(), objectStorageSeen{
		method: http.MethodGet, path: "/api/v1/objects/", rawQuery: "cursor=c1&include_tags=true&limit=10&prefix=docs%3A",
		tenant: "acme", contentType: "application/json",
	})
	check("ListObjects reply", list, &objectstorage.ListObjectsResponse{
		Objects: wantSummary, NextCursor: "next", HasMore: true, TotalCount: 9, Timestamp: 6,
	})

	byTenant, err := client.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: "acme", Limit: 5})
	if err != nil {
		t.Fatalf("ListByTenant: %v", err)
	}
	check("ListByTenant request", last(), objectStorageSeen{
		method: http.MethodGet, path: "/api/v1/objects/by-tenant/acme", rawQuery: "limit=5", contentType: "application/json",
	})
	check("ListByTenant reply", byTenant, &objectstorage.ListByTenantResponse{
		Objects: wantSummary, NextCursor: "next", HasMore: true, TotalCount: 1, Timestamp: 6,
	})
}

// The server answers HEAD of a missing object, or of another tenant's, with
// 404: the caller reads Exists false, as on the other transports.
func TestObjectStorageRESTHeadMissing(t *testing.T) {
	client := newObjectStorageRESTClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	head, err := client.HeadObject(context.Background(), &objectstorage.HeadObjectRequest{Key: "docs:a", TenantID: "other"})
	if err != nil {
		t.Fatalf("HeadObject: %v", err)
	}
	if head.Exists || head.Key != "docs:a" {
		t.Fatalf("got %+v, want a missing object", head)
	}
}

// Another tenant's object is not found, and naming another tenant is refused:
// every verb returns the typed SDK error.
func TestObjectStorageRESTServerErrors(t *testing.T) {
	ctx := context.Background()
	verbs := map[string]func(objectstorage.Client) error{
		"PutObject": func(c objectstorage.Client) error {
			_, err := c.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x")})
			return err
		},
		"GetObject": func(c objectstorage.Client) error {
			_, err := c.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
			return err
		},
		"DeleteObject": func(c objectstorage.Client) error {
			_, err := c.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true})
			return err
		},
		"ListObjects": func(c objectstorage.Client) error {
			_, err := c.ListObjects(ctx, &objectstorage.ListObjectsRequest{Prefix: "docs:"})
			return err
		},
		"ListByTenant": func(c objectstorage.Client) error {
			_, err := c.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: "other"})
			return err
		},
	}
	failures := []struct {
		name   string
		status int
		code   string
		check  func(error) bool
	}{
		{"NotFound", http.StatusNotFound, "not_found", sdkerrors.IsNotFound},
		{"Forbidden", http.StatusForbidden, "forbidden", sdkerrors.IsForbidden},
	}
	for _, failure := range failures {
		client := newObjectStorageRESTClient(t, func(w http.ResponseWriter, _ *http.Request) {
			writeOSJSON(t, w, failure.status, map[string]string{"error": "refused", "code": failure.code})
		})
		for verb, call := range verbs {
			t.Run(verb+"/"+failure.name, func(t *testing.T) {
				err := call(client)
				if err == nil {
					t.Fatal("expected an error")
				}
				if !failure.check(err) {
					t.Errorf("got %v, want a typed %s error", err, failure.name)
				}
			})
		}
	}

	t.Run("HeadObject/Forbidden", func(t *testing.T) {
		client := newObjectStorageRESTClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		})
		if _, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a"}); !sdkerrors.IsForbidden(err) {
			t.Errorf("got %v, want a forbidden error", err)
		}
	})
}

// A verb the REST API does not serve is refused as unimplemented, and a
// per-object policy the REST upload cannot carry is refused, not dropped.
func TestObjectStorageRESTRefusals(t *testing.T) {
	var seen []objectStorageSeen
	client := newObjectStorageRESTClient(t, fakeObjectsServer(t, &seen))
	ctx := context.Background()

	_, err := client.CopyObject(ctx, &objectstorage.CopyObjectRequest{SourceKey: "docs:a", DestinationKey: "docs:b"})
	if !sdkerrors.IsUnimplemented(err) {
		t.Errorf("CopyObject: got %v, want an unimplemented error", err)
	}
	_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{
		Key: "docs:a", Value: []byte("x"), RetentionPolicy: &objectstorage.RetentionPolicy{},
	})
	if !sdkerrors.IsUnimplemented(err) {
		t.Errorf("PutObject with a policy: got %v, want an unimplemented error", err)
	}
	if len(seen) != 0 {
		t.Errorf("refused requests reached the server: %+v", seen)
	}
}

func TestObjectStorageRESTWrongRequestType(t *testing.T) {
	tr := &Transport{}
	for method, handler := range objectStorageRequestHandlers {
		if _, err := handler(tr, context.Background(), struct{}{}); !sdkerrors.IsInvalidInput(err) {
			t.Errorf("%s: got %v, want an invalid-input error", method, err)
		}
	}
}

func TestIsObjectStorageServiceREST(t *testing.T) {
	if !isObjectStorageService("quicbaas.ObjectStorage") {
		t.Error("quicbaas.ObjectStorage: want true")
	}
	if isObjectStorageService("quicbaas.ObjectStorageAdmin") {
		t.Error("quicbaas.ObjectStorageAdmin: want false")
	}
}

// A key whose route the server dispatches to another handler still reaches
// the object: on GET and PUT a key ending in /policy would reach the object
// policy routes, and on GET by-tag and by-tenant/<tenant> would reach the
// listings, so the colliding segment goes with its first byte escaped. The
// same keys on verbs the server routes to the object, and keys that only
// resemble a route, go as they are.
func TestObjectStorageRESTKeysThatNameOtherRoutesReachTheObject(t *testing.T) {
	var seen []objectStorageSeen
	client := newObjectStorageRESTClient(t, fakeObjectsServer(t, &seen))
	ctx := context.Background()
	last := func() string { return seen[len(seen)-1].path }

	for key, wantPath := range map[string]string{
		"docs:a/policy": "/api/v1/objects/docs:a/%70olicy",
		"a/b/policy":    "/api/v1/objects/a/b/%70olicy",
	} {
		if _, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: key, Value: []byte("x")}); err != nil {
			t.Errorf("PutObject %q: %v", key, err)
		} else if got := last(); got != wantPath {
			t.Errorf("PutObject %q: server saw %s, want %s", key, got, wantPath)
		}
		if _, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: key}); err != nil {
			t.Errorf("GetObject %q: %v", key, err)
		} else if got := last(); got != wantPath {
			t.Errorf("GetObject %q: server saw %s, want %s", key, got, wantPath)
		}
	}
	for key, wantPath := range map[string]string{
		"by-tag":             "/api/v1/objects/%62y-tag",
		"by-tenant/tenant-b": "/api/v1/objects/%62y-tenant/tenant-b",
	} {
		if _, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: key}); err != nil {
			t.Errorf("GetObject %q: %v", key, err)
		} else if got := last(); got != wantPath {
			t.Errorf("GetObject %q: server saw %s, want %s", key, got, wantPath)
		}
	}

	sent := []struct{ method, key string }{
		{http.MethodDelete, "docs:a/policy"},
		{http.MethodHead, "docs:a/policy"},
		{http.MethodPut, "by-tag"},
		{http.MethodPut, "by-tenant/tenant-b"},
		{http.MethodGet, "policy"},
		{http.MethodGet, "docs:a/policy-v2"},
		{http.MethodGet, "by-tenant/tenant-b/x"},
	}
	for _, s := range sent {
		if objectStorageKeyCollides(s.method, splitPathSegments(s.key)) {
			t.Errorf("%s %q: escaped, want it sent to the object route as it is", s.method, s.key)
		}
	}
	before := len(seen)
	if _, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a/policy", Permanent: true}); err != nil {
		t.Errorf("DeleteObject docs:a/policy: %v", err)
	}
	if len(seen) != before+1 || last() != "/api/v1/objects/docs:a/policy" {
		t.Errorf("DeleteObject docs:a/policy: server saw %+v", seen[before:])
	}
}

// An object read takes the body, and HEAD reports the object, only from a
// success: with a client that hands a redirect back instead of following it,
// the redirect's own body is not the object.
func TestObjectStorageRESTRefusesARedirectAsTheObject(t *testing.T) {
	for _, code := range []int{http.StatusFound, http.StatusNotModified, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "/elsewhere")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				if code != http.StatusNotModified && r.Method != http.MethodHead {
					_, _ = w.Write([]byte(`{"key":"docs:a","success":true}`))
				}
			}))
			t.Cleanup(server.Close)
			tr := newTestTransport(t, server)
			t.Cleanup(func() { _ = tr.Close() })
			tr.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			client := objectstorage.NewClient(tr)
			ctx := context.Background()

			if got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"}); err == nil {
				t.Errorf("GetObject returned %q as the object", got.Value)
			}
			if head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a"}); err == nil {
				t.Errorf("HeadObject returned Exists %v", head.Exists)
			}
			if _, err := client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a", Value: []byte("x")}); err == nil {
				t.Error("PutObject reported success")
			}
			if _, err := client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a", Permanent: true}); err == nil {
				t.Error("DeleteObject reported success")
			}
			if _, err := client.ListObjects(ctx, &objectstorage.ListObjectsRequest{}); err == nil {
				t.Error("ListObjects reported success")
			}
			if _, err := client.ListByTenant(ctx, &objectstorage.ListByTenantRequest{TenantID: "acme"}); err == nil {
				t.Error("ListByTenant reported success")
			}
		})
	}
}
