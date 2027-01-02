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
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/bodysecret"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/origin"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// pinHopKey marks the context of one barrier or ceremony tool call whose
// arguments carry a PIN that go-qrdb's SO PIN guard does not cover: a user
// PIN sent without an SO PIN. The marker holds no secret.
type pinHopKey struct{}

// withPINHopGuard marks ctx so that every hop of a request made with it,
// redirects included, must be https and name the configured host.
func withPINHopGuard(ctx context.Context) context.Context {
	return context.WithValue(ctx, pinHopKey{}, true)
}

func pinHopGuarded(ctx context.Context) bool {
	v, _ := ctx.Value(pinHopKey{}).(bool)
	return v
}

// objectHopKey marks the context of one object storage tool call, whose
// arguments carry the object body and tenant. The marker holds no secret.
type objectHopKey struct{}

// withObjectHopGuard marks ctx so that every hop of a request made with it,
// redirects included, must stay on the endpoint's origin (scheme, host and
// port).
func withObjectHopGuard(ctx context.Context) context.Context {
	return context.WithValue(ctx, objectHopKey{}, true)
}

func objectHopGuarded(ctx context.Context) bool {
	v, _ := ctx.Value(objectHopKey{}).(bool)
	return v
}

// checkObjectHop refuses a hop of a marked object tool call whose origin is
// not that of endpoint, the configured one, with an error wrapping
// transport.ErrInsecureRedirect. The shared CredentialRedirectPolicy stops
// such a redirect only when the call carries a credential header; a client
// that authenticates with mutual TLS only sends none, so without this its
// object body would go to the other host.
//
// It refuses with the same error a redirect that changes the HTTP method:
// net/http follows a 301, 302 or 303 answer to a POST with a GET that has no
// body, so the call would not reach the tool. One call may send a POST and
// then, to resume its reply stream, a GET of its own, so the method is held
// per request: a redirected hop (net/http sets Response on it) is compared
// with the hop it came from, which pinHopRoundTripper records.
func checkObjectHop(req *http.Request, endpoint *url.URL) error {
	if !objectHopGuarded(req.Context()) {
		return nil
	}
	if !origin.Same(req.URL, endpoint) {
		return fmt.Errorf("%w: an object request to %s, which is not the configured origin, stays on its origin",
			transport.ErrInsecureRedirect, bodysecret.Origin(req.URL))
	}
	if req.Response == nil {
		return nil
	}
	first := "request of unknown method"
	if prev := req.Response.Request; prev != nil {
		if prev.Method == req.Method {
			return nil
		}
		first = prev.Method
	}
	return fmt.Errorf("%w: a redirect turns an object %s into a %s; an object request keeps its method",
		transport.ErrInsecureRedirect, first, req.Method)
}

// PINRequiresTLSError is returned when a barrier or ceremony call that
// carries a user PIN would travel over a hop that is not https, the
// endpoint itself or a redirect. Nothing is sent.
type PINRequiresTLSError struct{}

func (e *PINRequiresTLSError) Error() string {
	return "mcp transport: a barrier PIN is sent only over TLS; this connection is not TLS"
}

// PINForeignHostError is returned when such a call is redirected to a host
// other than the configured endpoint's. Nothing is sent to that host.
type PINForeignHostError struct {
	Host string
}

func (e *PINForeignHostError) Error() string {
	return "mcp transport: refusing to send a barrier PIN to " + e.Host + ", which is not the configured host"
}

// pinRedirectPolicy wraps next, the client's redirect policy, so that a
// redirect it refuses with transport.ErrInsecureRedirect also carries the
// typed error the PIN guards return for that hop: the policy runs before the
// round trippers, which therefore never see it. host is the configured host.
// Any other result of next is returned unchanged, and a refusal stays one.
func pinRedirectPolicy(next func(*http.Request, []*http.Request) error, host string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		err := next(req, via)
		if err == nil || !errors.Is(err, transport.ErrInsecureRedirect) {
			return err
		}
		if typed := pinRedirectError(req, host); typed != nil {
			return fmt.Errorf("%w: %w", err, typed)
		}
		return err
	}
}

// pinRedirectError returns the typed PIN error for a refused redirect, or nil
// when the call carries no PIN or the redirect is https on host.
func pinRedirectError(req *http.Request, host string) error {
	plaintext := req.URL.Scheme != "https"
	if !plaintext && req.URL.Host == host {
		return nil
	}
	if pinHopGuarded(req.Context()) {
		if plaintext {
			return &PINRequiresTLSError{}
		}
		return &PINForeignHostError{Host: req.URL.Host}
	}
	pin, bound, err := qrdbtransport.SOPINFromContext(req.Context())
	clear(pin)
	if err != nil || !bound {
		return nil
	}
	if plaintext {
		return &qrdbtransport.SOPINRequiresTLSError{Transport: "mcp"}
	}
	return &qrdbtransport.SOPINForeignHostError{Transport: "mcp", Host: req.URL.Host}
}

// pinHopRoundTripper refuses a request whose context carries the pinHopKey
// marker on any hop that is not https or names a host other than host.
// A request whose context carries the dekHopKey marker is held to the tenant
// DEK rules of checkDEKHop first, and one marked objectHopKey to endpoint's
// origin (nil refuses it). Other requests pass through unchanged.
type pinHopRoundTripper struct {
	base     http.RoundTripper
	host     string
	endpoint *url.URL
}

func (rt *pinHopRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if mark, ok := dekHopGuard(req.Context()); ok {
		if hopErr := checkDEKHop(req, rt.host, mark); hopErr != nil {
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, hopErr
		}
	}
	if hopErr := checkObjectHop(req, rt.endpoint); hopErr != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, hopErr
	}
	if !pinHopGuarded(req.Context()) {
		resp, err := rt.base.RoundTrip(req)
		if resp != nil && objectHopGuarded(req.Context()) {
			// A supplied RoundTripper may leave it unset; checkObjectHop
			// reads it on the next hop.
			resp.Request = req
		}
		return resp, err
	}
	if req.URL.Scheme != "https" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &PINRequiresTLSError{}
	}
	if req.URL.Host != rt.host {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &PINForeignHostError{Host: req.URL.Host}
	}
	return rt.base.RoundTrip(req)
}
