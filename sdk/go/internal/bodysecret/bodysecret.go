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

// Package bodysecret marks a request that carries a secret in its body or
// its URL rather than in a credential header: a refresh token, a one-time
// code, an invite token, a passkey assertion, an unseal share. The SDK's
// shared credential policy (transport.CredentialRedirectPolicy and
// transport.PlaintextCredentialGuard) treats a marked request as it treats
// one with a credential header.
//
// The mark lives in the request's context. net/http gives every redirect hop
// the first request's context, so the mark holds for the whole chain. The
// package is internal: the SDK gains no public API.
package bodysecret

import (
	"context"
	"errors"
	"net/url"
)

// key is the private context key of the mark.
type key struct{}

// With returns a copy of ctx that marks a request built from it as carrying
// a secret in its body or URL.
func With(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, true)
}

// Marked reports whether ctx carries the mark With sets.
func Marked(ctx context.Context) bool {
	v, _ := ctx.Value(key{}).(bool)
	return v
}

// Origin returns u's scheme and host as scheme://host: no userinfo, path,
// query or fragment, any of which can hold a secret.
func Origin(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// SanitizeError returns the error of a request sent with ctx in a form that
// does not name the request's URL past its origin. When ctx is marked and
// err is, or wraps, a *url.Error, it returns a new *url.Error with the same
// Op and Err whose URL is cut to its Origin, or is empty when it does not
// parse. Any other err is returned as is. It never changes err itself.
func SanitizeError(ctx context.Context, err error) error {
	var urlErr *url.Error
	if !Marked(ctx) || !errors.As(err, &urlErr) {
		return err
	}
	origin := ""
	if u, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		origin = Origin(u)
	}
	return &url.Error{Op: urlErr.Op, URL: origin, Err: urlErr.Err}
}
