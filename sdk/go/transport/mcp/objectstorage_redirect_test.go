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

package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpserver "github.com/mark3labs/mcp-go/server"

	osclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// objectPutTools are the object tools the redirect tests serve.
var objectPutTools = []string{"quicbaas_object_put"}

// redirectObjectPut serves MCP from next, but answers a call of the object
// put tool with a redirect (code) to location(r), unless location returns
// "" for r.
func redirectObjectPut(next http.Handler, code int, puts *atomic.Int32, location func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("quicbaas_object_put")) {
			puts.Add(1)
			if loc := location(r); loc != "" {
				http.Redirect(w, r, loc, code)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// noResponseRequest is a RoundTripper that leaves Response.Request unset, as
// a caller's own may, so a redirected hop does not name the one before it.
type noResponseRequest struct{ base http.RoundTripper }

func (n noResponseRequest) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := n.base.RoundTrip(req)
	if resp != nil {
		resp.Request = nil
	}
	return resp, err
}

func newObjectRedirectTransport(t *testing.T, srv *httptest.Server, bare bool) *Transport {
	t.Helper()
	client := srv.Client()
	if bare {
		client.Transport = noResponseRequest{client.Transport}
	}
	tr, err := New(&transport.Config{
		Address: srv.URL, Timeout: 5 * time.Second,
		MaxRetries: 3, RetryBackoff: time.Millisecond, MaxRetryBackoff: time.Millisecond,
	}, WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

// An object put redirected with 307 or 308 to another https origin (another
// port, or another host name) is refused with Forbidden before anything
// reaches it, though the call carries no credential header, and it is not
// retried.
func TestObjectHop_RedirectToAnotherOriginRefused(t *testing.T) {
	foreign := &pinCounter{}
	foreignSrv := httptest.NewTLSServer(foreign)
	t.Cleanup(foreignSrv.Close)

	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, target := range []string{"other-port", "other-host", "other-port-no-response-request"} {
			t.Run(http.StatusText(code)+"/"+target, func(t *testing.T) {
				srv, _ := newMultiToolServer(t, objectPutTools, nil)
				var puts atomic.Int32
				var tlsSrv *httptest.Server
				tlsSrv = httptest.NewTLSServer(redirectObjectPut(mcpserver.NewStreamableHTTPServer(srv), code, &puts,
					func(r *http.Request) string {
						if target != "other-host" {
							return foreignSrv.URL + r.URL.Path
						}
						u, _ := url.Parse(tlsSrv.URL)
						return "https://localhost:" + u.Port() + r.URL.Path
					}))
				t.Cleanup(tlsSrv.Close)
				tr := newObjectRedirectTransport(t, tlsSrv, target == "other-port-no-response-request")

				_, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "PutObject",
					&osclient.PutObjectRequest{Key: "ns:a", TenantID: "acme", Value: []byte("object data")})
				if err == nil {
					t.Fatal("redirected object put succeeded, want a refusal")
				}
				if !sdkerrors.IsForbidden(err) || !strings.Contains(err.Error(), "stays on its origin") {
					t.Fatalf("err = %v, want the Forbidden object origin refusal", err)
				}
				if n := puts.Load(); n != 1 {
					t.Fatalf("origin received %d puts, want 1: a refused redirect is not retried", n)
				}
			})
		}
	}
	if n := foreign.all.Load(); n != 0 {
		t.Fatalf("foreign server received %d requests, want 0", n)
	}
}

// A redirect that stays on the origin is followed, and the redirected put
// carries the whole object body.
func TestObjectHop_SameOriginRedirectFollowed(t *testing.T) {
	var mu sync.Mutex
	var gotValue interface{}
	srv, _ := newMultiToolServer(t, objectPutTools, func(_ *testing.T, _ string, args map[string]interface{}) map[string]interface{} {
		mu.Lock()
		gotValue = args["value"]
		mu.Unlock()
		return map[string]interface{}{"key": "ns:a", "size": 21}
	})
	var puts atomic.Int32
	tlsSrv := httptest.NewTLSServer(redirectObjectPut(mcpserver.NewStreamableHTTPServer(srv), http.StatusTemporaryRedirect, &puts,
		func(r *http.Request) string {
			if r.URL.Query().Get("hop") != "" {
				return ""
			}
			return r.URL.Path + "?hop=1"
		}))
	t.Cleanup(tlsSrv.Close)
	tr := newObjectRedirectTransport(t, tlsSrv, true)

	const body = "the whole object body"
	if _, err := tr.Request(context.Background(), "quicbaas.ObjectStorage", "PutObject",
		&osclient.PutObjectRequest{Key: "ns:a", TenantID: "acme", Value: []byte(body)}); err != nil {
		t.Fatalf("same-origin redirected put: %v", err)
	}
	if n := puts.Load(); n != 2 {
		t.Fatalf("origin received %d put hops, want 2 (the redirect and the followed hop)", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := base64.StdEncoding.EncodeToString([]byte(body)); gotValue != want {
		t.Fatalf("put value = %#v, want %q", gotValue, want)
	}
}
