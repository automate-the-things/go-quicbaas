//go:build rest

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

package rest

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// routePermission is the registration-site permission of the route a request
// was bound for (BindRoute). urlTenant authorizes it once more, in the URL's
// tenant, before a system caller acts there (go-quicbaas#2212).
type routePermission struct{ resource, action string }

type routePermissionKey struct{}

// withRoutePermission returns ctx carrying the route's permission. A route
// with no permission (public or identity-gated) carries none.
func withRoutePermission(ctx context.Context, resource, action string) context.Context {
	if resource == "" || action == "" {
		return ctx
	}
	return context.WithValue(ctx, routePermissionKey{}, routePermission{resource: resource, action: action})
}

// routePermissionFromContext returns the route's permission carried by ctx,
// and false when the request was bound for a route with none.
func routePermissionFromContext(ctx context.Context) (routePermission, bool) {
	perm, ok := ctx.Value(routePermissionKey{}).(routePermission)
	return perm, ok
}

// urlTenant resolves the tenant a request names in its URL parameter param,
// for the REST IAM routes. The parameter is caller-supplied, so it is
// honoured only as tenantctx.AdminTarget allows: a tenant caller names its
// own tenant, the system admin acts in the tenant the URL names
// (go-quicbaas#2212), and a request with no tenant bound is refused
// (go-quicbaas#1150). A system admin that names another tenant acts there
// only after authorizeTenantLift allowed the route's own permission in that
// tenant; a caller acting in its own tenant gets no second decision. On
// success it returns the context with the resolved tenant bound, and also
// binds it into r. The caller must use the returned context for every
// downstream call: a ctx it captured from r.Context() before this call still
// carries the unresolved caller. On refusal it answers 403 through
// handleServiceError, or as authorizeTenantLift answers, returns ok=false
// and leaves r's context unresolved.
func (s *Server) urlTenant(w http.ResponseWriter, r *http.Request, op, param string) (context.Context, string, bool) {
	ctx, tenantID, err := tenantctx.AdminTarget(r.Context(), op, chi.URLParam(r, param))
	if err != nil {
		s.handleServiceError(w, r, err)
		return nil, "", false
	}
	callerTenant, err := tenantctx.FromContext(r.Context(), op)
	if err != nil {
		s.handleServiceError(w, r, err)
		return nil, "", false
	}
	if tenantID != callerTenant && !s.authorizeTenantLift(w, r, tenantID) {
		return nil, "", false
	}
	*r = *r.WithContext(ctx)
	return ctx, tenantID, true
}

// urlTenantData is urlTenant for the routes that serve a tenant's own data:
// its users and their records (profile, roles, GDPR, MFA, sessions, WebAuthn
// credentials, federation links). The system principal manages tenants, it
// does not read their data: a read (GET or HEAD) resolves through
// tenantctx.DataTarget, so a system caller that names another tenant is
// refused 403 while a tenant caller still reads its own tenant. A write
// resolves exactly as urlTenant does, so the system admin still enrolls a
// tenant's users and binds their roles in the tenant the URL names. Its
// results are urlTenant's.
func (s *Server) urlTenantData(w http.ResponseWriter, r *http.Request, op, param string) (context.Context, string, bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return s.urlTenant(w, r, op, param)
	}
	ctx, tenantID, err := tenantctx.DataTarget(r.Context(), op, chi.URLParam(r, param))
	if err != nil {
		s.handleServiceError(w, r, err)
		return nil, "", false
	}
	*r = *r.WithContext(ctx)
	return ctx, tenantID, true
}

// authorizeTenantLift renders the route's own permission once more, in the
// tenant the URL names, before a system caller acts there
// (go-quicbaas#2212). go-qrdb authorized the route against the caller's own
// tenant at the registration site; the URL's tenant has not decided yet, and
// its deny policies must apply. The identity is the request's own,
// unchanged: only the target tenant bound for the decision differs. It fails
// closed: a request that carries no route permission is refused 403, no
// wired authorizer answers 503 and no authenticated identity answers 401. On
// refusal it writes the response and returns false.
func (s *Server) authorizeTenantLift(w http.ResponseWriter, r *http.Request, tenantID string) bool {
	perm, ok := routePermissionFromContext(r.Context())
	if !ok {
		RespondError(w, r, http.StatusForbidden, &ForbiddenError{
			Reason: "the route carries no permission to authorize in the requested tenant",
		})
		return false
	}
	return s.authorizePermissionInTenant(w, r, tenantID, perm.resource, perm.action)
}

// authorizePermissionInTenant renders resource:action for the request's
// authenticated identity in tenantID through the node's RBAC authorizer. It
// fails closed: no authorizer wired answers 503, no identity 401, and a
// denial 403. It reports whether the request may proceed; on false the
// response has been written.
func (s *Server) authorizePermissionInTenant(w http.ResponseWriter, r *http.Request, tenantID, resource, action string) bool {
	var authz qrdbsdk.Authorizer
	if s != nil {
		authz = s.barrierScopeAuthorizer()
	}
	if authz == nil {
		RespondError(w, r, http.StatusServiceUnavailable,
			&BarrierScopeAuthorizerUnavailableError{Reason: "not configured"})
		return false
	}
	identity := qrdbsdk.IdentityFromContext(r.Context())
	if identity == nil {
		RespondError(w, r, http.StatusUnauthorized, &UnauthorizedError{Message: "authentication required"})
		return false
	}

	ctx := qrdbsdk.ContextWithTenant(r.Context(), tenantID)
	if err := authz.Authorize(ctx, identity, resource, action); err != nil {
		var unavailable *BarrierScopeAuthorizerUnavailableError
		if errors.As(err, &unavailable) {
			RespondError(w, r, http.StatusServiceUnavailable, unavailable)
			return false
		}
		RespondError(w, r, http.StatusForbidden, &ForbiddenError{
			Reason: resource + ":" + action + " is required in the requested tenant",
		})
		return false
	}
	return true
}

