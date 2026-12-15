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

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Tenant scope of delegated administration (#2745).
//
// Admin assignments and impersonation sessions are control-plane records: an
// assignment names the tenants it governs (TenantIDs; none means the system
// scope, #357) and a session names the tenant it acts in. The REST, gRPC and
// MCP handlers call the functions below before they reach the AdminManager,
// so a caller of one tenant can neither read nor write a record that reaches
// another tenant. Naming another tenant answers ErrForbidden; an existing
// record of another tenant answers not-found. A system-tenant caller
// administers every tenant. A context with no tenant bound is refused
// (tenantctx.FromContext): an unknown caller tenant is never read as system
// reach.

// adminScopeDenied is the refusal for a request naming a tenant outside the
// caller's.
// It carries errors.ErrForbidden, which every transport maps to 403 /
// PermissionDenied.
func adminScopeDenied(op, callerTenant, targetTenant string) error {
	return &dberrors.QBError{Code: dberrors.ErrForbidden, Op: op, Err: &tenantctx.CrossTenantError{
		Operation:    op,
		CallerTenant: callerTenant,
		TargetTenant: targetTenant,
	}}
}

// adminCallerTenant returns the caller's tenant and whether it is the system
// tenant. A context with no tenant bound is refused.
func adminCallerTenant(ctx context.Context, op string) (string, bool, error) {
	caller, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return "", false, err
	}
	return caller, tenantctx.IsSystem(caller), nil
}

// AuthorizeAdminAssignmentTenants checks that the caller may administer an
// admin assignment governing tenantIDs. A system caller may name any. A tenant
// caller may name only its own tenant, and at least that: an assignment with
// no tenants is a system-scope grant (#357), which only the system may make.
func AuthorizeAdminAssignmentTenants(ctx context.Context, op string, tenantIDs []string) error {
	caller, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return err
	}
	if system {
		return nil
	}
	if len(tenantIDs) == 0 {
		return adminScopeDenied(op, caller, tenantctx.SystemTenantID)
	}
	for _, tenantID := range tenantIDs {
		if tenantID != caller {
			return adminScopeDenied(op, caller, tenantID)
		}
	}
	return nil
}

// AuthorizeAdminAssignmentRole checks that the caller may grant role in an
// admin assignment. super_admin carries the full administrative permission
// set, tenant lifecycle included, so only the system may grant it; a tenant
// caller naming it is refused with ErrForbidden, even for an assignment
// confined to its own tenant. Every other role is left to the tenant check
// (AuthorizeAdminAssignmentTenants). A context with no tenant bound is
// refused.
func AuthorizeAdminAssignmentRole(ctx context.Context, op string, role AdminRole) error {
	caller, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return err
	}
	if system || role != AdminRoleSuperAdmin {
		return nil
	}
	return adminScopeDenied(op, caller, tenantctx.SystemTenantID)
}

// AuthorizeAdminAssignment checks that the caller may read or change an
// existing assignment: every tenant it governs is the caller's own, or the
// caller is the system. An assignment that reaches another tenant, or the
// system scope, answers ErrAdminAssignmentNotFound, as the AdminManager's
// caller-scoped methods do, so its existence is not disclosed. A nil
// assignment is refused.
func AuthorizeAdminAssignment(ctx context.Context, op string, assignment *AdminAssignment) error {
	if assignment == nil {
		return api.NewRequiredFieldError("admin assignment")
	}
	caller, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return err
	}
	if system {
		return nil
	}
	if len(assignment.TenantIDs) == 0 {
		return ErrAdminAssignmentNotFound
	}
	for _, tenantID := range assignment.TenantIDs {
		if tenantID != caller {
			return ErrAdminAssignmentNotFound
		}
	}
	return nil
}

// ScopeAdminAssignmentList confines a listing to the caller's tenant. A system
// caller's filter is kept as given. A tenant caller's filter may name only its
// own tenant, and an omitted one means its own tenant.
func ScopeAdminAssignmentList(ctx context.Context, op string, opts ListAdminAssignmentsOptions) (ListAdminAssignmentsOptions, error) {
	_, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return opts, err
	}
	if system {
		return opts, nil
	}
	tenantID, err := tenantctx.Target(ctx, op, opts.TenantID)
	if err != nil {
		return opts, err
	}
	opts.TenantID = tenantID
	return opts, nil
}

// FilterAdminAssignments keeps the assignments the caller may read
// (AuthorizeAdminAssignment). A tenant filter matches an assignment that also
// governs other tenants, so a tenant caller's listing is filtered again here.
func FilterAdminAssignments(ctx context.Context, op string, assignments []*AdminAssignment) ([]*AdminAssignment, error) {
	if _, _, err := adminCallerTenant(ctx, op); err != nil {
		return nil, err
	}
	kept := make([]*AdminAssignment, 0, len(assignments))
	for _, assignment := range assignments {
		if assignment == nil {
			continue
		}
		if AuthorizeAdminAssignment(ctx, op, assignment) == nil {
			kept = append(kept, assignment)
		}
	}
	return kept, nil
}

// ScopeAdminTenant resolves the tenant an admin permission check or an
// impersonation start names. A system caller's tenant is kept as given; a
// tenant caller may name only its own tenant, and an omitted one means its
// own tenant (tenantctx.Target).
func ScopeAdminTenant(ctx context.Context, op, requested string) (string, error) {
	_, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return "", err
	}
	if system {
		return requested, nil
	}
	return tenantctx.Target(ctx, op, requested)
}

// AuthorizeImpersonationSession checks that the caller may read or end an
// impersonation session: it acts in the caller's tenant, or the caller is the
// system. Another tenant's session answers ErrImpersonationSessionNotFound,
// as the AdminManager does, so its existence is not disclosed. A nil session
// is refused.
func AuthorizeImpersonationSession(ctx context.Context, op string, session *ImpersonationSession) error {
	if session == nil {
		return api.NewRequiredFieldError("impersonation session")
	}
	caller, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return err
	}
	if system || session.TenantID == caller {
		return nil
	}
	return ErrImpersonationSessionNotFound
}

// FilterImpersonationSessions keeps the sessions the caller may read
// (AuthorizeImpersonationSession).
func FilterImpersonationSessions(ctx context.Context, op string, sessions []*ImpersonationSession) ([]*ImpersonationSession, error) {
	if _, _, err := adminCallerTenant(ctx, op); err != nil {
		return nil, err
	}
	kept := make([]*ImpersonationSession, 0, len(sessions))
	for _, session := range sessions {
		if session == nil {
			continue
		}
		if AuthorizeImpersonationSession(ctx, op, session) == nil {
			kept = append(kept, session)
		}
	}
	return kept, nil
}
