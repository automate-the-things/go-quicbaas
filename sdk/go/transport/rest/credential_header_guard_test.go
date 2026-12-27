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
	stderrors "errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	registryclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/registry"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// credHeaderOptions are the ways a caller puts a credential on every request:
// the platform bearer and the WithBasicAuth headers.
var credHeaderOptions = map[string]Option{
	"WithAuthToken": WithAuthToken("tok-3140"),
	"WithBasicAuth": WithBasicAuth("alice", "s3cret-3140"),
}

// credHeaderRecorder answers like a sealed tenant barrier and counts the
// requests it gets and those that carried any credential header.
type credHeaderRecorder struct {
	hits, credHits atomic.Int32
}

func (rec *credHeaderRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.hits.Add(1)
	if r.Header.Get("Authorization") != "" ||
		r.Header.Get("X-QuicBaaS-BasicAuth-User") != "" ||
		r.Header.Get("X-QuicBaaS-BasicAuth-Pass") != "" {
		rec.credHits.Add(1)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"tenant_id":"t1","sealed":true}`)
}

// credHeaderTransports builds, for srv, a transport with its own client and
// one with a caller-supplied client, both carrying opt.
func credHeaderTransports(t *testing.T, srv *httptest.Server, opts ...Option) map[string]*Transport {
	t.Helper()
	cfg := &transport.Config{Address: srv.URL, MaxRetries: 0}
	client := &http.Client{Timeout: 5 * time.Second}
	if srv.TLS != nil {
		tlsCfg := trustServer(srv)
		cfg.TLSConfig = tlsCfg
		client.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	built, err := New(cfg, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	supplied, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, append([]Option{WithHTTPClient(client)}, opts...)...)
	if err != nil {
		t.Fatalf("New WithHTTPClient: %v", err)
	}
	t.Cleanup(func() { _ = built.Close(); _ = supplied.Close() })
	return map[string]*Transport{"built": built, "supplied": supplied}
}

func tenantStatus(tr *Transport) error {
	_, err := tr.Tenants(nil).TenantBarrierStatus(context.Background(),
		&qrdbtransport.TenantBarrierStatusRequest{TenantID: "t1"})
	return err
}

func checkRefusal(t *testing.T, err, want error) {
	t.Helper()
	if !stderrors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if got := errors.Code(err); got != errors.CodeForbidden {
		t.Errorf("code = %v, want CodeForbidden: %v", got, err)
	}
	if errors.IsRetryable(err) {
		t.Errorf("refusal is retryable: %v", err)
	}
}

func TestHasCredentialHeader(t *testing.T) {
	for _, name := range []string{"Authorization", "Proxy-Authorization", "Cookie",
		"X-QuicBaaS-BasicAuth-User", "X-QuicBaaS-BasicAuth-Pass", "x-quicbaas-basicauth-pass"} {
		h := http.Header{}
		h.Set(name, "v")
		if !transport.HasCredentialHeader(h) {
			t.Errorf("HasCredentialHeader(%s) = false, want true", name)
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	if transport.HasCredentialHeader(h) {
		t.Errorf("HasCredentialHeader(no credentials) = true, want false")
	}
}

// TestCredentialGuard_PlaintextFirstHop pins that a tenant barrier verb never
// sends WithBasicAuth or WithAuthToken credentials on an http:// first hop.
func TestCredentialGuard_PlaintextFirstHop(t *testing.T) {
	for optName, opt := range credHeaderOptions {
		t.Run(optName, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			plain := httptest.NewServer(rec)
			t.Cleanup(plain.Close)
			for trName, tr := range credHeaderTransports(t, plain, opt) {
				t.Run(trName, func(t *testing.T) {
					checkRefusal(t, tenantStatus(tr), ErrPlaintextBearer)
				})
			}
			if n := rec.hits.Load(); n != 0 {
				t.Fatalf("plaintext server received %d requests (%d with credentials), want 0", n, rec.credHits.Load())
			}
		})
	}
}

// TestCredentialGuard_Redirects pins that a credential-carrying tenant verb
// refuses an https to http redirect and a cross-host https redirect before
// the target gets anything, and still follows a same-host https redirect.
func TestCredentialGuard_Redirects(t *testing.T) {
	rows := []struct {
		name   string
		refuse bool
		origin func(t *testing.T, target *credHeaderRecorder) *httptest.Server
	}{
		{"https to http", true, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			plain := httptest.NewServer(target)
			t.Cleanup(plain.Close)
			return tenantRedirectOrigin(t, func(*httptest.Server) string { return plain.URL }, "", http.NotFoundHandler())
		}},
		{"https to another host", true, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			other := httptest.NewTLSServer(target)
			t.Cleanup(other.Close)
			return tenantRedirectOrigin(t, func(*httptest.Server) string { return other.URL }, "", http.NotFoundHandler())
		}},
		{"same-host https", false, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			return tenantRedirectOrigin(t, func(s *httptest.Server) string { return s.URL }, "-moved", target)
		}},
	}
	for optName, opt := range credHeaderOptions {
		for _, row := range rows {
			t.Run(optName+"/"+row.name, func(t *testing.T) {
				target := &credHeaderRecorder{}
				origin := row.origin(t, target)
				for trName, tr := range credHeaderTransports(t, origin, opt) {
					t.Run(trName, func(t *testing.T) {
						before, beforeCred := target.hits.Load(), target.credHits.Load()
						err := tenantStatus(tr)
						if row.refuse {
							checkRefusal(t, err, transport.ErrInsecureRedirect)
							if n := target.hits.Load() - before; n != 0 {
								t.Errorf("redirect target received %d requests (%d with credentials), want 0",
									n, target.credHits.Load()-beforeCred)
							}
							return
						}
						if err != nil {
							t.Fatalf("same-host redirect: %v", err)
						}
						if n := target.credHits.Load() - beforeCred; n != 1 {
							t.Errorf("same-host target got %d requests with credentials, want 1", n)
						}
					})
				}
			})
		}
	}
}

// TestCredentialGuard_UnmarkedUnchanged pins that a request no tenant verb
// marked still goes out with its credentials over plain http.
func TestCredentialGuard_UnmarkedRefusedByDefault(t *testing.T) {
	for optName, opt := range credHeaderOptions {
		t.Run(optName, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			plain := httptest.NewServer(rec)
			t.Cleanup(plain.Close)
			for trName, tr := range credHeaderTransports(t, plain, opt) {
				t.Run(trName, func(t *testing.T) {
					err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil)
					checkRefusal(t, err, ErrPlaintextBearer)
				})
			}
			if n := rec.hits.Load(); n != 0 {
				t.Fatalf("plaintext server received %d requests (%d with credentials), want 0", n, rec.credHits.Load())
			}
		})
	}
}

func TestCredentialGuard_UnmarkedAllowedWithFlag(t *testing.T) {
	for optName, opt := range credHeaderOptions {
		t.Run(optName, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			plain := httptest.NewServer(rec)
			t.Cleanup(plain.Close)
			for trName, tr := range credHeaderTransports(t, plain, WithInsecurePlaintextCredentials(), opt) {
				t.Run(trName, func(t *testing.T) {
					before := rec.credHits.Load()
					if err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil); err != nil {
						t.Fatalf("unmarked request: %v", err)
					}
					if n := rec.credHits.Load() - before; n != 1 {
						t.Errorf("server got %d requests with credentials, want 1", n)
					}
				})
			}
		})
	}
}

// anyPathRedirectOrigin is an https origin that redirects every request to
// target(srv)+path+suffix; a request already carrying suffix goes to next.
func anyPathRedirectOrigin(t *testing.T, target func(*httptest.Server) string, suffix string, next http.Handler) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if suffix == "" || len(r.URL.Path) < len(suffix) || r.URL.Path[len(r.URL.Path)-len(suffix):] != suffix {
			http.Redirect(w, r, target(srv)+r.URL.Path+suffix, http.StatusTemporaryRedirect)
			return
		}
		next.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// unmarkedCalls are SDK requests no tenant verb marks: a unary call and a
// registry watch stream (the deadline-free stream client).
var unmarkedCalls = map[string]func(tr *Transport) error{
	"unary": func(tr *Transport) error {
		return tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/health", nil, nil)
	},
	"stream": func(tr *Transport) error {
		s, err := tr.openRegistryWatch(context.Background(), "Watch", &registryclient.WatchRequest{Service: "svc"})
		if err != nil {
			return err
		}
		return s.Close()
	},
}

// TestCredentialGuard_UnmarkedRedirects pins #3140's ruling: the credential
// redirect policy applies to every request, not only tenant barrier verbs.
// An unmarked unary or stream request carrying credentials refuses an
// https-to-http or cross-host redirect; a same-host https redirect works.
func TestCredentialGuard_UnmarkedRedirects(t *testing.T) {
	rows := []struct {
		name   string
		refuse bool
		origin func(t *testing.T, target *credHeaderRecorder) *httptest.Server
	}{
		{"https to http", true, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			plain := httptest.NewServer(target)
			t.Cleanup(plain.Close)
			return anyPathRedirectOrigin(t, func(*httptest.Server) string { return plain.URL }, "", http.NotFoundHandler())
		}},
		{"https to another host", true, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			other := httptest.NewTLSServer(target)
			t.Cleanup(other.Close)
			return anyPathRedirectOrigin(t, func(*httptest.Server) string { return other.URL }, "", http.NotFoundHandler())
		}},
		{"same-host https", false, func(t *testing.T, target *credHeaderRecorder) *httptest.Server {
			return anyPathRedirectOrigin(t, func(s *httptest.Server) string { return s.URL }, "-moved", target)
		}},
	}
	for optName, opt := range credHeaderOptions {
		for _, row := range rows {
			for callName, call := range unmarkedCalls {
				t.Run(optName+"/"+row.name+"/"+callName, func(t *testing.T) {
					target := &credHeaderRecorder{}
					origin := row.origin(t, target)
					for trName, tr := range credHeaderTransports(t, origin, opt) {
						t.Run(trName, func(t *testing.T) {
							before, beforeCred := target.hits.Load(), target.credHits.Load()
							err := call(tr)
							if row.refuse {
								checkRefusal(t, err, transport.ErrInsecureRedirect)
								if n := target.hits.Load() - before; n != 0 {
									t.Errorf("redirect target received %d requests (%d with credentials), want 0",
										n, target.credHits.Load()-beforeCred)
								}
								return
							}
							if err != nil {
								t.Fatalf("same-host redirect: %v", err)
							}
							if n := target.credHits.Load() - beforeCred; n != 1 {
								t.Errorf("same-host target got %d requests with credentials, want 1", n)
							}
						})
					}
				})
			}
		}
	}
}

// TestCredentialGuard_NoCredentialRedirectUnchanged pins that a request with
// no credential header still follows an https-to-http or cross-host redirect.
func TestCredentialGuard_NoCredentialRedirectUnchanged(t *testing.T) {
	noCreds := Option(func(*Transport) {})
	targets := map[string]func(t *testing.T, target *credHeaderRecorder) string{
		"https to http": func(t *testing.T, target *credHeaderRecorder) string {
			plain := httptest.NewServer(target)
			t.Cleanup(plain.Close)
			return plain.URL
		},
		"https to another host": func(t *testing.T, target *credHeaderRecorder) string {
			other := httptest.NewTLSServer(target)
			t.Cleanup(other.Close)
			return other.URL
		},
	}
	for name, mk := range targets {
		for callName, call := range unmarkedCalls {
			t.Run(name+"/"+callName, func(t *testing.T) {
				target := &credHeaderRecorder{}
				to := mk(t, target)
				origin := anyPathRedirectOrigin(t, func(*httptest.Server) string { return to }, "", http.NotFoundHandler())
				// Only the built transport: its client trusts the origin's
				// certificate, and the other host shares the httptest CA.
				tr := credHeaderTransports(t, origin, noCreds)["built"]
				if err := call(tr); err != nil {
					t.Fatalf("redirect without credentials: %v", err)
				}
				if n := target.hits.Load(); n != 1 {
					t.Errorf("redirect target got %d requests, want 1", n)
				}
				if n := target.credHits.Load(); n != 0 {
					t.Errorf("redirect target got %d requests with credentials, want 0", n)
				}
			})
		}
	}
}

// TestErrInsecureRedirect_AliasOfShared pins the exported name this package
// had before the policy moved: rest.ErrInsecureRedirect is the shared error,
// so errors.Is matches a refusal under either name.
func TestErrInsecureRedirect_AliasOfShared(t *testing.T) {
	if ErrInsecureRedirect != transport.ErrInsecureRedirect {
		t.Fatal("rest.ErrInsecureRedirect is not transport.ErrInsecureRedirect")
	}
	first, _ := http.NewRequest(http.MethodGet, "https://h.example/", nil)
	first.Header.Set("Authorization", "Bearer tok")
	next, _ := http.NewRequest(http.MethodGet, "http://h.example/", nil)
	if err := transport.CredentialRedirectPolicy(nil)(next, []*http.Request{first}); !stderrors.Is(err, ErrInsecureRedirect) {
		t.Fatalf("err = %v, want rest.ErrInsecureRedirect", err)
	}
}
