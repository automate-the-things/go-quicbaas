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

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
)

// ErrInsecureRedirect is wrapped by the error an HTTP-based transport (REST,
// MCP) returns when CredentialRedirectPolicy refuses to follow a redirect of
// a credential-carrying request to a non-https URL or to a host:port other
// than the first hop's. It is a plain error, so errors.Is matches it from
// either transport.
var ErrInsecureRedirect = errors.New("transport: refusing to follow a credential-carrying redirect to a non-https URL or another host")

// maxRedirects is how many redirects CredentialRedirectPolicy follows when
// it wraps no caller policy: net/http's default limit. It is not exported:
// the limit is net/http's, not part of the SDK's API.
const maxRedirects = 10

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

// carriesCredential reports whether req carries a caller credential: a
// credential header (see HasCredentialHeader), or the SDK's internal mark
// that its body or URL carries a secret (a refresh token, a one-time code,
// an invite token, a passkey assertion, an unseal share, a secret or
// parameter value, a provider credential, an imported private key, or the
// configuration of a secret generator or storage backend). net/http gives a
// redirect hop the first request's context, so the mark holds for the chain.
func carriesCredential(req *http.Request) bool {
	return HasCredentialHeader(req.Header) || bodysecret.Marked(req.Context())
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
// net/http's default of stopping after ten redirects). When the first request
// of the chain carried a credential header (see HasCredentialHeader), or the
// SDK marked it as carrying a secret in its body or URL (a refresh token, a
// one-time code, an invite token, an unseal share, a secret or parameter
// value, a provider credential, an imported private key, or the configuration
// of a secret generator or storage backend), a redirect is refused
// with ErrInsecureRedirect, before anything is sent to it, when its URL is
// not https, when its host differs from the first hop's as written, or when
// its host:port (default port filled in) differs from the first hop's: a
// 307 or 308 would send the body again. There is no opt-in. Every other
// redirect goes to prev. When prev accepts it, the same rule is checked
// again on the URL prev left in the request, against the first hop's URL as
// it was before prev ran; an error of prev is returned as is. The REST and
// MCP transports both install it on every client they use.
//
// The policy's other half, PlaintextCredentialGuard, refuses credentials on
// a plaintext hop; what differs between transports there (the caller's
// opt-in, REST's marked hops) is one of its CredentialPolicyOptions.
func CredentialRedirectPolicy(prev func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		// Decided, and the first URL copied, before prev can edit via.
		credentialed := len(via) > 0 && carriesCredential(via[0])
		var first url.URL
		if credentialed {
			first = *via[0].URL
			if err := checkCredentialRedirect(&first, req.URL); err != nil {
				return err
			}
		}
		if prev != nil {
			if err := prev(req, via); err != nil {
				return err
			}
			if credentialed {
				return checkCredentialRedirect(&first, req.URL)
			}
			return nil
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return nil
	}
}

// checkCredentialRedirect is the redirect rule for a credentialed chain: to
// must be https, on the host and port of first, the first hop's URL.
func checkCredentialRedirect(first, to *url.URL) error {
	if to.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q: %s", ErrInsecureRedirect, to.Scheme, bodysecret.Origin(to))
	}
	if to.Host != first.Host || redirectHostPort(to) != redirectHostPort(first) {
		return fmt.Errorf("%w: host %q differs from %q: %s", ErrInsecureRedirect, to.Host, first.Host, bodysecret.Origin(to))
	}
	return nil
}

// CredentialPolicyOption is a transport-specific option of the shared
// credential policy's plaintext refusal, PlaintextCredentialGuard. The
// redirect rule, CredentialRedirectPolicy, takes none: it is the same on
// every transport.
type CredentialPolicyOption func(*plaintextCredentialGuard)

// AllowPlaintextCredentials, when allow is true, lets a hop carry a
// credential header, or a secret the SDK marks in its body or URL, over
// plaintext http: the caller's WithInsecurePlaintextCredentials opt-in on
// the REST and MCP transports (#3200, #3153). It never relaxes a hop RefusePlaintextWhen marks, and it never
// relaxes CredentialRedirectPolicy.
func AllowPlaintextCredentials(allow bool) CredentialPolicyOption {
	return func(g *plaintextCredentialGuard) { g.allowPlaintext = allow }
}

// RefusePlaintextWhen marks the hops whose credentials are refused over
// plaintext whatever AllowPlaintextCredentials says: REST passes its tenant
// barrier verbs (the marked tenant-bearer hops) and its barrier-secret calls.
// marked is not called on every hop: only on a hop, the first included, that
// carries a credential, is not https, and that AllowPlaintextCredentials
// would let through. A later
// RefusePlaintextWhen replaces an earlier one.
func RefusePlaintextWhen(marked func(*http.Request) bool) CredentialPolicyOption {
	return func(g *plaintextCredentialGuard) { g.marked = marked }
}

// PlaintextCredentialGuard wraps base with the shared policy's plaintext
// refusal. Every hop, the first included, that is not https and carries a
// credential header (see HasCredentialHeader), or that the SDK marked as
// carrying a secret in its body or URL, is refused before anything is
// sent, its body closed, with an error wrapping refusal (the transport's own
// typed error, such as rest.ErrPlaintextBearer or mcp.ErrPlaintextBearer)
// and naming the hop's scheme and host only: its path or query may hold the
// secret. With no option every such hop is refused;
// AllowPlaintextCredentials lets them through except those RefusePlaintextWhen
// marks. Requests without a credential header or the mark, and https hops,
// go to base untouched.
func PlaintextCredentialGuard(base http.RoundTripper, refusal error, opts ...CredentialPolicyOption) http.RoundTripper {
	g := &plaintextCredentialGuard{base: base, refusal: refusal}
	for _, opt := range opts {
		opt(g)
	}
	return g
}

// plaintextCredentialGuard is the RoundTripper PlaintextCredentialGuard
// returns.
type plaintextCredentialGuard struct {
	base           http.RoundTripper
	refusal        error
	allowPlaintext bool
	marked         func(*http.Request) bool
}

// RoundTrip implements http.RoundTripper.
func (g *plaintextCredentialGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" && carriesCredential(req) &&
		(!g.allowPlaintext || (g.marked != nil && g.marked(req))) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w: %s", g.refusal, bodysecret.Origin(req.URL))
	}
	return g.base.RoundTrip(req)
}
