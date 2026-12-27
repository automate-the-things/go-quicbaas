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

// tenantGrantableAdminRoles are the roles a tenant caller may grant: every
// role but super_admin (AuthorizeAdminAssignmentRole).
var tenantGrantableAdminRoles = []AdminRole{
	AdminRoleTenantAdmin, AdminRoleUserAdmin, AdminRolePolicyAdmin,
	AdminRoleAuditAdmin, AdminRoleReadOnly, AdminRoleAgentAdmin,
	AdminRoleAgentOperator, AdminRoleAgentViewer,
}

// tenantGrantablePermission reports whether perm is carried by default by a
// role a tenant caller may grant.
func tenantGrantablePermission(perm AdminPermission) bool {
	for _, role := range tenantGrantableAdminRoles {
		for _, granted := range GetDefaultPermissions(role) {
			if granted == perm {
				return true
			}
		}
	}
	return false
}

// AuthorizeAdminAssignmentPermissions checks that the caller may grant the
// explicit permissions of an admin assignment. CheckPermission adds them to
// the role's default permissions, so a permission only super_admin carries
// (tenant create and delete, user impersonation, audit event deletion) named
// there would give a tenant caller what AuthorizeAdminAssignmentRole refuses
// it. A tenant caller may name only permissions that a role it may grant
// carries by default; any other, an unknown one included, is refused with
// ErrForbidden. A system caller may name any. A context with no tenant bound
// is refused.
func AuthorizeAdminAssignmentPermissions(ctx context.Context, op string, perms []AdminPermission) error {
	caller, system, err := adminCallerTenant(ctx, op)
	if err != nil {
		return err
	}
	if system {
		return nil
	}
	for _, perm := range perms {
		if !tenantGrantablePermission(perm) {
			return adminScopeDenied(op, caller, tenantctx.SystemTenantID)
		}
	}
	return nil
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
	if system || assignmentWithinTenant(assignment, caller) {
		return nil
	}
	return ErrAdminAssignmentNotFound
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
// governs other tenants, so a listing from a service that does not filter is
// filtered here; it keeps exactly what AdminManager.ListAssignmentsForCaller
// keeps (assignmentWithinTenant), so a listing that method already filtered
// passes unchanged.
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