// tenantGrantDecider returns the iam.CallerGrantDecider a manager operation
// uses to decide a further permission for the request's authenticated
// identity in tenantID, through the node's RBAC authorizer. It writes no
// response and fails closed as authorizePermissionInTenant does: it returns
// a *BarrierScopeAuthorizerUnavailableError with no authorizer wired, an
// *UnauthorizedError with no identity and a *ForbiddenError on a denial.
// respondGrantDecisionError answers them.
func (s *Server) tenantGrantDecider(tenantID string) iam.CallerGrantDecider {
	return func(ctx context.Context, resource, action string) error {
		var authz qrdbsdk.Authorizer
		if s != nil {
			authz = s.barrierScopeAuthorizer()
		}
		if authz == nil {
			return &BarrierScopeAuthorizerUnavailableError{Reason: "not configured"}
		}
		identity := qrdbsdk.IdentityFromContext(ctx)
		if identity == nil {
			return &UnauthorizedError{Message: "authentication required"}
		}
		if err := authz.Authorize(qrdbsdk.ContextWithTenant(ctx, tenantID), identity, resource, action); err != nil {
			var unavailable *BarrierScopeAuthorizerUnavailableError
			if errors.As(err, &unavailable) {
				return unavailable
			}
			return &ForbiddenError{Reason: resource + ":" + action + " is required in the requested tenant"}
		}
		return nil
	}
}

// respondGrantDecisionError answers err from a manager operation that
// decided a further permission with tenantGrantDecider: 503 when no
// authorizer could decide it, 401 when the request carries no identity, and
// the service error mapping otherwise (a refused grant is a 403).
func (s *Server) respondGrantDecisionError(w http.ResponseWriter, r *http.Request, err error) {
	var unavailable *BarrierScopeAuthorizerUnavailableError
	if errors.As(err, &unavailable) {
		RespondError(w, r, http.StatusServiceUnavailable, unavailable)
		return
	}
	var unauthenticated *UnauthorizedError
	if errors.As(err, &unauthenticated) {
		RespondError(w, r, http.StatusUnauthorized, unauthenticated)
		return
	}
	s.handleServiceError(w, r, err)
}
<<<<<<< HEAD

// authorizeRoleCeiling refuses a role write whose permission set exceeds what
// the caller holds in tenantID (#2866). It runs iam.CheckRoleCeiling, the one
// check every transport shares, deciding each permission with the caller's
// own identity bound to tenantID, so a system administrator acting for a
// tenant is bounded by its own grants there. An empty set asks nothing. No
// authorizer answers 503, no identity 401, a refusal 403 that names no
// permission. It returns false once it has answered.
func (s *Server) authorizeRoleCeiling(w http.ResponseWriter, r *http.Request, tenantID string, permissions []string) bool {
	empty := true
	for _, p := range permissions {
		if strings.TrimSpace(p) != "" {
			empty = false
			break
		}
	}
	if empty {
		return true
	}

	var authz qrdbsdk.Authorizer
	if s != nil {
		authz = s.barrierScopeAuthorizer()
	}
	if authz == nil {
		RespondError(w, r, http.StatusServiceUnavailable,
			&BarrierScopeAuthorizerUnavailableError{Reason: "not configured"})
		return false
	}
	identity := qrdbsdk.IdentityFromContext(r.Context())
	if identity == nil {
		RespondError(w, r, http.StatusUnauthorized, &UnauthorizedError{Message: "authentication required"})
		return false
	}

	ctx := qrdbsdk.ContextWithTenant(r.Context(), tenantID)
	err := iam.CheckRoleCeiling(permissions, func(resource, action string) error {
		return authz.Authorize(ctx, identity, resource, action)
	})
	if err == nil {
		return true
	}
	var unavailable *BarrierScopeAuthorizerUnavailableError
	if errors.As(err, &unavailable) {
		RespondError(w, r, http.StatusServiceUnavailable, unavailable)
		return false
	}
	RespondError(w, r, http.StatusForbidden, &ForbiddenError{
		Reason: "the role grants permissions the caller does not hold in the requested tenant",
	})
	return false
}

// authorizeRoleIDsCeiling bounds binding the roles roleIDs names by the
// caller's grants in tenantID: it gathers every named role's permissions and
// runs authorizeRoleCeiling once. A role that does not exist is refused as not
// found before any decision is asked, and nothing is written. Every lookup
// error, not found included, is answered through handleServiceError.
func (s *Server) authorizeRoleIDsCeiling(ctx context.Context, w http.ResponseWriter, r *http.Request, store *iam.IdentityStore, tenantID string, roleIDs []string) bool {
	var permissions []string
	for _, id := range roleIDs {
		role, err := store.GetRole(ctx, tenantID, id)
		if err != nil {
			s.handleServiceError(w, r, err)
			return false
		}
		if role != nil {
			permissions = append(permissions, role.Permissions...)
		}
	}
	return s.authorizeRoleCeiling(w, r, tenantID, permissions)
}
=======
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
