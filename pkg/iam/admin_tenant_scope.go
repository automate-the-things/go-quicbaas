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

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// adminCallerScope is the tenant an AdminManager verb is confined to
// (#2861, #2745). Admin assignments are control-plane records, so a
// system-tenant caller reaches every one of them (unconfined is true). Any
// other caller reaches only the assignments that lie wholly inside its own
// tenant. A context that binds no tenant is refused: an empty caller tenant
// is never read as the system tenant (row multi-tenancy, #1656).
func adminCallerScope(ctx context.Context, op string) (tenantID string, unconfined bool, err error) {
	tenantID, err = tenantctx.FromContext(ctx, op)
	if err != nil {
		return "", false, err
	}
	return tenantID, tenantctx.IsSystem(tenantID), nil
}

// assignmentWithinTenant reports whether every tenant the assignment applies
// to is tenantID. An assignment with empty TenantIDs is system-tenant scope
// (#357), so it is never inside a customer tenant; one that also names
// another tenant is not either, since reading it would disclose that grant.
func assignmentWithinTenant(assignment *AdminAssignment, tenantID string) bool {
	if assignment == nil || len(assignment.TenantIDs) == 0 {
		return false
	}
	for _, tid := range assignment.TenantIDs {
		if tid != tenantID {
			return false
		}
	}
	return true
}

// requireTenantIDsWithin refuses a write that would make an assignment reach
// outside the caller's tenant. Empty TenantIDs is system-tenant scope, which
// a tenant caller may not grant; every named tenant must be the caller's.
func requireTenantIDsWithin(ctx context.Context, op string, tenantIDs []string) error {
	if len(tenantIDs) == 0 {
		_, err := tenantctx.Target(ctx, op, SystemTenantID)
		return err
	}
	for _, tid := range tenantIDs {
		if _, err := tenantctx.Target(ctx, op, tid); err != nil {
			return err
		}
	}
	return nil
}

// visibleAssignment returns assignment when the caller may see it and
// ErrAdminAssignmentNotFound otherwise, so a tenant caller cannot tell a
// foreign assignment from a missing one.
func visibleAssignment(assignment *AdminAssignment, caller string, unconfined bool) (*AdminAssignment, error) {
	if unconfined || assignmentWithinTenant(assignment, caller) {
		return assignment, nil
	}
	return nil, ErrAdminAssignmentNotFound
}

// visibleSession returns session when the caller may see it and
// ErrImpersonationSessionNotFound otherwise. An impersonation session lives
// in the one tenant it impersonates into (#2745).
func visibleSession(session *ImpersonationSession, caller string, unconfined bool) (*ImpersonationSession, error) {
	if unconfined || (session != nil && session.TenantID == caller) {
		return session, nil
	}
	return nil, ErrImpersonationSessionNotFound
}

// sessionsInTenant keeps the sessions the caller may see.
func sessionsInTenant(sessions []*ImpersonationSession, caller string, unconfined bool) []*ImpersonationSession {
	if unconfined {
		return sessions
	}
	kept := make([]*ImpersonationSession, 0, len(sessions))
	for _, s := range sessions {
		if s != nil && s.TenantID == caller {
			kept = append(kept, s)
		}
	}
	return kept
}
