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

package mcp

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// redirectRecorder serves /final with 200 and records the Authorization
// header it received; every other path redirects to target().
type redirectRecorder struct {
	target func() string
	hits   atomic.Int32
	auth   atomic.Value
}

func (rr *redirectRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/final" {
		rr.hits.Add(1)
		rr.auth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, rr.target(), http.StatusFound)
}

// sendWithHeaders sends a GET to rawURL through tr's client with the
// headers the transport attaches to every request.
func sendWithHeaders(t *testing.T, tr *Transport, rawURL string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	for k, v := range tr.dynamicHeaders(context.Background()) {
		req.Header.Set(k, v)
	}
	resp, err := tr.client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return err
}

func newRedirectTransport(t *testing.T, srv *httptest.Server, opts ...Option) *Transport {
	t.Helper()
	opts = append([]Option{WithHTTPClient(srv.Client())}, opts...)
	tr, err := New(&transport.Config{Address: srv.URL, Timeout: 5 * time.Second}, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func withHost(t *testing.T, rawURL, host string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	u.Host = host
	return u.String()
}

func TestCredentialRedirect_Refused(t *testing.T) {
	other := &redirectRecorder{target: func() string { return "/final" }}
	otherSrv := httptest.NewTLSServer(other)
	t.Cleanup(otherSrv.Close)

	cases := []struct {
		name   string
		target func(srvURL string) string
		opt    func(tr *Transport)
	}{
		{
			name: "https to http on the same host",
			target: func(srvURL string) string {
				u, _ := url.Parse(srvURL)
				u.Scheme = "http"
				u.Path = "/final"
				return u.String()
			},
		},
		{
			name: "another host",
			target: func(srvURL string) string {
				u, _ := url.Parse(srvURL)
				return withHost(t, srvURL+"/final", "localhost:"+u.Port())
			},
		},
		{
			name:   "another port",
			target: func(string) string { return otherSrv.URL + "/final" },
		},
		{
			name:   "header set only through SetHeader",
			target: func(string) string { return otherSrv.URL + "/final" },
			opt: func(tr *Transport) {
				tr.SetHeader("Proxy-Authorization", "Basic dXNlcjpwYXNz")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := &redirectRecorder{}
			srv := httptest.NewTLSServer(rr)
			t.Cleanup(srv.Close)
			rr.target = func() string { return tc.target(srv.URL) }

			var opts []Option
			if tc.opt == nil {
				opts = append(opts, WithAuthToken("tok"))
			}
			tr := newRedirectTransport(t, srv, opts...)
			if tc.opt != nil {
				tc.opt(tr)
			}

			before := other.hits.Load()
			err := sendWithHeaders(t, tr, srv.URL+"/start")
			if !stderrors.Is(err, transport.ErrInsecureRedirect) {
				t.Fatalf("err = %v, want ErrInsecureRedirect", err)
			}
			if n := rr.hits.Load(); n != 0 {
				t.Fatalf("redirect target reached %d times, want 0", n)
			}
			if n := other.hits.Load() - before; n != 0 {
				t.Fatalf("other server reached %d times, want 0", n)
			}
		})
	}
}

func TestCredentialRedirect_SameHostHTTPSAllowed(t *testing.T) {
	rr := &redirectRecorder{target: func() string { return "/final" }}
	srv := httptest.NewTLSServer(rr)
	t.Cleanup(srv.Close)
	tr := newRedirectTransport(t, srv, WithAuthToken("tok"))

	if err := sendWithHeaders(t, tr, srv.URL+"/start"); err != nil {
		t.Fatalf("same-host https redirect: %v", err)
	}
	if got, _ := rr.auth.Load().(string); got != "Bearer tok" {
		t.Fatalf("Authorization at the target = %q, want %q", got, "Bearer tok")
	}
}

func TestCredentialRedirect_NoCredentialFollowsOtherHost(t *testing.T) {
	other := &redirectRecorder{target: func() string { return "/final" }}
	otherSrv := httptest.NewTLSServer(other)
	t.Cleanup(otherSrv.Close)
	rr := &redirectRecorder{target: func() string { return otherSrv.URL + "/final" }}
	srv := httptest.NewTLSServer(rr)
	t.Cleanup(srv.Close)
	tr := newRedirectTransport(t, srv)

	if err := sendWithHeaders(t, tr, srv.URL+"/start"); err != nil {
		t.Fatalf("redirect without a credential: %v", err)
	}
	if n := other.hits.Load(); n != 1 {
		t.Fatalf("other server reached %d times, want 1", n)
	}
}

func TestCredentialRedirect_CallerCheckRedirectRunsAndClientNotMutated(t *testing.T) {
	rr := &redirectRecorder{target: func() string { return "/final" }}
	srv := httptest.NewTLSServer(rr)
	t.Cleanup(srv.Close)

	var calls atomic.Int32
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		calls.Add(1)
		return nil
	}
	tr, err := New(&transport.Config{Address: srv.URL, Timeout: 5 * time.Second},
		WithHTTPClient(client), WithAuthToken("tok"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	if tr.client == client {
		t.Fatal("New used the supplied client instead of a copy")
	}

	if err := sendWithHeaders(t, tr, srv.URL+"/start"); err != nil {
		t.Fatalf("same-host https redirect: %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("caller CheckRedirect ran %d times, want 1", n)
	}

	// The caller's own CheckRedirect is still the unwrapped one: it lets a
	// credential-carrying redirect to http through.
	first, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	first.Header.Set("Authorization", "Bearer tok")
	next, _ := http.NewRequest(http.MethodGet, "http://example.invalid/", nil)
	if err := client.CheckRedirect(next, []*http.Request{first}); err != nil {
		t.Fatalf("caller's CheckRedirect was replaced: %v", err)
	}
	if err := tr.client.CheckRedirect(next, []*http.Request{first}); !stderrors.Is(err, transport.ErrInsecureRedirect) {
		t.Fatalf("transport's CheckRedirect err = %v, want ErrInsecureRedirect", err)
	}
}

func TestCredentialRedirect_BuiltClientGuarded(t *testing.T) {
	tr, err := New(&transport.Config{Address: "https://127.0.0.1:1", Timeout: time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	if tr.client.CheckRedirect == nil {
		t.Fatal("built client has no CheckRedirect")
	}
	first, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:1/", nil)
	first.Header.Set("Cookie", "s=1")
	next, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:2/", nil)
	if err := tr.client.CheckRedirect(next, []*http.Request{first}); !stderrors.Is(err, transport.ErrInsecureRedirect) {
		t.Fatalf("err = %v, want ErrInsecureRedirect", err)
	}
}

// TestErrInsecureRedirect_AliasOfShared pins the exported name this package
// had before the policy moved: mcp.ErrInsecureRedirect is the shared error,
// so errors.Is matches a refusal under either name.
func TestErrInsecureRedirect_AliasOfShared(t *testing.T) {
	if ErrInsecureRedirect != transport.ErrInsecureRedirect {
		t.Fatal("mcp.ErrInsecureRedirect is not transport.ErrInsecureRedirect")
	}
	tr, err := New(&transport.Config{Address: "https://127.0.0.1:1", Timeout: time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	first, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1:1/", nil)
	first.Header.Set("Authorization", "Bearer tok")
	next, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil)
	if err := tr.client.CheckRedirect(next, []*http.Request{first}); !stderrors.Is(err, ErrInsecureRedirect) {
		t.Fatalf("err = %v, want mcp.ErrInsecureRedirect", err)
	}
}

func TestCredentialRedirect_StopsAfterTenWithoutCaller(t *testing.T) {
	policy := transport.CredentialRedirectPolicy(nil)
	req, _ := http.NewRequest(http.MethodGet, "https://h/", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = req
	}
	if err := policy(req, via); err == nil {
		t.Fatal("want an error after 10 redirects")
	}
	if err := policy(req, via[:1]); err != nil {
		t.Fatalf("one redirect: %v", err)
	}
}
