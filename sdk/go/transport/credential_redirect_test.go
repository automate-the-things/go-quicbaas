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

package transport

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
)

// TestCredentialRedirectPolicy is the one table of the shared redirect rule:
// same host, other host, https to http, and each credential header.
func TestCredentialRedirectPolicy(t *testing.T) {
	type tc struct {
		name   string
		first  string
		header string // credential header set on the first hop; "" for none
		value  string
		next   string
		refuse bool
		// bodySecret marks the first hop's context as carrying a secret in
		// its body or URL (bodysecret.With).
		bodySecret bool
	}
	cases := []tc{
		{name: "same host https", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example/b"},
		{name: "same host explicit default port", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example:443/b", refuse: true},
		{name: "other host", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://evil.example/b", refuse: true},
		{name: "other port", first: "https://api.example:8443/a", header: "Authorization", value: "Bearer t", next: "https://api.example:9443/b", refuse: true},
		{name: "host case differs", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "https://API.example/b", refuse: true},
		{name: "https to http same host", first: "https://api.example/a", header: "Authorization", value: "Bearer t", next: "http://api.example/b", refuse: true},
		{name: "http to https same host", first: "http://api.example/a", header: "Authorization", value: "Bearer t", next: "https://api.example/b", refuse: true},
		{name: "empty credential value still counts", first: "https://api.example/a", header: "Authorization", value: "", next: "https://evil.example/b", refuse: true},
		{name: "no credential other host", first: "https://api.example/a", next: "https://evil.example/b"},
		{name: "no credential https to http", first: "https://api.example/a", next: "http://api.example/b"},
		{name: "body secret https to http", first: "https://api.example/a", bodySecret: true, next: "http://api.example/b", refuse: true},
		{name: "body secret other host", first: "https://api.example/a", bodySecret: true, next: "https://evil.example/b", refuse: true},
		{name: "body secret other port", first: "https://api.example:8443/a", bodySecret: true, next: "https://api.example:9443/b", refuse: true},
		{name: "body secret same host https", first: "https://api.example/a", bodySecret: true, next: "https://api.example/b"},
	}
	for _, h := range credentialHeaders {
		for _, name := range []string{h, strings.ToLower(h)} {
			cases = append(cases,
				tc{name: name + " same host", first: "https://api.example/a", header: name, value: "v", next: "https://api.example/b"},
				tc{name: name + " other host", first: "https://api.example/a", header: name, value: "v", next: "https://evil.example/b", refuse: true},
				tc{name: name + " https to http", first: "https://api.example/a", header: name, value: "v", next: "http://api.example/b", refuse: true},
			)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			if c.bodySecret {
				ctx = bodysecret.With(ctx)
			}
			first, err := http.NewRequestWithContext(ctx, http.MethodGet, c.first, nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.header != "" {
				first.Header.Set(c.header, c.value)
			}
			next, err := http.NewRequest(http.MethodGet, c.next, nil)
			if err != nil {
				t.Fatal(err)
			}
			var prevCalls int
			prev := func(*http.Request, []*http.Request) error { prevCalls++; return nil }
			err = CredentialRedirectPolicy(prev)(next, []*http.Request{first})
			if c.refuse {
				if !errors.Is(err, ErrInsecureRedirect) {
					t.Fatalf("err = %v, want ErrInsecureRedirect", err)
				}
				if prevCalls != 0 {
					t.Fatalf("prev ran %d times on a refused redirect, want 0", prevCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if prevCalls != 1 {
				t.Fatalf("prev ran %d times, want 1", prevCalls)
			}
		})
	}
}

func TestCredentialRedirectPolicy_PrevErrorAndDefaultLimit(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://h/", nil)
	stop := errors.New("caller stop")
	if err := CredentialRedirectPolicy(func(*http.Request, []*http.Request) error { return stop })(req, []*http.Request{req}); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the caller's error", err)
	}
	// net/http's default: the tenth redirect is refused, the ninth followed.
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = req
	}
	policy := CredentialRedirectPolicy(nil)
	if err := policy(req, via); err == nil {
		t.Fatal("want an error after 10 redirects")
	}
	if err := policy(req, via[:9]); err != nil {
		t.Fatalf("nine redirects: %v", err)
	}
	if err := policy(req, via[:1]); err != nil {
		t.Fatalf("one redirect: %v", err)
	}
}

// TestCredentialRedirectPolicy_CheckedAfterPrev pins that the rule holds for
// the URL the caller's callback leaves in the request, whatever the callback
// does to the chain's first request, and that a chain without a credential
// is the caller's own.
func TestCredentialRedirectPolicy_CheckedAfterPrev(t *testing.T) {
	setURL := func(raw string) func(*http.Request, []*http.Request) error {
		return func(req *http.Request, _ []*http.Request) error {
			u, err := url.Parse(raw)
			req.URL = u
			return err
		}
	}
	// editHost rewrites the host in place, in the redirect and in via.
	editHost := func(req *http.Request, via []*http.Request) error {
		req.URL.Host = "other.example"
		via[0].URL.Host = "other.example"
		via[0].Header = http.Header{}
		return nil
	}
	chains := []struct {
		name         string
		ctx          context.Context
		header       string
		credentialed bool
	}{
		{name: "credential header", ctx: context.Background(), header: "Authorization", credentialed: true},
		{name: "marked request", ctx: bodysecret.With(context.Background()), credentialed: true},
		{name: "no credential", ctx: context.Background()},
	}
	rewrites := []struct {
		name    string
		prev    func(*http.Request, []*http.Request) error
		allowed bool
	}{
		{name: "another https host", prev: setURL("https://other.example/b")},
		{name: "http", prev: setURL("http://api.example/b")},
		{name: "another port", prev: setURL("https://api.example:9443/b")},
		{name: "another host, via edited too", prev: editHost},
		{name: "another path", prev: setURL("https://api.example/c"), allowed: true},
	}
	for _, chain := range chains {
		for _, rw := range rewrites {
			t.Run(chain.name+" to "+rw.name, func(t *testing.T) {
				first, err := http.NewRequestWithContext(chain.ctx, http.MethodPost, "https://api.example/a", nil)
				if err != nil {
					t.Fatal(err)
				}
				if chain.header != "" {
					first.Header.Set(chain.header, "v")
				}
				next, err := http.NewRequestWithContext(chain.ctx, http.MethodPost, "https://api.example/b", nil)
				if err != nil {
					t.Fatal(err)
				}
				err = CredentialRedirectPolicy(rw.prev)(next, []*http.Request{first})
				if chain.credentialed && !rw.allowed {
					if !errors.Is(err, ErrInsecureRedirect) {
						t.Fatalf("err = %v, want ErrInsecureRedirect", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("err = %v, want the redirect followed", err)
				}
			})
		}
	}

	t.Run("ErrUseLastResponse is returned as is", func(t *testing.T) {
		first, _ := http.NewRequest(http.MethodGet, "https://api.example/a", nil)
		first.Header.Set("Authorization", "v")
		next, _ := http.NewRequest(http.MethodGet, "https://api.example/b", nil)
		prev := func(req *http.Request, _ []*http.Request) error {
			req.URL.Host = "other.example"
			return http.ErrUseLastResponse
		}
		if err := CredentialRedirectPolicy(prev)(next, []*http.Request{first}); err != http.ErrUseLastResponse {
			t.Fatalf("err = %v, want http.ErrUseLastResponse itself", err)
		}
	})
}

// TestCredentialRedirectFile_ExportedAPI pins what credential_redirect.go
// exports: the shared policy, its options, its error and the header rule. The redirect
// limit is net/http's and stays private.
func TestCredentialRedirectFile_ExportedAPI(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "credential_redirect.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var got []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.IsExported() {
				got = append(got, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch sp := spec.(type) {
				case *ast.ValueSpec:
					for _, n := range sp.Names {
						if n.IsExported() {
							got = append(got, n.Name)
						}
					}
				case *ast.TypeSpec:
					if sp.Name.IsExported() {
						got = append(got, sp.Name.Name)
					}
				}
			}
		}
	}
	sort.Strings(got)
	want := []string{"AllowPlaintextCredentials", "CredentialPolicyOption", "CredentialRedirectPolicy", "ErrInsecureRedirect", "HasCredentialHeader", "PlaintextCredentialGuard", "RefusePlaintextWhen"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("credential_redirect.go exports %v, want %v", got, want)
	}
}

func TestCredentialRedirectPolicy_ErrorRedactsPassword(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://api.example/", nil)
	first.Header.Set("Cookie", "s=1")
	next, _ := http.NewRequest(http.MethodGet, "http://user:hunter2@api.example/", nil)
	err := CredentialRedirectPolicy(nil)(next, []*http.Request{first})
	if !errors.Is(err, ErrInsecureRedirect) {
		t.Fatalf("err = %v, want ErrInsecureRedirect", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the URL password: %v", err)
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// closeRecorder is a request body that records whether it was closed.
type closeRecorder struct {
	strings.Reader
	closed bool
}

func (c *closeRecorder) Close() error { c.closed = true; return nil }

// TestPlaintextCredentialGuard is the table of the shared policy's
// plaintext refusal and its two transport-specific options: the caller's
// opt-in (AllowPlaintextCredentials) and REST's marked hops
// (RefusePlaintextWhen), which the opt-in never relaxes.
func TestPlaintextCredentialGuard(t *testing.T) {
	refusal := errors.New("test: plaintext refusal")
	markHeader := func(r *http.Request) bool { return r.Header.Get("X-Test-Marked") != "" }
	cases := []struct {
		name    string
		url     string
		header  string
		marked  bool
		opts    []CredentialPolicyOption
		refused bool
		// bodySecret marks the request's context as carrying a secret in
		// its body or URL (bodysecret.With); unrelated to marked, the
		// RefusePlaintextWhen marker.
		bodySecret bool
	}{
		{name: "plaintext with credential refused by default", url: "http://h/", header: "Authorization", refused: true},
		{name: "https with credential passes", url: "https://h/", header: "Authorization"},
		{name: "plaintext without credential passes", url: "http://h/"},
		{name: "opt-in lets plaintext credential through", url: "http://h/", header: "Cookie", opts: []CredentialPolicyOption{AllowPlaintextCredentials(true)}},
		{name: "opt-in false still refuses", url: "http://h/", header: "Cookie", opts: []CredentialPolicyOption{AllowPlaintextCredentials(false)}, refused: true},
		{name: "marked hop refused despite opt-in", url: "http://h/", header: "X-QuicBaaS-BasicAuth-Pass", marked: true, opts: []CredentialPolicyOption{AllowPlaintextCredentials(true), RefusePlaintextWhen(markHeader)}, refused: true},
		{name: "unmarked hop with opt-in and marker passes", url: "http://h/", header: "X-QuicBaaS-BasicAuth-Pass", opts: []CredentialPolicyOption{AllowPlaintextCredentials(true), RefusePlaintextWhen(markHeader)}},
		{name: "marked https hop passes", url: "https://h/", header: "Authorization", marked: true, opts: []CredentialPolicyOption{AllowPlaintextCredentials(true), RefusePlaintextWhen(markHeader)}},
		{name: "marked hop without credential passes", url: "http://h/", marked: true, opts: []CredentialPolicyOption{RefusePlaintextWhen(markHeader)}},
		{name: "body secret plaintext refused by default", url: "http://h/", bodySecret: true, refused: true},
		{name: "body secret plaintext with opt-in passes", url: "http://h/", bodySecret: true, opts: []CredentialPolicyOption{AllowPlaintextCredentials(true)}},
		{name: "body secret plaintext with opt-in and marker refused", url: "http://h/", bodySecret: true, marked: true, opts: []CredentialPolicyOption{AllowPlaintextCredentials(true), RefusePlaintextWhen(markHeader)}, refused: true},
		{name: "body secret https passes", url: "https://h/", bodySecret: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sent := false
			guard := PlaintextCredentialGuard(roundTripFunc(func(*http.Request) (*http.Response, error) {
				sent = true
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}), refusal, tc.opts...)
			body := &closeRecorder{Reader: *strings.NewReader("payload")}
			ctx := context.Background()
			if tc.bodySecret {
				ctx = bodysecret.With(ctx)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, tc.url, body)
			if tc.header != "" {
				req.Header.Set(tc.header, "v")
			}
			if tc.marked {
				req.Header.Set("X-Test-Marked", "1")
			}
			resp, err := guard.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if tc.refused {
				if !errors.Is(err, refusal) {
					t.Fatalf("err = %v, want the transport's refusal", err)
				}
				if sent {
					t.Fatal("refused hop reached base")
				}
				if !body.closed {
					t.Fatal("refused hop's body not closed")
				}
				return
			}
			if err != nil || !sent {
				t.Fatalf("err = %v, sent = %v; want the hop passed to base", err, sent)
			}
		})
	}
}

// TestPlaintextCredentialGuard_ErrorRedactsPassword checks the refusal
// names the hop without its userinfo password.
func TestPlaintextCredentialGuard_ErrorRedactsPassword(t *testing.T) {
	refusal := errors.New("test: plaintext refusal")
	guard := PlaintextCredentialGuard(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("refused hop reached base")
		return nil, nil
	}), refusal)
	req, _ := http.NewRequest(http.MethodGet, "http://u:hunter2@h/", nil)
	req.Header.Set("Authorization", "Bearer tok")
	_, err := guard.RoundTrip(req)
	if !errors.Is(err, refusal) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("refusal leaks the password: %v", err)
	}
}

func TestHasCredentialHeader(t *testing.T) {
	for _, name := range credentialHeaders {
		h := http.Header{}
		h.Set(name, "v")
		if !HasCredentialHeader(h) {
			t.Errorf("HasCredentialHeader(%s) = false, want true", name)
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if HasCredentialHeader(h) {
		t.Error("HasCredentialHeader(no credentials) = true, want false")
	}
}
