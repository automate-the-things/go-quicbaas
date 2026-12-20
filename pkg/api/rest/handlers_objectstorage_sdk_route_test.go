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

// An object key whose path the server routes to the object policy or listing
// handlers is refused by the SDK, so a read never returns policy JSON as the
// object and a write never changes another object's policies; the same key
// still reaches the object on the verbs the router sends to it.
func TestSDKRESTObjectKeysNeverReachOtherObjectRoutes(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a", Value: []byte("object a")})
	require.NoError(t, err)
	_, err = svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a/policy", Value: []byte("object a/policy")})
	require.NoError(t, err)

	_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: "docs:a/policy", Value: []byte("replaced")})
	require.True(t, sdkerrors.IsInvalidInput(err), "PutObject docs:a/policy: got %v", err)
	_, err = client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a/policy"})
	require.True(t, sdkerrors.IsInvalidInput(err), "GetObject docs:a/policy: got %v", err)
	for _, key := range []string{"by-tag", "by-tenant/" + objectRouteTenant} {
		_, err = client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: key})
		require.True(t, sdkerrors.IsInvalidInput(err), "GetObject %s: got %v", key, err)
	}

	// Neither object changed, and docs:a still reads as itself.
	got, err := svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err)
	assert.Equal(t, []byte("object a/policy"), got.Value)
	read, err := client.GetObject(ctx, &objectstorage.GetObjectRequest{Key: "docs:a"})
	require.NoError(t, err)
	assert.Equal(t, []byte("object a"), read.Value)

	// HEAD and DELETE route to the object itself.
	head, err := client.HeadObject(ctx, &objectstorage.HeadObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err)
	assert.True(t, head.Exists)
	_, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: "docs:a/policy"})
	require.NoError(t, err)
	_, err = svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a/policy"})
	require.Error(t, err, "docs:a/policy must be deleted")
	_, err = svc.GetObject(svcCtx, &service.GetObjectRequest{Key: "docs:a"})
	require.NoError(t, err, "docs:a must be untouched")
}

// A key with an empty or dot segment is refused before the URL is built: the
// path would otherwise lose the segment and name another object, so a put or
// delete of "/docs:a" would overwrite or delete docs:a.
func TestSDKRESTObjectKeysWithEmptyOrDotSegmentsNeverReachAnotherObject(t *testing.T) {
	client, svc := newObjectRouteSDKClient(t)
	ctx := context.Background()
	svcCtx := tenantctx.WithTenant(ctx, objectRouteTenant)

	_, err := svc.PutObject(svcCtx, &service.PutObjectRequest{Key: "docs:a", Value: []byte("object a")})
	require.NoError(t, err)

	for _, key := range []string{"/docs:a", "docs:a/", "x//docs:a", "x/../docs:a", "./docs:a"} {
		_, err = client.PutObject(ctx, &objectstorage.PutObjectRequest{Key: key, Value: []byte("replaced")})
		require.True(t, sdkerrors.IsInvalidInput(err), "PutObject %q: got %v", key, err)
		_, err = client.DeleteObject(ctx, &objectstorage.DeleteObjectRequest{Key: key})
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
