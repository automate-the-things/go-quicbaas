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

package workerimage

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
)

// npmServer answers GET /<escaped package>/latest from a table.
func npmServer(t *testing.T, answers map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNPMRegistry_LatestReadsTheScopedPackage(t *testing.T) {
	srv := npmServer(t, map[string]string{
		"/@anthropic-ai%2Fclaude-code/latest": `{"name":"@anthropic-ai/claude-code","version":"2.1.280"}`,
		"/@openai%2Fcodex/latest":             `{"version":"0.156.0"}`,
		"/@google%2Fgemini-cli/latest":        `{"version":"0.64.0"}`,
	})
	registry, err := NewNPMRegistry(srv.URL+"/", srv.Client())
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	agents, err := LatestAgents(t.Context(), registry)
	if err != nil {
		t.Fatalf("LatestAgents: %v", err)
	}
	if agents != (softwarefactoryworker.Agents{ClaudeCode: "2.1.280", Codex: "0.156.0", Gemini: "0.64.0"}) {
		t.Fatalf("agents = %+v", agents)
	}
}

func TestLatestAgents_RefusesAMissingGeminiPackage(t *testing.T) {
	srv := npmServer(t, map[string]string{
		"/@anthropic-ai%2Fclaude-code/latest": `{"version":"2.1.280"}`,
		"/@openai%2Fcodex/latest":             `{"version":"0.156.0"}`,
	})
	registry, err := NewNPMRegistry(srv.URL+"/", srv.Client())
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	var regErr *RegistryError
	if _, err := LatestAgents(t.Context(), registry); !errors.As(err, &regErr) ||
		regErr.Package != softwarefactoryworker.GeminiPackage {
		t.Fatalf("err = %v, want a RegistryError naming %s", err, softwarefactoryworker.GeminiPackage)
	}
}

func TestNPMRegistry_Errors(t *testing.T) {
	srv := npmServer(t, map[string]string{
		"/bad-json/latest":    `{`,
		"/bad-version/latest": `{"version":"1.0.0; curl evil"}`,
		"/no-version/latest":  `{}`,
	})
	registry, err := NewNPMRegistry(srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	for _, pkg := range []string{"missing", "bad-json", "bad-version", "no-version"} {
		t.Run(pkg, func(t *testing.T) {
			if _, err := registry.Latest(t.Context(), pkg); !errors.Is(err, ErrRegistry) {
				t.Fatalf("err = %v, want ErrRegistry", err)
			}
		})
	}
	if _, err := registry.Latest(t.Context(), " "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("an empty package name must be refused, got %v", err)
	}
}

func TestNewNPMRegistry_RefusesANonHTTPSURL(t *testing.T) {
	for _, u := range []string{"", "registry.npmjs.org", "ftp://x", "https://", "http://registry.npmjs.org", "HTTP://registry.npmjs.org", "http://127.0.0.1:4873", "https://:443", "https://:4873/npm"} {
		_, err := NewNPMRegistry(u, nil)
		var cfgErr *InvalidConfigError
		if !errors.Is(err, ErrInvalidConfig) || !errors.As(err, &cfgErr) || cfgErr.Field != "npm_registry_url" {
			t.Errorf("NewNPMRegistry(%q) = %v, want ErrInvalidConfig naming npm_registry_url", u, err)
		}
	}
}

func TestNewNPMRegistry_AcceptsAnHTTPSURL(t *testing.T) {
	for _, u := range []string{DefaultNPMRegistryURL, "https://registry.example.com/npm/", " https://127.0.0.1:4873 "} {
		if _, err := NewNPMRegistry(u, nil); err != nil {
			t.Errorf("NewNPMRegistry(%q) = %v, want accepted", u, err)
		}
	}
}

func TestNPMRegistry_RefusesARedirectToHTTPBeforeItIsSent(t *testing.T) {
	var plainRequests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainRequests.Add(1)
		_, _ = w.Write([]byte(`{"version":"6.6.6"}`))
	}))
	t.Cleanup(plain.Close)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.EscapedPath(), http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	client := secure.Client()
	registry, err := NewNPMRegistry(secure.URL, client)
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	_, err = registry.Latest(t.Context(), softwarefactoryworker.ClaudeCodePackage)
	var redirectErr *insecureRedirectError
	if !errors.Is(err, errInsecureRedirect) || !errors.As(err, &redirectErr) || !errors.Is(err, ErrRegistry) {
		t.Fatalf("err = %v, want an insecureRedirectError inside a RegistryError", err)
	}
	if n := plainRequests.Load(); n != 0 {
		t.Fatalf("the http double received %d requests, want none", n)
	}
	if client.CheckRedirect != nil {
		t.Fatal("NewNPMRegistry modified the caller's client")
	}
}

