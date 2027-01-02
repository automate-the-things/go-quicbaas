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
	return s.resolveURLTenant(w, r, op, param, s.authorizeTenantLift)
}

// urlTenantAdmin is urlTenant for the administration routes of a tenant: its
// applications, policies and identity providers. A system admin that the
// named tenant denies the route's own permission may still act there under
// the cross-tenant form of that permission, which authorizeTenantAdminLift
// decides in the system tenant. No other route may resolve through it: a
// tenant's users, roles and their records stay with urlTenant and
// urlTenantData, and so does a route whose answer carries a client secret.
// Its results are urlTenant's.
func (s *Server) urlTenantAdmin(w http.ResponseWriter, r *http.Request, op, param string) (context.Context, string, bool) {
	return s.resolveURLTenant(w, r, op, param, s.authorizeTenantAdminLift)
}

// tenantLift decides whether a system caller may act in tenantID, a tenant
// other than its own. On refusal it writes the response and returns false.
type tenantLift func(w http.ResponseWriter, r *http.Request, tenantID string) bool

// resolveURLTenant resolves the tenant of urlTenant and urlTenantAdmin,
// which differ only in lift.
func (s *Server) resolveURLTenant(w http.ResponseWriter, r *http.Request, op, param string, lift tenantLift) (context.Context, string, bool) {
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
	if tenantID != callerTenant && !lift(w, r, tenantID) {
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

// urlTenantDataOut is urlTenantData for the writes whose response carries a
// tenant's secrets or data out of it: generating a user's MFA backup codes,
// requesting a user's data export and creating a session for a user. The
// operator's reach into a tenant is provisioning only, so these resolve
// through tenantctx.DataTarget whatever the method: a system caller that
// names another tenant is refused 403, and the tenant's own admin, under the
// route's users:* grant, acts in its tenant. Its results are urlTenant's.
func (s *Server) urlTenantDataOut(w http.ResponseWriter, r *http.Request, op, param string) (context.Context, string, bool) {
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

// crossTenantActions maps an action on a tenant's administration to its
// cross-tenant form, which counts only in the system tenant. An action with
// no entry (tenants:create) has none.
var crossTenantActions = map[string]string{
	"read":   "read:cross",
	"update": "update:cross",
	"delete": "delete:cross",
}

// authorizeTenantAdminLift is authorizeTenantLift with go-qrdb's rule for a
// tenant's record: when the named tenant denies the route's permission, the
// same identity is allowed if the system tenant grants it the cross-tenant
// form (tenants:read:cross, tenants:update:cross, tenants:delete:cross).
// When that is not granted either, the first refusal is answered. The second
// question follows a denial only: an authorizer that is not available
// answers 503 and a missing identity 401 without it.
func (s *Server) authorizeTenantAdminLift(w http.ResponseWriter, r *http.Request, tenantID string) bool {
	perm, ok := routePermissionFromContext(r.Context())
	cross, hasCross := crossTenantActions[perm.action]
	if !ok || perm.resource != "tenants" || !hasCross {
		return s.authorizeTenantLift(w, r, tenantID)
	}
	err := s.tenantGrantDecider(tenantID)(r.Context(), perm.resource, perm.action)
	if err == nil {
		return true
	}
	var denied *ForbiddenError
	if !errors.As(err, &denied) {
		s.respondGrantDecisionError(w, r, err)
		return false
	}
	err = s.tenantGrantDecider(tenantctx.SystemTenantID)(r.Context(), perm.resource, cross)
	if err == nil {
		return true
	}
	var unavailable *BarrierScopeAuthorizerUnavailableError
	if errors.As(err, &unavailable) {
		RespondError(w, r, http.StatusServiceUnavailable, unavailable)
		return false
	}
	RespondError(w, r, http.StatusForbidden, denied)
	return false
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
