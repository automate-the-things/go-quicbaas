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

import "context"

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
