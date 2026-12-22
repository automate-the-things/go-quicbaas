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

package mcp

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrInsecureRedirect is returned (wrapped) when the MCP transport refuses
// to follow a redirect of a request that carries a credential header to a
// URL that is not https or names a host:port other than the first hop's.
var ErrInsecureRedirect = stderrors.New("mcp: refusing to follow a credential-carrying redirect to a non-https URL or another host")

// maxRedirects matches net/http's default redirect limit.
const maxRedirects = 10

// credentialHeaders are the request headers whose presence on the first
// hop makes a redirect subject to the https and same host:port rule.
var credentialHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-QuicBaaS-BasicAuth-User",
	"X-QuicBaaS-BasicAuth-Pass",
}

// hasCredentialHeader reports whether h carries any credential header.
func hasCredentialHeader(h http.Header) bool {
	for _, name := range credentialHeaders {
		if len(h.Values(name)) > 0 {
			return true
		}
	}
	return false
}

// hostPort returns u's lower-cased host and its port, the scheme's
// default port when u names none.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return strings.ToLower(u.Hostname()) + ":" + port
}

// credentialRedirectPolicy wraps prev, a client's CheckRedirect. When the
// first request of the chain carried a credential header, a redirect whose
// URL is not https or whose host:port differs from the first request's is
// refused with ErrInsecureRedirect. Otherwise prev decides, or, when prev
// is nil, the chain stops after maxRedirects as net/http's default does.
func credentialRedirectPolicy(prev func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && hasCredentialHeader(via[0].Header) {
			first := via[0].URL
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: scheme %q", ErrInsecureRedirect, req.URL.Scheme)
			}
			if hostPort(req.URL) != hostPort(first) {
				return fmt.Errorf("%w: host %q differs from %q", ErrInsecureRedirect, req.URL.Host, first.Host)
			}
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}
}
