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

package origin

import (
	"net/url"
	"testing"
)

func TestSame(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://api.example.com/a", "https://api.example.com/b", true},
		{"https://API.example.com/a", "https://api.example.com:443/b", true},
		{"HTTPS://api.example.com", "https://api.example.com", true},
		{"http://api.example.com", "http://api.example.com:80", true},
		{"https://api.example.com", "http://api.example.com", false},
		{"https://api.example.com", "https://api.example.com:8443", false},
		{"https://api.example.com", "https://other.example.com", false},
		{"https://127.0.0.1:9000", "https://127.0.0.1:9001", false},
	}
	for _, c := range cases {
		a, err := url.Parse(c.a)
		if err != nil {
			t.Fatal(err)
		}
		b, err := url.Parse(c.b)
		if err != nil {
			t.Fatal(err)
		}
		if got := Same(a, b); got != c.want {
			t.Errorf("Same(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
		if Same(a, nil) || Same(nil, b) {
			t.Errorf("a nil URL matched %q or %q", c.a, c.b)
		}
	}
	if Same(nil, nil) {
		t.Error("two nil URLs name the same origin")
	}
}
