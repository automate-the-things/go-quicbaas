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
		if !hasCredentialHeader(h) {
			t.Errorf("hasCredentialHeader(%s) = false, want true", name)
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json")
	if hasCredentialHeader(h) {
		t.Errorf("hasCredentialHeader(no credentials) = true, want false")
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
							checkRefusal(t, err, ErrInsecureRedirect)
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
