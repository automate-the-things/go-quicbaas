//go:build rest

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

package rest

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// requireSubject extracts the canonical authenticated principal that the
// authz middleware chain injects via injectPrincipal ->
// auth.SubjectIntoContext. It is the single identity source for handlers on
// the hardened surface; handlers must never derive identity from query
// parameters or ad-hoc context keys. When no authenticated Subject is
// present it writes a 401 response and returns ok == false.
func requireSubject(w http.ResponseWriter, r *http.Request) (interfaces.Subject, bool) {
	subject, ok := auth.SubjectFromContext(r.Context())
	if !ok || !subject.Authenticated || subject.ID == "" {
		RespondIAMError(w, r, http.StatusUnauthorized,
			NewIAMAPIError(ErrUnauthorized, "user not authenticated"))
		return interfaces.Subject{}, false
	}
	return subject, true
}

// requireTenantSubject extracts the authenticated Subject and additionally
// requires it to carry a tenant binding. Tenant-scoped handlers (sessions)
// use it so the tenant always comes from the verified principal, never from
// the request. When the Subject carries no tenant it writes a 400 response
// and returns ok == false.
func requireTenantSubject(w http.ResponseWriter, r *http.Request) (interfaces.Subject, bool) {
	subject, ok := requireSubject(w, r)
	if !ok {
		return interfaces.Subject{}, false
	}
	// A system-tenant principal (empty TenantID or the literal
	// qrdbsdk.SystemTenantID) carries no per-tenant binding at all — it is
	// the structurally privileged platform scope, not an isolated tenant
	// named "system" — so it fails the same "tenant ID is required" gate as
	// an empty TenantID rather than being silently scoped into a
	// tenant/system/ namespace. This is one face of the platform-wide
	// operator-isolation rule stated in iam.ResolveRequestTenant: a
	// system-tenant principal never gains implicit reach into a tenant's
	// data — cross-tenant access exists only behind permissions qrdb
	// registers ScopeCross.
	if qrdbsdk.IsSystemTenant(subject.TenantID) {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return interfaces.Subject{}, false
	}
	return subject, true
}

// requireTenantUserSubject is requireTenantSubject for routes that act on
// the caller's own user record. It also returns the caller's qrdb user id,
// resolved by the service layer (service.CallerAccountResolver) from the
// verified account the credential carried — never by reading the login name
// in subject.ID as a number, since a username may be all digits. A principal
// that names no user account in its tenant gets a 403 and false.
func (s *Server) requireTenantUserSubject(w http.ResponseWriter, r *http.Request) (interfaces.Subject, uint64, bool) {
	subject, ok := requireTenantSubject(w, r)
	if !ok {
		return interfaces.Subject{}, 0, false
	}
	userID, ok := s.resolveCallerAccount(w, r, subject)
	if !ok {
		return interfaces.Subject{}, 0, false
	}
	return subject, userID, true
}

// callerAccountID returns the qrdb account id of the request's authenticated
// caller, in any tenant, the system tenant included. It is the id a handler
// records as the actor of a request, in place of any id the request body or
// query names. No authenticated principal answers 401, a principal that
// names no user account 403. Writes the response and returns false on
// failure.
func (s *Server) callerAccountID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	subject, ok := requireSubject(w, r)
	if !ok {
		return 0, false
	}
	return s.resolveCallerAccount(w, r, subject)
}

// resolveCallerAccount asks the service layer for the qrdb account the
// authenticated caller verified. A caller with no such account gets 403;
// any other failure is reported as the service error it is. Writes the
// response and returns false on failure.
func (s *Server) resolveCallerAccount(w http.ResponseWriter, r *http.Request, subject interfaces.Subject) (uint64, bool) {
	// A service token names no account: its subject may equal a username or
	// email in the tenant, and resolving it would make that user the caller,
	// as self and as the actor an audit event records.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(r.Context())) {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "caller is not a user"))
		return 0, false
	}
	resolver, ok := s.service.(service.CallerAccountResolver)
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "caller account resolution not available"))
		return 0, false
	}
	userID, err := resolver.ResolveCallerAccount(r.Context(), subject)
	if err != nil {
		if service.IsCallerAccountRefused(err) {
			RespondIAMError(w, r, http.StatusForbidden,
				NewIAMAPIError(ErrForbidden, "caller is not a user"))
			return 0, false
		}
		s.handleServiceError(w, r, err)
		return 0, false
	}
	return userID, true
}

// callerAccountFunc yields the authenticated caller's resolved account ID.
// On failure it has already written the response and returns false.
type callerAccountFunc func() (uint64, bool)

// lazyCallerAccount resolves the caller's account only when asked, for
// routes that otherwise act on the subject alone (an agent caller has no
// user account, and must not be refused for lacking one unless it names a
// user_id that only an account could match).
func (s *Server) lazyCallerAccount(w http.ResponseWriter, r *http.Request, subject interfaces.Subject) callerAccountFunc {
	return func() (uint64, bool) { return s.resolveCallerAccount(w, r, subject) }
}

