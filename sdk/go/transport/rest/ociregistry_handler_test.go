// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC

package rest

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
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

// A registry request that carries a credential and is redirected off its
// origin fails with the shared sentinel, and nothing reaches the target. A
// request without one gets the redirect's response back. Within the origin a
// redirect is followed, and the caller's own CheckRedirect is asked for it.
func TestOCIRegistryHandler_RedirectFollowsCredentialPolicy(t *testing.T) {
	const (
		movedPath = "/v2/team/app/blobs/sha256:moved"
		// The name is in the certificate of every httptest TLS server.
		otherHost = "example.com"
	)
	var targetHits, movedHits, asked atomic.Int32
	target := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	plain := httptest.NewServer(target)
	t.Cleanup(plain.Close)
	other := httptest.NewTLSServer(target)
	t.Cleanup(other.Close)

	reg := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == movedPath {
			movedHits.Add(1)
			_, _ = w.Write([]byte("blob"))
			return
		}
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(reg.Close)

	// The other host name resolves to the other TLS server, so a redirect
	// that was followed would be counted there.
	base, ok := reg.Client().Transport.(*http.Transport)
	require.True(t, ok)
	httpTransport := base.Clone()
	httpTransport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if host, _, err := net.SplitHostPort(addr); err == nil && host == otherHost {
			addr = other.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	t.Cleanup(httpTransport.CloseIdleConnections)
	tr, err := New(&transport.Config{Address: reg.URL, MaxRetries: 0}, WithHTTPClient(&http.Client{
		Transport: httpTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			asked.Add(1)
			return nil
		},
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	credential := http.Header{"Authorization": []string{"Bearer t1"}}
	for _, tc := range []struct {
		name    string
		to      string
		header  http.Header
		refused bool
		status  int
		moved   int32
		asked   int32
	}{
		{name: "credential to plain HTTP", to: plain.URL + "/blob", header: credential, refused: true},
		{name: "credential to another port", to: other.URL + "/blob", header: credential, refused: true},
		{name: "credential to another host", to: "https://" + otherHost + "/blob", header: credential, refused: true},
		{name: "no credential to plain HTTP", to: plain.URL + "/blob", status: http.StatusTemporaryRedirect},
		{name: "no credential to another host", to: "https://" + otherHost + "/blob", status: http.StatusTemporaryRedirect},
		{name: "credential within the origin", to: movedPath, header: credential, status: http.StatusOK, moved: 1, asked: 1},
		{name: "no credential within the origin", to: movedPath, status: http.StatusOK, moved: 1, asked: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targetHits.Store(0)
			movedHits.Store(0)
			asked.Store(0)
			out, err := tr.Request(context.Background(), images.ServiceName, images.ExchangeMethod, &images.ExchangeRequest{
				Method:   http.MethodGet,
				Path:     "/v2/team/app/blobs/sha256:abc",
				RawQuery: url.Values{"to": []string{tc.to}}.Encode(),
				Header:   tc.header,
			})
			require.Zero(t, targetHits.Load(), "the redirect target got a request")
			require.Equal(t, tc.moved, movedHits.Load())
			require.Equal(t, tc.asked, asked.Load(), "calls of the caller's CheckRedirect")
			if tc.refused {
				require.ErrorIs(t, err, transport.ErrInsecureRedirect)
				return
			}
			require.NoError(t, err)
			resp, ok := out.(*images.ExchangeResponse)
			require.True(t, ok, "%T", out)
			require.Equal(t, tc.status, resp.Status)
			if tc.status == http.StatusTemporaryRedirect {
				require.Equal(t, tc.to, resp.Header.Get("Location"))
			}
		})
	}
}

// The refusal of a redirect names the target's origin only. A registry may
// redirect a blob request to a signed URL, whose userinfo, path and query are
// secrets that must not reach a caller's log.
func TestOCIRegistryHandler_RedirectRefusalNamesOnlyTheOrigin(t *testing.T) {
	const (
		user  = "signeduser"
		path  = "signedpath"
		query = "signedvalue"
	)
	reg := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+user+":pw@example.com/"+path+"?sig="+query, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(reg.Close)
	tr, err := New(&transport.Config{Address: reg.URL, MaxRetries: 0}, WithHTTPClient(reg.Client()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	_, err = tr.Request(context.Background(), images.ServiceName, images.ExchangeMethod, &images.ExchangeRequest{
		Method: http.MethodGet,
		Path:   "/v2/team/app/blobs/sha256:abc",
		Header: http.Header{"Authorization": []string{"Bearer t1"}},
	})
	require.ErrorIs(t, err, transport.ErrInsecureRedirect)
	require.Contains(t, err.Error(), "https://example.com")
	for _, secret := range []string{user, path, query} {
		require.NotContains(t, err.Error(), secret)
	}
}

// A request that cannot be built or sent fails with an error that names
// neither its path nor its query.
func TestOCIRegistryHandler_RequestErrorNamesNoPathOrQuery(t *testing.T) {
	const (
		path  = "signedpath"
		query = "signedvalue"
	)
	srv := httptest.NewServer(http.NotFoundHandler())
	address := srv.URL
	srv.Close()
	tr, err := New(&transport.Config{Address: address, MaxRetries: 0})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	for _, tc := range []struct {
		name string
		path string
		op   string
	}{
		{name: "connection refused", path: "/v2/" + path, op: "Get"},
		{name: "URL does not parse", path: "/v2/" + path + "\x7f", op: "parse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tr.Request(context.Background(), images.ServiceName, images.ExchangeMethod, &images.ExchangeRequest{
				Method:   http.MethodGet,
				Path:     tc.path,
				RawQuery: "sig=" + query,
			})
			var urlErr *url.Error
			require.ErrorAs(t, err, &urlErr)
			require.Equal(t, tc.op, urlErr.Op)
			require.NotContains(t, err.Error(), path)
			require.NotContains(t, err.Error(), query)
		})
	}
}
