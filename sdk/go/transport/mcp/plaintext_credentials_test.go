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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// plaintextCredentialCases sets each credential header the guard knows,
// one per case (issue #3200).
var plaintextCredentialCases = map[string]Option{
	"Authorization":             WithAuthToken("tok-3200"),
	"Proxy-Authorization":       WithHeader("Proxy-Authorization", "Basic cHJveHk6c2VjcmV0"),
	"Cookie":                    WithHeader("Cookie", "session=s3cret-3200"),
	"X-QuicBaaS-BasicAuth-User": WithHeader("X-QuicBaaS-BasicAuth-User", "alice"),
	"X-QuicBaaS-BasicAuth-Pass": WithHeader("X-QuicBaaS-BasicAuth-Pass", "s3cret-3200"),
}

type plaintextHitCounter struct{ hits atomic.Int32 }

func (c *plaintextHitCounter) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	c.hits.Add(1)
	w.WriteHeader(http.StatusOK)
}

// plaintextTransports returns a transport with a built client and one with
// a supplied client, both pointed at srv.
func plaintextTransports(t *testing.T, srv *httptest.Server, opts ...Option) map[string]*Transport {
	t.Helper()
	cfg := func() *transport.Config {
		return &transport.Config{Address: srv.URL, Timeout: 5 * time.Second}
	}
	built, err := New(cfg(), opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	supplied, err := New(cfg(), append([]Option{WithHTTPClient(srv.Client())}, opts...)...)
	if err != nil {
		t.Fatalf("New WithHTTPClient: %v", err)
	}
	t.Cleanup(func() { _ = built.Close(); _ = supplied.Close() })
	return map[string]*Transport{"built": built, "supplied": supplied}
}

func TestPlaintextCredential_RefusedByDefault(t *testing.T) {
	for name, opt := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			counter := &plaintextHitCounter{}
			srv := httptest.NewServer(counter)
			t.Cleanup(srv.Close)
			for trName, tr := range plaintextTransports(t, srv, opt) {
				t.Run(trName, func(t *testing.T) {
					err := sendWithHeaders(t, tr, srv.URL+"/mcp")
					if !errors.Is(err, ErrPlaintextBearer) {
						t.Fatalf("err = %v, want ErrPlaintextBearer", err)
					}
					if !strings.Contains(err.Error(), "/mcp") {
						t.Errorf("refusal does not name the URL: %v", err)
					}
				})
			}
			if n := counter.hits.Load(); n != 0 {
				t.Fatalf("plaintext server received %d requests, want 0", n)
			}
		})
	}
}

func TestPlaintextCredential_AllowedWithFlag(t *testing.T) {
	for name, opt := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			counter := &plaintextHitCounter{}
			srv := httptest.NewServer(counter)
			t.Cleanup(srv.Close)
			for trName, tr := range plaintextTransports(t, srv, WithInsecurePlaintextCredentials(), opt) {
				t.Run(trName, func(t *testing.T) {
					before := counter.hits.Load()
					if err := sendWithHeaders(t, tr, srv.URL+"/mcp"); err != nil {
						t.Fatalf("request with flag: %v", err)
					}
					if n := counter.hits.Load() - before; n != 1 {
						t.Errorf("server got %d requests, want 1", n)
					}
				})
			}
		})
	}
}

func TestPlaintextCredential_HTTPSUnaffected(t *testing.T) {
	for name, opt := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			counter := &plaintextHitCounter{}
			srv := httptest.NewTLSServer(counter)
			t.Cleanup(srv.Close)
			// Only the supplied client trusts the test server's certificate.
			tr := plaintextTransports(t, srv, opt)["supplied"]
			if err := sendWithHeaders(t, tr, srv.URL+"/mcp"); err != nil {
				t.Fatalf("https request: %v", err)
			}
			if n := counter.hits.Load(); n != 1 {
				t.Errorf("server got %d requests, want 1", n)
			}
		})
	}
}

func TestPlaintextCredential_NoCredentialUnaffected(t *testing.T) {
	counter := &plaintextHitCounter{}
	srv := httptest.NewServer(counter)
	t.Cleanup(srv.Close)
	for trName, tr := range plaintextTransports(t, srv, WithHeader("X-Request-Tag", "3200")) {
		t.Run(trName, func(t *testing.T) {
			before := counter.hits.Load()
			if err := sendWithHeaders(t, tr, srv.URL+"/mcp"); err != nil {
				t.Fatalf("request without credentials: %v", err)
			}
			if n := counter.hits.Load() - before; n != 1 {
				t.Errorf("server got %d requests, want 1", n)
			}
		})
	}
}

// The flag never relaxes the PIN-hop guard: a user PIN still never crosses
// plaintext http.
func TestPlaintextCredential_FlagKeepsPinHopRefusal(t *testing.T) {
	counter := &pinCounter{next: mcpHandler(t)}
	srv := httptest.NewServer(counter)
	t.Cleanup(srv.Close)
	tr, err := New(&transport.Config{Address: srv.URL, Timeout: 5 * time.Second},
		WithInsecurePlaintextCredentials(), WithAuthToken("tok-3200"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	err = userPINCeremonyInit(tr)
	var tlsErr *PINRequiresTLSError
	if !errors.As(err, &tlsErr) {
		t.Fatalf("err = %v, want *PINRequiresTLSError", err)
	}
	if n := counter.withUserPIN.Load(); n != 0 {
		t.Fatalf("plain server received %d requests carrying the user PIN, want 0", n)
	}
}
