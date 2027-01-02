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
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// An object request to an https server that redirects it to plaintext http
// is refused before the redirected hop is sent, though the request carries
// no credential: the object data and tenant would otherwise cross the
// network in the clear.
func TestObjectStorageRedirectToPlaintextIsRefused(t *testing.T) {
	plain := &credHeaderRecorder{}
	plainSrv := httptest.NewServer(plain)
	t.Cleanup(plainSrv.Close)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(tlsSrv.Close)

	for trName, tr := range credHeaderTransports(t, tlsSrv) {
		client := objectstorage.NewClient(tr)
		t.Run(trName+"/put", func(t *testing.T) {
			_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
				Key: "docs:secret", Value: []byte("object data"), TenantID: "acme",
			})
			checkObjectPlaintextRefusal(t, err)
		})
		t.Run(trName+"/get", func(t *testing.T) {
			_, err := client.GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "docs:secret"})
			checkObjectPlaintextRefusal(t, err)
		})
	}
	if n := plain.hits.Load(); n != 0 {
		t.Fatalf("plaintext server received %d object requests, want 0", n)
	}
}

// An object put that an https server redirects, with 307 or 308, to another
// https origin is refused before the redirected hop is sent, though the
// request carries no credential header (a client that authenticates with
// mutual TLS only sends none): the object body and X-Tenant-ID would
// otherwise reach a host the caller never named. The refusal is Forbidden
// and is not retried.
func TestObjectStorageRedirectToAnotherOriginIsRefused(t *testing.T) {
	var otherHits atomic.Int32
	otherSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(otherSrv.Close)

	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		var originHits, landed atomic.Int32
		var location string
		originSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/landed" {
				landed.Add(1)
				_, _ = w.Write([]byte(`{}`))
				return
			}
			originHits.Add(1)
			http.Redirect(w, r, location, code)
		}))
		t.Cleanup(originSrv.Close)
		origin, err := url.Parse(originSrv.URL)
		if err != nil {
			t.Fatal(err)
		}
		targets := map[string]string{
			// The same host name, 127.0.0.1, on another port: another server.
			"other-port": otherSrv.URL + "/landed",
			// Another host name on the origin's own port.
			"other-host": "https://localhost:" + origin.Port() + "/landed",
		}
		for targetName, target := range targets {
			for trName, tr := range objectOriginTransports(t, originSrv, otherSrv) {
				t.Run(http.StatusText(code)+"/"+targetName+"/"+trName, func(t *testing.T) {
					location = target
					originHits.Store(0)
					client := objectstorage.NewClient(tr)
					_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
						Key: "docs:secret", Value: []byte("object data"), TenantID: "acme",
					})
					if err == nil {
						t.Fatal("redirected object put succeeded, want a refusal")
					}
					if !sdkerrors.IsForbidden(err) || !strings.Contains(err.Error(), "stays on its origin") {
						t.Fatalf("err = %v, want the object origin refusal", err)
					}
					if n := originHits.Load(); n != 1 {
						t.Fatalf("origin received %d puts, want 1: a refused redirect is not retried", n)
					}
				})
			}
		}
		if n := landed.Load(); n != 0 {
			t.Fatalf("redirect target on the origin's port received %d requests, want 0", n)
		}
	}
	if n := otherHits.Load(); n != 0 {
		t.Fatalf("other https server received %d object requests, want 0", n)
	}
}

// A redirect that stays on the origin (scheme, host and port) is followed,
// and the redirected put carries the whole body.
func TestObjectStorageSameOriginRedirectIsFollowed(t *testing.T) {
	var landed atomic.Int32
	var body atomic.Value
	originSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landed" {
			landed.Add(1)
			b, _ := io.ReadAll(r.Body)
			body.Store(string(b))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.Redirect(w, r, "/landed", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(originSrv.Close)

	for trName, tr := range objectOriginTransports(t, originSrv) {
		t.Run(trName, func(t *testing.T) {
			landed.Store(0)
			body.Store("")
			client := objectstorage.NewClient(tr)
			_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
				Key: "docs:report", Value: []byte("the whole object body"), TenantID: "acme",
			})
			if err != nil {
				t.Fatalf("same-origin redirected put: %v", err)
			}
			if n := landed.Load(); n != 1 {
				t.Fatalf("redirect target received %d puts, want 1", n)
			}
			if got := body.Load().(string); got != "the whole object body" {
				t.Fatalf("redirected put body = %q, want the whole object body", got)
			}
		})
	}
}

// methodRedirect answers every request with a redirect (code) to /landed on
// its own origin, and records the hops that reach /landed.
type methodRedirect struct {
	code         int
	hits, landed atomic.Int32
	method, body atomic.Value
}

