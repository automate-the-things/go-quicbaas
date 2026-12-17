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

// withCallerGrantDecided returns ctx with resource:action recorded as already
// granted to the caller, so a later RequireCallerGrant for it in the same
// operation does not ask the decider again. Every other permission is still
// decided by the decider bound in ctx, failing closed when none is bound.
func withCallerGrantDecided(ctx context.Context, resource, action string) context.Context {
	decide, _ := ctx.Value(callerGrantDeciderKey{}).(CallerGrantDecider)
	return context.WithValue(ctx, callerGrantDeciderKey{}, CallerGrantDecider(func(ctx context.Context, r, a string) error {
		if r == resource && a == action {
			return nil
		}
		if decide == nil {
			return &CallerGrantUndecidableError{Permission: r + ":" + a}
		}
		return decide(ctx, r, a)
	}))
}
