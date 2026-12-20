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
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// taggedObjectService returns tags on every get and head, whether or not the
// request asked for metadata, so the handler alone decides what it sends.
func taggedObjectService() *mockObjectStorageService {
	tags := map[string]string{"env": "prod"}
	return &mockObjectStorageService{
		getObjectFunc: func(_ context.Context, req *service.GetObjectRequest) (*service.GetObjectResponse, error) {
			return &service.GetObjectResponse{Key: req.Key, Value: []byte("data"), Size: 4, Version: 1, Tags: tags}, nil
		},
		headObjectFunc: func(_ context.Context, req *service.HeadObjectRequest) (*service.HeadObjectResponse, error) {
			return &service.HeadObjectResponse{Key: req.Key, Exists: true, Size: 4, Version: 1, Tags: tags}, nil
		},
	}
}

func serveObjectRoute(s *Server, method, target string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Get("/api/v1/objects/*", s.HandleGetObject)
	r.Head("/api/v1/objects/*", s.HandleHeadObject)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

// A GET carries the object's tags only when it asks for metadata.
func TestHandleGetObject_TagsHeaderOnlyWithMetadata(t *testing.T) {
	s := newTestObjectStorageServer(taggedObjectService())

	plain := serveObjectRoute(s, http.MethodGet, "/api/v1/objects/docs:a")
	require.Equal(t, http.StatusOK, plain.Code)
	assert.Empty(t, plain.Header().Get(objectTagsHeader), "get without metadata")

	withMeta := serveObjectRoute(s, http.MethodGet, "/api/v1/objects/docs:a?metadata=true")
	require.Equal(t, http.StatusOK, withMeta.Code)
	assert.NotEmpty(t, withMeta.Header().Get(objectTagsHeader), "get with metadata")

	head := serveObjectRoute(s, http.MethodHead, "/api/v1/objects/docs:a")
	require.Equal(t, http.StatusOK, head.Code)
	assert.NotEmpty(t, head.Header().Get(objectTagsHeader), "head")
}

// When the tags cannot be encoded, GET and HEAD both answer with the
// package's internal-error response, and neither sends the object's headers
// first: no object Content-Length or version describes an error body.
func TestHandleObjectReads_TagEncodingFailureIsAnInternalError(t *testing.T) {
	orig := marshalObjectTags
	marshalObjectTags = func(any) ([]byte, error) { return nil, errors.New("encode failed") }
	t.Cleanup(func() { marshalObjectTags = orig })

	s := newTestObjectStorageServer(taggedObjectService())
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/api/v1/objects/docs:a?metadata=true"},
		{http.MethodHead, "/api/v1/objects/docs:a"},
	} {
		w := serveObjectRoute(s, tc.method, tc.target)
		assert.Equal(t, http.StatusInternalServerError, w.Code, tc.method)
		assert.Contains(t, w.Header().Get("Content-Type"), "application/json", tc.method)
		assert.Empty(t, w.Header().Get("X-Object-Version"), tc.method)
		assert.Empty(t, w.Header().Get(objectTagsHeader), tc.method)
	}
}
