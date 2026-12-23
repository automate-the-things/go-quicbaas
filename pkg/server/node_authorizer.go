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
	"slices"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	qrdbmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// nodeAuthorizerCapture returns the qrdbnode.WithAuthorizerWrapper option
// that records the embedded node's composed RBAC[+ABAC] authorizer — the ONE
// instance qrdb's transports and its REST middleware decide every
// registration-site permission with. The composed authorizer is wrapped in
// quicbaaspermission.SecurityOfficerGate, so a permission SPEC gives to the
// system Security Officer alone (shared_state:write, #3156) is refused to
// every other holder, the system Owner included (go-qrdb builds Owner from
// every registered permission). Every other decision is the node's, unchanged.
// For a permission only the Security Officer holds, the role comes from the
// user record the verified uid names (currentRoleIdentity), because go-qrdb
// resolves roles by username and a login token's sub may be the account ID.
//
// The recorded authorizer is the qrdb seam that takes a full qrdbsdk.Identity,
// ScopePermissions included. node.Client().RBAC() reaches the same instance
// but through transport.Identity, which has no ScopePermissions, so a
// platform app token whose authority is only its scp claim would be refused
// there (go-quicbaas#990).
func (s *Server) nodeAuthorizerCapture() qrdbnode.NodeOption {
	return qrdbnode.WithAuthorizerWrapper(func(inner qrdbsdk.Authorizer) qrdbsdk.Authorizer {
		gated := quicbaaspermission.SecurityOfficerGate(inner, s.currentRoleIdentity)
		if gated != nil {
			s.nodeAuthorizer.Store(&gated)
		}
		return gated
	})
}

// currentRoleIdentity returns a copy of identity with the roles and role
// bindings the user record its verified uid names holds now; the record
// replaces the presented roles. A nil identity, or one without a uid (a
// certificate identity, which go-qrdb already gave its stored roles, or a
// service or app token, which holds no role), is returned unchanged. A uid
// that names no user gives no roles. A store that cannot be reached refuses
// the call as unavailable. identity is never mutated.
func (s *Server) currentRoleIdentity(ctx context.Context, identity *qrdbsdk.Identity) (*qrdbsdk.Identity, error) {
	if identity == nil {
		return identity, nil
	}
	uid := auth.SubjectFromIdentity(identity).UserID
	if uid == 0 {
		return identity, nil
	}
	accessor, ok := s.quicBaaSServiceRef().(identityStoreAccessor)
	if !ok {
		return nil, &qrdbmw.StoreUnavailableError{Err: errGRPCIdentityStoreUnavailable}
	}
	store, err := accessor.GetIdentityStore(ctx)
	if err != nil {
		return nil, &qrdbmw.StoreUnavailableError{Err: err}
	}
	if store == nil {
		return nil, &qrdbmw.StoreUnavailableError{Err: errGRPCIdentityStoreUnavailable}
	}
	user, err := store.GetUser(ctx, identity.TenantID, uid)
	cp := *identity
	cp.Roles = nil
	cp.RoleBindings = nil
	if err != nil {
		if iam.IsUserNotFound(err) {
			return &cp, nil
		}
		return nil, &qrdbmw.StoreUnavailableError{Err: err}
	}
	if user == nil {
		return nil, &qrdbmw.StoreUnavailableError{Err: errGRPCIdentityStoreUnavailable}
	}
	cp.Roles = slices.Clone(user.Roles)
	if len(user.RoleBindings) > 0 {
		cp.RoleBindings = make([]qrdbauth.RoleBinding, 0, len(user.RoleBindings))
		for _, b := range user.RoleBindings {
			cp.RoleBindings = append(cp.RoleBindings, qrdbauth.RoleBinding{RoleID: b.RoleID, TenantID: b.TenantID})
		}
	}
	return &cp, nil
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
