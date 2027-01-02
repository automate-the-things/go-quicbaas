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

package platformtoken

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// introspectionTarget counts the requests it receives and answers each with
// an active token. It is the host a redirect would send the token to.
type introspectionTarget struct {
	hits atomic.Int32
}

func (it *introspectionTarget) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	it.hits.Add(1)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"active": true})
}

// TestIntrospectionLivenessChecker_RefusesInsecureHops pins that the token in
// the request body never crosses plain http, nor reaches another host by a
// redirect, with or without client credentials, and that the checker leaves
// the caller's client unchanged.
func TestIntrospectionLivenessChecker_RefusesInsecureHops(t *testing.T) {
	auths := []struct {
		name  string
		apply func(*IntrospectionLivenessChecker) *IntrospectionLivenessChecker
	}{
		{"no client auth", func(c *IntrospectionLivenessChecker) *IntrospectionLivenessChecker { return c }},
		{"basic auth", func(c *IntrospectionLivenessChecker) *IntrospectionLivenessChecker {
			return c.WithBasicAuth("cid", "client-secret")
		}},
		{"bearer", func(c *IntrospectionLivenessChecker) *IntrospectionLivenessChecker {
			return c.WithBearer("client-bearer")
		}},
	}

	// check runs one liveness check from endpoint with client and asserts
	// the client is unchanged afterwards.
	check := func(t *testing.T, apply func(*IntrospectionLivenessChecker) *IntrospectionLivenessChecker, endpoint string, client *http.Client) (bool, error) {
		t.Helper()
		before := client.Transport
		active, err := apply(NewIntrospectionLivenessChecker(endpoint, client)).CheckLiveness(context.Background(), "raw-token", &Claims{})
		if client.Transport != before {
			t.Error("the caller's client transport was changed")
		}
		if client.CheckRedirect != nil {
			t.Error("the caller's client redirect policy was changed")
		}
		if http.DefaultClient.Transport != nil || http.DefaultClient.CheckRedirect != nil {
			t.Error("http.DefaultClient was changed")
		}
		return active, err
	}
	refused := func(t *testing.T, active bool, err, want error) {
		t.Helper()
		if active {
			t.Error("a refused check reported the token active")
		}
		var lce *LivenessCheckError
		if !errors.As(err, &lce) {
			t.Fatalf("err = %v, want a *LivenessCheckError", err)
		}
		if !errors.Is(err, want) {
			t.Fatalf("err = %v, want errors.Is %v", err, want)
		}
		if strings.Contains(err.Error(), "raw-token") {
			t.Fatalf("the refusal names the token: %v", err)
		}
	}
	// redirectFront is an https endpoint that redirects every request
	// without the hop query to the URL to(r) with status code.
	redirectFront := func(t *testing.T, code int, to func(*http.Request) string, next http.Handler) *httptest.Server {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("hop") == "1" {
				next.ServeHTTP(w, r)
				return
			}
			http.Redirect(w, r, to(r), code)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	for _, auth := range auths {
		t.Run(auth.name, func(t *testing.T) {
			t.Run("plain http endpoint", func(t *testing.T) {
				target := &introspectionTarget{}
				srv := httptest.NewServer(target)
				defer srv.Close()
				active, err := check(t, auth.apply, srv.URL, srv.Client())
				refused(t, active, err, errPlaintextIntrospection)
				if n := target.hits.Load(); n != 0 {
					t.Fatalf("the plain http endpoint received %d requests, want 0", n)
				}
			})

			for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
				t.Run("https to http "+http.StatusText(code), func(t *testing.T) {
					target := &introspectionTarget{}
					plain := httptest.NewServer(target)
					defer plain.Close()
					front := redirectFront(t, code, func(*http.Request) string { return plain.URL + "/introspect" }, target)
					active, err := check(t, auth.apply, front.URL, front.Client())
					refused(t, active, err, sdktransport.ErrInsecureRedirect)
					if n := target.hits.Load(); n != 0 {
						t.Fatalf("the http hop received %d requests, want 0", n)
					}
				})

				t.Run("other https host "+http.StatusText(code), func(t *testing.T) {
					target := &introspectionTarget{}
					other := httptest.NewTLSServer(target)
					defer other.Close()
					front := redirectFront(t, code, func(*http.Request) string { return other.URL + "/introspect" }, target)
					active, err := check(t, auth.apply, front.URL, front.Client())
					refused(t, active, err, sdktransport.ErrInsecureRedirect)
					if n := target.hits.Load(); n != 0 {
						t.Fatalf("the other host received %d requests, want 0", n)
					}
				})
			}

			t.Run("same https host is followed", func(t *testing.T) {
				var gotToken, gotAuth string
				var hits atomic.Int32
				hop := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					if err := r.ParseForm(); err != nil {
						t.Errorf("parse form: %v", err)
					}
					gotToken = r.PostForm.Get("token")
					gotAuth = r.Header.Get("Authorization")
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"active": true})
				})
				front := redirectFront(t, http.StatusTemporaryRedirect, func(r *http.Request) string {
					return "https://" + r.Host + "/introspect?hop=1"
				}, hop)
				active, err := check(t, auth.apply, front.URL, front.Client())
				if err != nil || !active {
					t.Fatalf("same-host redirect: active=%v err=%v, want active and no error", active, err)
				}
				if n := hits.Load(); n != 1 {
					t.Fatalf("the same-host hop received %d requests, want 1", n)
				}
				if gotToken != "raw-token" {
					t.Fatalf("the same-host hop received token %q, want raw-token", gotToken)
				}
				if auth.name != "no client auth" && gotAuth == "" {
					t.Fatal("the same-host hop lost the client credentials")
				}
			})
		})
	}
}

// TestIntrospectionLivenessChecker_CallerRedirectCallback pins that a
// caller's CheckRedirect cannot send the token to another host by rewriting
// a redirect the rule accepted.
func TestIntrospectionLivenessChecker_CallerRedirectCallback(t *testing.T) {
	target := &introspectionTarget{}
	other := httptest.NewTLSServer(target)
	defer other.Close()
	otherURL, err := url.Parse(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+r.Host+"/next", http.StatusTemporaryRedirect)
	}))
	defer front.Close()

	client := front.Client()
	rewrites := 0
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		rewrites++
		req.URL.Host = otherURL.Host
		return nil
	}
	active, err := NewIntrospectionLivenessChecker(front.URL, client).CheckLiveness(context.Background(), "raw-token", &Claims{})
	if active {
		t.Error("a refused check reported the token active")
	}
	var lce *LivenessCheckError
	if !errors.As(err, &lce) || !errors.Is(err, sdktransport.ErrInsecureRedirect) {
		t.Fatalf("err = %v, want a *LivenessCheckError wrapping ErrInsecureRedirect", err)
	}
	if rewrites != 1 {
		t.Fatalf("the caller's callback ran %d times, want 1", rewrites)
	}
	if n := target.hits.Load(); n != 0 {
		t.Fatalf("the other host received %d requests, want 0", n)
	}
}