func (m *methodRedirect) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/landed" {
		m.hits.Add(1)
		http.Redirect(w, r, "/landed", m.code)
		return
	}
	m.landed.Add(1)
	b, _ := io.ReadAll(r.Body)
	m.method.Store(r.Method)
	m.body.Store(string(b))
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{}`))
}

// objectWrites are an object put and a delete, by HTTP method.
var objectWrites = map[string]func(objectstorage.Client) error{
	http.MethodPut: func(c objectstorage.Client) error {
		_, err := c.PutObject(context.Background(), &objectstorage.PutObjectRequest{
			Key: "docs:report", Value: []byte("the whole object body"), TenantID: "acme",
		})
		return err
	},
	http.MethodDelete: func(c objectstorage.Client) error {
		_, err := c.DeleteObject(context.Background(), &objectstorage.DeleteObjectRequest{
			Key: "docs:report", TenantID: "acme", Permanent: true,
		})
		return err
	},
}

// net/http follows a 301, 302 or 303 answer to a put or a delete with a GET.
// Its answer would pass for the write's, so the hop is refused, on the
// origin too, before it is sent, and the write is not retried.
func TestObjectStorageRedirectThatChangesMethodIsRefused(t *testing.T) {
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther} {
		h := &methodRedirect{code: code}
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		for trName, tr := range objectOriginTransports(t, srv) {
			for method, write := range objectWrites {
				t.Run(http.StatusText(code)+"/"+method+"/"+trName, func(t *testing.T) {
					h.hits.Store(0)
					h.landed.Store(0)
					err := write(objectstorage.NewClient(tr))
					if n := h.landed.Load(); n != 0 {
						t.Errorf("redirect target received %d requests, want 0", n)
					}
					if err == nil {
						t.Fatal("the write answered with a redirect to a GET succeeded, want a refusal")
					}
					if !sdkerrors.IsForbidden(err) || !strings.Contains(err.Error(), "turns an object "+method+" into a GET") {
						t.Fatalf("err = %v, want the refusal naming %s and GET", err, method)
					}
					if n := h.hits.Load(); n != 1 {
						t.Errorf("origin received %d writes, want 1", n)
					}
				})
			}
		}
	}
}

// A 307 or 308 on the origin keeps the method and the body of a write.
func TestObjectStorageRedirectThatKeepsMethodIsFollowed(t *testing.T) {
	bodies := map[string]string{http.MethodPut: "the whole object body", http.MethodDelete: ""}
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		h := &methodRedirect{code: code}
		srv := httptest.NewTLSServer(h)
		t.Cleanup(srv.Close)
		for trName, tr := range objectOriginTransports(t, srv) {
			for method, write := range objectWrites {
				t.Run(http.StatusText(code)+"/"+method+"/"+trName, func(t *testing.T) {
					h.landed.Store(0)
					if err := write(objectstorage.NewClient(tr)); err != nil {
						t.Fatalf("redirected write: %v", err)
					}
					if n := h.landed.Load(); n != 1 {
						t.Fatalf("redirect target received %d requests, want 1", n)
					}
					if got := h.method.Load(); got != method {
						t.Errorf("redirected method = %v, want %s", got, method)
					}
					if got := h.body.Load(); got != bodies[method] {
						t.Errorf("redirected body = %q, want %q", got, bodies[method])
					}
				})
			}
		}
	}
}

// An object read stays a GET over a 302 and follows it.
func TestObjectStorageReadFollowsFound(t *testing.T) {
	h := &methodRedirect{code: http.StatusFound}
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	for trName, tr := range objectOriginTransports(t, srv) {
		t.Run(trName, func(t *testing.T) {
			h.landed.Store(0)
			_, err := objectstorage.NewClient(tr).GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "docs:report", TenantID: "acme"})
			if err != nil {
				t.Fatalf("redirected get: %v", err)
			}
			if n := h.landed.Load(); n != 1 {
				t.Fatalf("redirect target received %d requests, want 1", n)
			}
			if got := h.method.Load(); got != http.MethodGet {
				t.Errorf("redirected method = %v, want GET", got)
			}
		})
	}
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

// objectOriginTransports returns a REST transport rest.New builds and two
// it is supplied with WithHTTPClient (one over noResponseRequest), all for
// origin, trusting the
// certificates of origin and of trusted, with no credential header and
// MaxRetries 3, so a retried refusal would show as more than one hit.
func objectOriginTransports(t *testing.T, origin *httptest.Server, trusted ...*httptest.Server) map[string]*Transport {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(origin.Certificate())
	for _, srv := range trusted {
		pool.AddCert(srv.Certificate())
	}
	tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	built, err := New(&transport.Config{Address: origin.URL, TLSConfig: tlsCfg, MaxRetries: 3, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	supplied, err := New(&transport.Config{Address: origin.URL, MaxRetries: 3, RetryBackoff: time.Millisecond}, WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New WithHTTPClient: %v", err)
	}
	bareClient := &http.Client{Timeout: 5 * time.Second, Transport: noResponseRequest{&http.Transport{TLSClientConfig: tlsCfg}}}
	bare, err := New(&transport.Config{Address: origin.URL, MaxRetries: 3, RetryBackoff: time.Millisecond}, WithHTTPClient(bareClient))
	if err != nil {
		t.Fatalf("New WithHTTPClient: %v", err)
	}
	t.Cleanup(func() { _ = built.Close(); _ = supplied.Close(); _ = bare.Close() })
	return map[string]*Transport{"built": built, "supplied": supplied, "supplied-no-response-request": bare}
}

func checkObjectPlaintextRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("redirected object request succeeded, want a refusal")
	}
	if !sdkerrors.IsForbidden(err) || !strings.Contains(err.Error(), "object operations need https") {
		t.Fatalf("err = %v, want the object https refusal", err)
	}
}
