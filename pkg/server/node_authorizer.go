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

package server

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
)

// nodeAuthorizerCapture returns the qrdbnode.WithAuthorizerWrapper option
// that decorates the embedded node's composed RBAC[+ABAC] authorizer — the
// ONE instance qrdb's transports and its REST middleware decide every
// registration-site permission with — and records the result. There are two
// decorations. securityOfficerOnlyAuthorizer: a permission reserved for the
// Security Officer (shared_state:manage, #1656) also needs the system
// Security Officer role. tokenAttributesAuthorizer: a platform token is decided
// with an attribute map that is never empty, and a service token without what a
// user record gave it. Every decision is otherwise the
// node's.
//
// The recorded authorizer is the qrdb seam that takes a full qrdbsdk.Identity,
// ScopePermissions included. node.Client().RBAC() reaches the same instance
// but through transport.Identity, which has no ScopePermissions, so a
// platform app token whose authority is only its scp claim would be refused
// there (go-quicbaas#990).
func (s *Server) nodeAuthorizerCapture() qrdbnode.NodeOption {
	return qrdbnode.WithAuthorizerWrapper(func(inner qrdbsdk.Authorizer) qrdbsdk.Authorizer {
		if inner == nil {
			return nil
		}
		var wrapped qrdbsdk.Authorizer = &securityOfficerOnlyAuthorizer{
			inner: &tokenAttributesAuthorizer{inner: inner},
			roles: s.securityOfficerRoleResolver,
		}
		s.nodeAuthorizer.Store(&wrapped)
		return wrapped
	})
}

// tokenAttributesAuthorizer asks inner about a platform-token caller with
// auth.WithTokenAttributes, so a policy on a missing user attribute applies to
// a user without attributes and to a service. qrdb's REST middleware replaces
// the attributes the authenticator set with those of the stored user, which
// leaves none for such a caller.
//
// That middleware finds the user by name, and a service's client ID can also be
// a username. A service token names no user, so inner is asked about it without
// the roles, role bindings and attributes of any: what a service may do is its
// token's scope grants and the policies that select it. Any other identity is
// passed on unchanged.
type tokenAttributesAuthorizer struct {
	inner qrdbsdk.Authorizer
}

var _ qrdbsdk.Authorizer = (*tokenAttributesAuthorizer)(nil)

// Authorize implements qrdbsdk.Authorizer.
func (a *tokenAttributesAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	switch {
	case auth.IsUnboundTokenSubject(identity):
		identity = auth.WithTokenAttributes(identity, nil)
		identity.Roles, identity.RoleBindings = nil, nil
	case auth.IsTokenSubject(identity):
		identity = auth.WithTokenAttributes(identity, identity.Attributes)
	}
	return a.inner.Authorize(ctx, identity, resource, action)
}

// capturedNodeAuthorizer returns the node authorizer recorded by
// nodeAuthorizerCapture, or nil before the node has been built (or when it
// was built without a role service, in which case qrdb composes none).
func (s *Server) capturedNodeAuthorizer() qrdbsdk.Authorizer {
	p := s.nodeAuthorizer.Load()
	if p == nil {
		return nil
	}
	return *p
}
