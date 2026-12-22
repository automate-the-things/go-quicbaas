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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrInsecureRedirect is wrapped by the error an HTTP-based transport (REST,
// MCP) returns when CredentialRedirectPolicy refuses to follow a redirect of
// a credential-carrying request to a non-https URL or to a host:port other
// than the first hop's. It is a plain error, so errors.Is matches it from
// either transport.
var ErrInsecureRedirect = errors.New("transport: refusing to follow a credential-carrying redirect to a non-https URL or another host")

// MaxRedirects is how many redirects CredentialRedirectPolicy follows when
// it wraps no caller policy: net/http's default limit.
const MaxRedirects = 10

// credentialHeaders are the request headers that carry a caller credential:
// the bearer, proxy credentials, cookies and the two WithBasicAuth headers.
// net/http strips only some of them on a cross-host redirect, so the
// plaintext and redirect guards of every HTTP-based transport check them
// all. This is the SDK's one list of them.
var credentialHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-QuicBaaS-BasicAuth-User",
	"X-QuicBaaS-BasicAuth-Pass",
}

// HasCredentialHeader reports whether h carries any credential header: any
// of Authorization, Proxy-Authorization, Cookie, X-QuicBaaS-BasicAuth-User or
// X-QuicBaaS-BasicAuth-Pass, present with any value, an empty one included.
func HasCredentialHeader(h http.Header) bool {
	for _, name := range credentialHeaders {
		if len(h.Values(name)) > 0 {
			return true
		}
	}
	return false
}

// redirectHostPort returns u's lower-cased host and its port, the scheme's
// default port when u names none.
func redirectHostPort(u *url.URL) string {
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

// CredentialRedirectPolicy wraps prev, an http.Client CheckRedirect (nil for
// net/http's default of stopping after MaxRedirects). When the first request
// of the chain carried a credential header (see HasCredentialHeader), a
// redirect is refused with ErrInsecureRedirect, before anything is sent to
// it, when its URL is not https, when its host differs from the first hop's
// as written, or when its host:port (default port filled in) differs from
// the first hop's. Every other redirect goes to prev. The REST and MCP
// transports both install it on every client they use.
//
// Each transport's plaintext refusal (ErrPlaintextBearer, and REST's marked
// tenant-bearer and barrier-secret hops) lives in its RoundTripper, not here:
// it judges every hop, the first included, and only reads HasCredentialHeader
// from this file.
func CredentialRedirectPolicy(prev func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && HasCredentialHeader(via[0].Header) {
			first := via[0].URL
			if req.URL.Scheme != "https" {
				return fmt.Errorf("%w: scheme %q: %s", ErrInsecureRedirect, req.URL.Scheme, req.URL.Redacted())
			}
			if req.URL.Host != first.Host || redirectHostPort(req.URL) != redirectHostPort(first) {
				return fmt.Errorf("%w: host %q differs from %q: %s", ErrInsecureRedirect, req.URL.Host, first.Host, req.URL.Redacted())
			}
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= MaxRedirects {
			return fmt.Errorf("stopped after %d redirects", MaxRedirects)
		}
		return nil
	}
}
