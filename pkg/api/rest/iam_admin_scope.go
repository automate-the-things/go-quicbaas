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

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// adminScope is the tenant the caller of a delegated-admin route acts in.
//
// The delegated-admin records (admin assignments and impersonation sessions)
// are looked up by ID or listed across the platform, so the route grant alone
// does not keep a tenant administrator inside its own tenant. A system-tenant
// caller administers every tenant. Any other caller reaches only a record that
// lies wholly inside its own tenant.
type adminScope struct {
	caller string
}

// adminCallerScope resolves the caller's tenant for op. A request that carries
// no tenant is refused (403) rather than read as unscoped.
func (h *IAMHandler) adminCallerScope(w http.ResponseWriter, r *http.Request, op string) (adminScope, bool) {
	caller, err := tenantctx.FromContext(r.Context(), op)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return adminScope{}, false
	}
	return adminScope{caller: caller}, true
}

// system reports a system-tenant caller, which administers every tenant.
func (s adminScope) system() bool {
	return tenantctx.IsSystem(s.caller)
}

// reachesTenants reports whether a set of assignment tenants lies wholly
// inside the caller's tenant. An empty set is the system tenant's scope
// (AdminAssignment.TenantIDs), so only a system caller reaches it.
func (s adminScope) reachesTenants(tenantIDs []string) bool {
	if s.system() {
		return true
	}
	if s.caller == "" || len(tenantIDs) == 0 {
		return false
	}
	for _, t := range tenantIDs {
		if t != s.caller {
			return false
		}
	}
	return true
}

// reachesTenant reports whether the caller may act in tenantID. An empty
// tenantID is the system tenant's scope.
func (s adminScope) reachesTenant(tenantID string) bool {
	return s.reachesTenants([]string{tenantID})
}

// reachesAssignment reports whether the caller may see or change a.
func (s adminScope) reachesAssignment(a *iam.AdminAssignment) bool {
	return a != nil && s.reachesTenants(a.TenantIDs)
}

// reachesSession reports whether the caller may see or end sess.
func (s adminScope) reachesSession(sess *iam.ImpersonationSession) bool {
	return sess != nil && s.reachesTenant(sess.TenantID)
}

// assignments keeps the assignments the caller may see.
func (s adminScope) assignments(in []*iam.AdminAssignment) []*iam.AdminAssignment {
	if s.system() {
		return in
	}
	out := make([]*iam.AdminAssignment, 0, len(in))
	for _, a := range in {
		if s.reachesAssignment(a) {
			out = append(out, a)
		}
	}
	return out
}

// sessions keeps the impersonation sessions the caller may see.
func (s adminScope) sessions(in []*iam.ImpersonationSession) []*iam.ImpersonationSession {
	if s.system() {
		return in
	}
	out := make([]*iam.ImpersonationSession, 0, len(in))
	for _, sess := range in {
		if s.reachesSession(sess) {
			out = append(out, sess)
		}
	}
	return out
}

// respondAdminOutOfScope answers a write naming a tenant outside the caller's
// own: 403, the answer every transport gives a cross-tenant target.
func respondAdminOutOfScope(w http.ResponseWriter, r *http.Request) {
	RespondIAMError(w, r, http.StatusForbidden,
		NewIAMAPIError(ErrForbidden, "the request names a tenant outside the caller's own"))
}

// respondAdminNotFound answers a lookup of a record outside the caller's
// tenant exactly as a missing one, so its existence is not disclosed.
func respondAdminNotFound(w http.ResponseWriter, r *http.Request, what string) {
	RespondIAMError(w, r, http.StatusNotFound,
		NewIAMAPIError(ErrNotFound, what+" not found"))
}