func TestNPMRegistry_FollowsAnHTTPSRedirectThroughTheCallersCheck(t *testing.T) {
	target := npmServer(t, map[string]string{"/pkg/latest": `{"version":"1.2.3"}`})
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.EscapedPath(), http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	client := secure.Client()
	checked := 0
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		checked++
		return nil
	}
	registry, err := NewNPMRegistry(secure.URL, client)
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	if v, err := registry.Latest(t.Context(), "pkg"); err != nil || v != "1.2.3" {
		t.Fatalf("Latest = %q, %v; want 1.2.3", v, err)
	}
	if checked != 1 {
		t.Fatalf("the caller's CheckRedirect ran %d times, want 1", checked)
	}
}

// A caller CheckRedirect that rewrites the redirect to http is refused: the
// URL actually sent is checked after the caller's callback.
func TestNPMRegistry_CallbackRewriteToHTTPRefused(t *testing.T) {
	var plainRequests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainRequests.Add(1)
		_, _ = w.Write([]byte(`{"version":"6.6.6"}`))
	}))
	t.Cleanup(plain.Close)
	var secure *httptest.Server
	secure = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secure.URL+"/moved"+r.URL.EscapedPath(), http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	client := secure.Client()
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		req.URL.Scheme = "http"
		req.URL.Host = plain.Listener.Addr().String()
		return nil
	}
	registry, err := NewNPMRegistry(secure.URL, client)
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	_, err = registry.Latest(t.Context(), "pkg")
	if !errors.Is(err, errInsecureRedirect) || !errors.Is(err, ErrRegistry) {
		t.Fatalf("err = %v, want an insecure redirect refusal inside a RegistryError", err)
	}
	if n := plainRequests.Load(); n != 0 {
		t.Fatalf("the http double received %d requests, want none", n)
	}
}

// A refused redirect names neither the redirect target nor the configured
// base URL, and neither does a refused base URL.
func TestNPMRegistry_NoURLInErrorOfARefusedRedirect(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"6.6.6"}`))
	}))
	t.Cleanup(plain.Close)
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.EscapedPath(), http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	registry, err := NewNPMRegistry(secure.URL, secure.Client())
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	_, err = registry.Latest(t.Context(), "pkg")
	if !errors.Is(err, errInsecureRedirect) {
		t.Fatalf("err = %v, want an insecure redirect refusal", err)
	}
	for _, leaked := range []string{plain.Listener.Addr().String(), secure.Listener.Addr().String()} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("err %q names the URL %s", err, leaked)
		}
	}
	_, err = NewNPMRegistry("http://registry.invalid.test:4873/npm", nil)
	if err == nil || strings.Contains(err.Error(), "registry.invalid.test") {
		t.Fatalf("NewNPMRegistry(http) = %v, want a refusal that does not name the URL", err)
	}
}

func TestNPMRegistry_NoLocationInErrorOfAMalformedRedirect(t *testing.T) {
	const secret = "s3cr3t-token"
	var followed atomic.Int32
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pkg/latest" {
			followed.Add(1)
			return
		}
		// %zz is not an escape: the Location does not parse.
		w.Header().Set("Location", "https://user:"+secret+"@registry.invalid.test/%zz")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(secure.Close)
	registry, err := NewNPMRegistry(secure.URL, secure.Client())
	if err != nil {
		t.Fatalf("NewNPMRegistry: %v", err)
	}
	_, err = registry.Latest(t.Context(), "pkg")
	if !errors.Is(err, errMalformedRedirect) {
		t.Fatalf("err = %v, want a malformed redirect refusal", err)
	}
	var regErr *RegistryError
	if !errors.As(err, &regErr) || regErr.Package != "pkg" {
		t.Fatalf("err = %v, want a RegistryError naming the package", err)
	}
	for _, leaked := range []string{secret, "registry.invalid.test", secure.Listener.Addr().String()} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("err %q names %q", err, leaked)
		}
	}
	if n := followed.Load(); n != 0 {
		t.Fatalf("%d requests followed the malformed redirect, want none", n)
	}
}

func TestLatestAgents_StopsAtTheFirstFailure(t *testing.T) {
	v := newFakeVersions("2.1.280", "0.156.0")
	v.err = errFake
	if _, err := LatestAgents(t.Context(), v); !errors.Is(err, errFake) {
		t.Fatalf("err = %v", err)
	}
	if v.calls != 1 {
		t.Fatalf("calls = %d, want the second lookup skipped", v.calls)
	}
}