// queryIdentityMatches enforces that explicit user_id / tenant_id query
// parameters, when present, agree with the authenticated principal. The
// parameters are NOT an identity source — direct HTTP callers may still emit
// them on the self-scoped session surface, so silently ignoring a mismatch
// would return the caller's own data under another user's requested identity.
// Cross-user access must use the admin surface
// (/api/v1/tenants/{tenant_id}/users/{user_id}/sessions), which is
// path-scoped and PEP-mapped.
//
// A user_id naming neither the subject ID nor the username may still be the
// caller's own numeric account ID (a username login carries the name, not
// the ID, in the subject). Only then is callerAccount consulted; a failure
// there is never a match, and its response stands. Writes a 403 response
// and returns false on mismatch.
func queryIdentityMatches(w http.ResponseWriter, r *http.Request, subject interfaces.Subject, callerAccount callerAccountFunc) bool {
	if userID := r.URL.Query().Get("user_id"); userID != "" && !subjectUserMatches(subject, userID) {
		matched, ok := callerAccountMatches(userID, callerAccount)
		if !ok {
			return false
		}
		if !matched {
			RespondIAMError(w, r, http.StatusForbidden,
				NewIAMAPIError(ErrForbidden, "user_id parameter does not match authenticated user"))
			return false
		}
	}
	if tenantID := r.URL.Query().Get("tenant_id"); tenantID != "" && tenantID != subject.TenantID {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "tenant_id parameter does not match authenticated tenant"))
		return false
	}
	return true
}

// sessionQueryMatches is the identity check of the caller's own session routes,
// GET and DELETE /api/v1/iam/sessions. Their user_id is an account ID whenever
// it parses as one, and is then compared with the caller's account callerID
// alone: a subject or a username may be the digits of another account's ID.
// Any other user_id is compared with the subject and the username. Writes a
// 403 response and returns false on mismatch.
func sessionQueryMatches(w http.ResponseWriter, r *http.Request, subject interfaces.Subject, callerID uint64) bool {
	query := r.URL.Query()
	if userID := query.Get("user_id"); userID != "" {
		queried, err := parseUserIDParam(userID)
		matched := queried == callerID
		if err != nil {
			matched = subjectUserMatches(subject, userID)
		}
		if !matched {
			RespondIAMError(w, r, http.StatusForbidden,
				NewIAMAPIError(ErrForbidden, "user_id parameter does not match authenticated user"))
			return false
		}
	}
	if tenantID := query.Get("tenant_id"); tenantID != "" && tenantID != subject.TenantID {
		RespondIAMError(w, r, http.StatusForbidden,
			NewIAMAPIError(ErrForbidden, "tenant_id parameter does not match authenticated tenant"))
		return false
	}
	return true
}

// callerAccountMatches reports whether userID is the caller's own numeric
// account ID. A value that is not an account ID cannot match and resolves
// nothing. ok is false when resolution failed and callerAccount has already
// written the response.
func callerAccountMatches(userID string, callerAccount callerAccountFunc) (matched, ok bool) {
	queried, err := parseUserIDParam(userID)
	if err != nil {
		return false, true
	}
	accountID, ok := callerAccount()
	if !ok {
		return false, false
	}
	return queried == accountID, true
}

// subjectUserMatches reports whether an explicit user identifier refers to
// the authenticated principal. The platform mints two first-class
// identifiers for every user — the stable subject ID (the token `sub`, the
// broker's external user ID) and the human-readable username claim — and a
// legitimate caller may self-reference with either representation. Any other
// value names a foreign identity and must be rejected by the caller.
func subjectUserMatches(subject interfaces.Subject, userID string) bool {
	if userID == subject.ID {
		return true
	}
	return subject.Username != "" && userID == subject.Username
}

// requireSelfOrPermissionInTenant admits a caller acting on their own
// account, named in the userIDParam URL parameter, and otherwise requires
// resource:action in tenantID. It narrows routes whose table grant is a user
// permission but whose handler administers another account's credential: the
// tenant-admin grant still applies to cross-user writes. It writes the error
// response and returns false when the caller is refused.
func (s *Server) requireSelfOrPermissionInTenant(w http.ResponseWriter, r *http.Request, tenantID, userIDParam, resource, action string) bool {
	subject, ok := requireSubject(w, r)
	if !ok {
		return false
	}
	// A service token carries no bound user (UserID 0); its subject may still
	// equal a username, so it never takes the self exemption.
	if auth.IsUnboundTokenSubject(qrdbsdk.IdentityFromContext(r.Context())) {
		return s.authorizePermissionInTenant(w, r, tenantID, resource, action)
	}
	userID := chi.URLParam(r, userIDParam)
	// Self holds only through the caller's resolved account ID. The subject's
	// ID or username is no proof: a username may be all digits, so user "105"
	// would otherwise pass as self for the user with ID 105.
	matched, ok := callerAccountMatches(userID, s.lazyCallerAccount(w, r, subject))
	if !ok {
		return false
	}
	if matched {
		return true
	}
	return s.authorizePermissionInTenant(w, r, tenantID, resource, action)
}
