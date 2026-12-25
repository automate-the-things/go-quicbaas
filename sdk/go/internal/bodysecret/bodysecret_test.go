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

package bodysecret

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

type otherKey struct{}

func TestMarked(t *testing.T) {
	base := context.Background()
	if Marked(base) {
		t.Fatal("background context is marked")
	}
	if Marked(context.WithValue(base, otherKey{}, true)) {
		t.Fatal("another key's value counts as the mark")
	}
	marked := With(base)
	if !Marked(marked) {
		t.Fatal("With did not mark the context")
	}
	if Marked(base) {
		t.Fatal("With changed its parent")
	}
	child, cancel := context.WithCancel(marked)
	defer cancel()
	if !Marked(child) {
		t.Fatal("a derived context lost the mark")
	}
}

// TestMarked_RedirectHopKeepsMark pins the property the package doc relies
// on: net/http gives a redirect hop the first request's context.
func TestMarked_RedirectHopKeepsMark(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, "/b", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	var hops, markedHops int
	client := &http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		hops++
		if Marked(req.Context()) {
			markedHops++
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(With(context.Background()), http.MethodGet, srv.URL+"/a", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if hops != 1 || markedHops != 1 {
		t.Fatalf("hops = %d, marked hops = %d; want 1 and 1", hops, markedHops)
	}
}

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://api.example/invites/walnut":          "https://api.example",
		"https://api.example:8443/a?code=walnut#frag": "https://api.example:8443",
		"http://alice:walnut@api.example/a":           "http://api.example",
		"http://[::1]:8080/a":                         "http://[::1]:8080",
		"":                                            "",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := Origin(u); got != want {
			t.Errorf("Origin(%q) = %q, want %q", raw, got, want)
		}
		if u.String() != raw {
			t.Errorf("Origin changed its argument to %q", u)
		}
	}
}

// timeoutError is a cause that reports a timeout, as a net.Error does.
type timeoutError struct{}

func (timeoutError) Error() string   { return "too slow" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestSanitizeError(t *testing.T) {
	cause := errors.New("connection refused")
	marked := With(context.Background())

	for name, c := range map[string]struct{ url, want string }{
		"path":           {"https://api.example/invites/walnut", "https://api.example"},
		"query":          {"https://api.example/invites?token=walnut", "https://api.example"},
		"userinfo":       {"https://alice:walnut@api.example/", "https://api.example"},
		"unparsable URL": {"https://api.example/%zz/walnut", ""},
	} {
		t.Run(name, func(t *testing.T) {
			in := &url.Error{Op: "Get", URL: c.url, Err: cause}
			for _, err := range []error{in, fmt.Errorf("send %s: %w", c.url, in)} {
				var got *url.Error
				if !errors.As(SanitizeError(marked, err), &got) {
					t.Fatalf("SanitizeError(%v) is not a *url.Error", err)
				}
				if got.Op != "Get" || got.URL != c.want || got.Err != cause {
					t.Fatalf("SanitizeError = %+v, want Op Get, URL %q and the same cause", got, c.want)
				}
			}
			if in.URL != c.url {
				t.Fatalf("SanitizeError changed the original URL to %q", in.URL)
			}
		})
	}

	t.Run("unmarked is unchanged", func(t *testing.T) {
		in := &url.Error{Op: "Get", URL: "https://api.example/a", Err: cause}
		if got := SanitizeError(context.Background(), in); got != error(in) {
			t.Fatalf("SanitizeError = %v, want the same error", got)
		}
	})
	t.Run("other errors are unchanged", func(t *testing.T) {
		if got := SanitizeError(marked, cause); got != cause {
			t.Fatalf("SanitizeError = %v, want the same error", got)
		}
		if got := SanitizeError(marked, nil); got != nil {
			t.Fatalf("SanitizeError(nil) = %v", got)
		}
	})
	t.Run("a timeout still reports Timeout", func(t *testing.T) {
		var got *url.Error
		in := &url.Error{Op: "Get", URL: "https://api.example/a", Err: timeoutError{}}
		if !errors.As(SanitizeError(marked, in), &got) || !got.Timeout() {
			t.Fatalf("SanitizeError lost the timeout: %v", got)
		}
	})
}
