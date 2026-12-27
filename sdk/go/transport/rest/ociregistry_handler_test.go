// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func TestOCIRegistryHandler_SendsV2RequestUnderBasePath(t *testing.T) {
	var (
		mu     sync.Mutex
		method string
		path   string
		query  string
		header http.Header
		body   []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		method, path, query, header, body = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b
		mu.Unlock()
		w.Header().Set("Location", "/v2/team/app/blobs/uploads/u1")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("accepted"))
	}))
	t.Cleanup(srv.Close)

	tr, err := New(&transport.Config{Address: srv.URL + "/prefix", MaxRetries: 0})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	out, err := tr.Request(context.Background(), images.ServiceName, images.ExchangeMethod, &images.ExchangeRequest{
		Method:   http.MethodPost,
		Path:     "/v2/team/app/blobs/uploads/",
		RawQuery: "mount=sha256:abc&from=other/app",
		Header:   http.Header{"Content-Type": []string{"application/octet-stream"}, "X-Multi": []string{"a", "b"}},
		Body:     []byte("layer"),
	})
	require.NoError(t, err)

	mu.Lock()
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/prefix/v2/team/app/blobs/uploads/", path)
	require.Equal(t, "mount=sha256:abc&from=other/app", query)
	require.Equal(t, "application/octet-stream", header.Get("Content-Type"))
	require.Equal(t, []string{"a", "b"}, header.Values("X-Multi"))
	require.Equal(t, []byte("layer"), body)
	mu.Unlock()

	resp, ok := out.(*images.ExchangeResponse)
	require.True(t, ok, "%T", out)
	require.Equal(t, http.StatusAccepted, resp.Status)
	require.Equal(t, "/v2/team/app/blobs/uploads/u1", resp.Header.Get("Location"))
	require.Equal(t, []byte("accepted"), resp.Body)
}

func TestOCIRegistryHandler_BoundsResponseBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.Copy(w, strings.NewReader(strings.Repeat("x", images.ExchangeMaxBody+1)))
	}))
	t.Cleanup(srv.Close)

	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	_, err = tr.Request(context.Background(), images.ServiceName, images.ExchangeMethod, &images.ExchangeRequest{
		Method: http.MethodGet,
		Path:   "/v2/team/app/blobs/sha256:abc",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds")
}
