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

package iam

import "context"

// CallerGrantDecider decides whether the caller of the current request holds
// resource:action. It returns nil when the caller holds it and an error when
// the caller does not or the decision cannot be made.
//
// A manager operation whose further grant depends on stored state the
// request alone does not show asks the decider bound in its context. A
// transport that authorizes its callers binds one per request with
// WithCallerGrantDecider, deciding with the same identity and authorizer as
// the request's own permission.
type CallerGrantDecider func(ctx context.Context, resource, action string) error

type callerGrantDeciderKey struct{}

// WithCallerGrantDecider binds decide to ctx for the manager operations the
// request reaches. A nil decide binds nothing, so those operations refuse
// any further grant they need.
func WithCallerGrantDecider(ctx context.Context, decide CallerGrantDecider) context.Context {
	if decide == nil {
		return ctx
	}
	return context.WithValue(ctx, callerGrantDeciderKey{}, decide)
}

// WithInProcessCaller marks ctx as a call made by the host process itself
// through the embedded SDK transport, which is not an authorization
// boundary: every further grant a manager operation asks for is held. Only
// that transport binds it. A network transport binds WithCallerGrantDecider
// instead, and a context with neither is refused.
func WithInProcessCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerGrantDeciderKey{}, CallerGrantDecider(holdsEveryGrant))
}

// holdsEveryGrant is the decider of an in-process caller.
func holdsEveryGrant(context.Context, string, string) error { return nil }

// CallerGrantUndecidableError reports that a further permission was needed
// for the caller but the context carries no decider for it.
type CallerGrantUndecidableError struct {
	Permission string
}

func (e *CallerGrantUndecidableError) Error() string {
	return "cannot decide permission " + e.Permission + " for this caller"
}

// RequireCallerGrant decides resource:action for the caller with the decider
// bound in ctx. It fails closed: with no decider bound it returns a
// *CallerGrantUndecidableError.
func RequireCallerGrant(ctx context.Context, resource, action string) error {
	decide, ok := ctx.Value(callerGrantDeciderKey{}).(CallerGrantDecider)
	if !ok || decide == nil {
		return &CallerGrantUndecidableError{Permission: resource + ":" + action}
	}
	return decide(ctx, resource, action)
}
