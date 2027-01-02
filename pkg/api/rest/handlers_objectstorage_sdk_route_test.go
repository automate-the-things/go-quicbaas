//go:build rest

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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	resttransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

const objectRouteTenant = "tenant-a"

// newObjectRouteSDKClient serves this package's /api/v1/objects route table
// over the real ObjectStorageService, as objectRouteTenant, and returns the
// SDK objectstorage client over the REST transport.
func newObjectRouteSDKClient(t *testing.T) (objectstorage.Client, service.ObjectStorageService) {
	t.Helper()
	svc := newIsolationObjectStorageREST(t)
	s := newTestObjectStorageServer(svc)

	router := chi.NewRouter()
	router.Route("/api/v1", func(api chi.Router) {
		for _, spec := range Routes() {
			if !strings.HasPrefix(spec.Pattern, "/api/v1/objects") {
				continue
			}
			api.MethodFunc(spec.Method, strings.TrimPrefix(spec.Pattern, "/api/v1"), spec.Handler(s))
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router.ServeHTTP(w, r.WithContext(tenantctx.WithTenant(r.Context(), objectRouteTenant)))
	}))
	t.Cleanup(srv.Close)

	tr, err := resttransport.New(&sdktransport.Config{Address: srv.URL})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return objectstorage.NewClient(tr), svc
}

// An object key whose path the server would route to the object policy or
// listing handlers reaches the object over the SDK, so a read never returns
// policy JSON as the object and a write never changes another object's
// policies, and the key works on REST as it does on gRPC and MCP.
func TestSDKRESTObjectKeysNeverReachOtherObjectRoutes(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a", Value: []byte("object a")})
	require.NoError(t, err)
	_, err = svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a/policy", Value: []byte("object a/policy")})
	require.NoError(t, err)

	read, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err, "GetObject docs:a/policy")
	assert.Equal(t, []byte("object a/policy"), read.Value, "the object, not docs:a's policy")
	_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a/policy", Value: []byte("replaced")})
	require.NoError(t, err, "PutObject docs:a/policy")
	got, err := svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err)
	assert.Equal(t, []byte("replaced"), got.Value, "the put reached docs:a/policy")

	// docs:a still reads as itself.
	read, err = client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
	require.NoError(t, err)
	assert.Equal(t, []byte("object a"), read.Value)

	// HEAD and DELETE route to the object itself.
	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err)
	assert.True(t, head.Exists)
	_, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a/policy", Permanent: true})
	require.NoError(t, err)
	_, err = svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a/policy"})
	require.Error(t, err, "docs:a/policy must be deleted")
	_, err = svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a"})
	require.NoError(t, err, "docs:a must be untouched")
}

// The object routes decode an escaped key path, and still answer the policy
// route for an unescaped /policy suffix; a bad escape is a 400.
func TestObjectKeyParamDecodesEscapedPaths(t *testing.T) {
	cases := []struct {
		target, action, want string
		ok                   bool
	}{
		{"/api/v1/objects/docs:a/%70olicy", "", "docs:a/policy", true},
		{"/api/v1/objects/docs:a/%70olicy/policy", "/policy", "docs:a/policy", true},
		{"/api/v1/objects/docs:a/policy", "/policy", "docs:a", true},
		{"/api/v1/objects/a%25b", "", "a%b", true},
	}
	for _, c := range cases {
		var key string
		var ok bool
		router := chi.NewRouter()
		router.Get("/api/v1/objects/*", func(w http.ResponseWriter, r *http.Request) {
			key, ok = objectKeyParam(w, r, c.action)
		})
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, c.target, nil))
		assert.Equal(t, c.ok, ok, c.target)
		assert.Equal(t, c.want, key, c.target)
	}

	router := chi.NewRouter()
	router.Get("/api/v1/objects/*", func(w http.ResponseWriter, r *http.Request) {
		_, _ = objectKeyParam(w, r, "")
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/objects/x", nil)
	req.URL.RawPath = "/api/v1/objects/%zz"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "bad escape")
}

// A key that is not valid because of an empty segment or a dot segment in its
// namespace is refused, never shortened: the path would otherwise lose the
// segment and name another object, so a put or delete of "/docs:a" would
// overwrite or delete docs:a.
func TestSDKRESTObjectKeysWithEmptyOrDotSegmentsNeverReachAnotherObject(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a", Value: []byte("object a")})
	require.NoError(t, err)

	for _, key := range []string{"/docs:a", "docs:a/", "x//docs:a", "x/../docs:a", "./docs:a"} {
		_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: key, Value: []byte("replaced")})
		require.True(t, sdkerrors.IsInvalidInput(err), "PutObject %q: got %v", key, err)
		_, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: key, Permanent: true})
		require.True(t, sdkerrors.IsInvalidInput(err), "DeleteObject %q: got %v", key, err)
		_, err = client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: key})
		require.True(t, sdkerrors.IsInvalidInput(err), "GetObject %q: got %v", key, err)
		_, err = client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: key})
		require.True(t, sdkerrors.IsInvalidInput(err), "HeadObject %q: got %v", key, err)
	}

	got, err := svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a"})
	require.NoError(t, err, "docs:a must survive")
	assert.Equal(t, []byte("object a"), got.Value)
}

// A key with a dot segment in its path is valid: the SDK over REST reads,
// replaces and deletes the object another transport stored under it, and the
// object its path would resolve to stays as it was.
func TestSDKRESTObjectKeysWithDotSegmentsReachTheirObject(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	for key, resolved := range map[string]string{
		"docs:reports/./final":     "docs:reports/final",
		"docs:reports/x/../final":  "docs:reports/final",
		"docs:reports/final/.":     "docs:reports/final",
		"docs:reports/final/x/..":  "docs:reports/final",
		"docs:reports/../a/policy": "docs:a/policy",
		"docs:.":                   "docs:final",
		"docs:..":                  "docs:final",
	} {
		t.Run(key, func(t *testing.T) {
			for k, v := range map[string]string{key: "dotted", resolved: "resolved"} {
				_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: k, Value: []byte(v)})
				require.NoError(t, err)
			}

			got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: key})
			require.NoError(t, err)
			assert.Equal(t, "dotted", string(got.Value))
			head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: key})
			require.NoError(t, err)
			assert.True(t, head.Exists)
			assert.Equal(t, int64(len("dotted")), head.Size)

			_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: key, Value: []byte("replaced")})
			require.NoError(t, err)
			stored, err := svc.GetObject(svcCtx, &service.GetObjectRequest{Key: key})
			require.NoError(t, err)
			assert.Equal(t, "replaced", string(stored.Value))

			_, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: key, Permanent: true})
			require.NoError(t, err)
			head, err = client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: key})
			require.NoError(t, err)
			assert.False(t, head.Exists)

			stored, err = svc.GetObject(svcCtx, &service.GetObjectRequest{Key: resolved})
			require.NoError(t, err, "the object the path resolves to survives")
			assert.Equal(t, "resolved", string(stored.Value))
		})
	}
}

// A tagged object's tags reach the SDK on get with metadata and on head over
// the real route; a get without metadata carries none.
func TestSDKRESTObjectGetAndHeadCarryTags(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)
	tags := map[string]string{"env": "prod", "note": "line one\nline \"two\" é", "del": "a\x7fb"}

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:tagged", Value: []byte("tagged"), Tags: tags})
	require.NoError(t, err)

	got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:tagged", IncludeMetadata: true})
	require.NoError(t, err)
	assert.Equal(t, []byte("tagged"), got.Value)
	assert.Equal(t, tags, got.Tags, "get with metadata")

	plain, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:tagged"})
	require.NoError(t, err)
	assert.Empty(t, plain.Tags, "get without metadata")

	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:tagged"})
	require.NoError(t, err)
	require.True(t, head.Exists)
	assert.Equal(t, tags, head.Tags, "head")
}

// The owner of an object read over REST is the one the service resolved: the
// request names no tenant, the caller's tenant comes from authentication, and
// get and head still report it.
func TestSDKRESTObjectReadsReportTheOwner(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()

	_, err := svc.PutObject(tenantctx.WithTenant(ctx, objectRouteTenant),
		&service.PutObjectRequest{Key: "docs:owned", Value: []byte("owned")})
	require.NoError(t, err)

	got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:owned"})
	require.NoError(t, err)
	assert.Equal(t, objectRouteTenant, got.TenantID, "get")
	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:owned"})
	require.NoError(t, err)
	assert.Equal(t, objectRouteTenant, head.TenantID, "head")
}

// Get and head over REST report the backend and creation time the service
// reports, as the gRPC and MCP transports do, so a REST caller can tell which
// store served a read and when the object was written.
func TestSDKRESTObjectReadsReportBackendAndCreation(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:origin", Value: []byte("origin")})
	require.NoError(t, err)
	wantGet, err := svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:origin"})
	require.NoError(t, err)
	wantHead, err := svc.HeadObject(svcCtx, &service.HeadObjectRequest{Key: "docs:origin"})
	require.NoError(t, err)
	require.NotEmpty(t, wantGet.Backend, "the service names the backend")
	require.NotZero(t, wantGet.CreatedAt, "the service reports the creation time")

	got, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:origin"})
	require.NoError(t, err)
	assert.Equal(t, wantGet.Backend, got.Backend, "get backend")
	assert.Equal(t, wantGet.CreatedAt, got.CreatedAt, "get creation time")

	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:origin"})
	require.NoError(t, err)
	assert.Equal(t, wantHead.Backend, head.Backend, "head backend")
	assert.Equal(t, wantHead.CreatedAt, head.CreatedAt, "head creation time")
}

// Naming another tenant on HEAD is an authorization refusal, reported as one
// over the real route, never as an internal error.
func TestSDKRESTObjectHeadOfAnotherTenantIsForbidden(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()

	_, err := svc.PutObject(tenantctx.WithTenant(ctx, "tenant-b"),
		&service.PutObjectRequest{Key: "docs:theirs", Value: []byte("theirs")})
	require.NoError(t, err)

	_, err = client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:theirs", TenantID: "tenant-b"})
	require.Error(t, err)
	assert.True(t, sdkerrors.IsForbidden(err), "HeadObject naming tenant-b: got %v", err)
}
