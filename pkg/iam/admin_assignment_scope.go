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

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// assignmentScopeOp names the tenant-scoped assignment operations in errors.
const assignmentScopeOp = "iam.admin.assignment"

// The ...ForCaller methods below are the tenant-scoped twins of the
// delegated-admin assignment calls, for transports acting on behalf of an
// authenticated caller. The caller's tenant is the one bound to ctx
// (tenantctx.FromContext); a context with no tenant bound is refused with
// ErrForbidden. A system-tenant caller gets exactly the unscoped behaviour.
// A caller in any other tenant T:
//   - reads only assignments that apply to T (assignmentMatchesTenant);
//   - changes or deletes only assignments wholly in T (non-empty TenantIDs,
//     every entry T);
//   - creates, or retargets to, only TenantIDs wholly in T; an empty list
//     means the system tenant and is refused too;
//   - lists only assignments that apply to T.
// An assignment outside the caller's reach is reported as
// ErrAdminAssignmentNotFound, so its existence is not disclosed. Internal
// callers (boot, operator SSO) keep using the unscoped methods.

// assignmentCaller returns the tenant bound to ctx and whether it is the
// system tenant. It fails with ErrForbidden when no tenant is bound.
func assignmentCaller(ctx context.Context) (tenant string, system bool, err error) {
	tenant, err = tenantctx.FromContext(ctx, assignmentScopeOp)
	if err != nil {
		return "", false, err
	}
	return tenant, tenantctx.IsSystem(tenant), nil
}

// assignmentWithinTenant reports whether a is wholly in tenant: it names at
// least one tenant and every tenant it names is tenant.
func assignmentWithinTenant(a *AdminAssignment, tenant string) bool {
	if len(a.TenantIDs) == 0 {
		return false
	}
	for _, tid := range a.TenantIDs {
		if tid != tenant {
			return false
		}
	}
	return true
}

// checkAssignmentTenantIDs refuses ids unless they are non-empty and every
// entry is caller. The refusal names the first offending tenant, or the
// system tenant when ids is empty.
func checkAssignmentTenantIDs(op, caller string, ids []string) error {
	if len(ids) == 0 {
		return assignmentCrossTenant(op, caller, tenantctx.SystemTenantID)
	}
	// Every entry must name the caller's tenant; the first that does not,
	// an empty ID included, refuses the whole set.
	for _, tid := range ids {
		if tid != caller {
			return assignmentCrossTenant(op, caller, tid)
		}
	}
	return nil
}

func assignmentCrossTenant(op, caller, target string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   op,
		Err: &tenantctx.CrossTenantError{
			Operation:    op,
			CallerTenant: caller,
			TargetTenant: target,
		},
	}
}

// CreateAssignmentForCaller creates an assignment on behalf of the caller
// bound to ctx. A non-system caller may only create an assignment whose
// TenantIDs are non-empty and all name the caller's tenant; anything else
// (another tenant, or empty, which means the system tenant) is refused with
// ErrForbidden. A system caller is not restricted.
func (m *AdminManager) CreateAssignmentForCaller(ctx context.Context, opts CreateAdminAssignmentOptions) (*AdminAssignment, error) {
	tenant, system, err := assignmentCaller(ctx)
	if err != nil {
		return nil, err
	}
	if !system {
		if err := checkAssignmentTenantIDs(assignmentScopeOp, tenant, opts.TenantIDs); err != nil {
			return nil, err
		}
	}
	return m.CreateAssignment(ctx, opts)
}

// GetAssignmentForCaller returns an assignment on behalf of the caller bound
// to ctx. A non-system caller sees only an assignment that applies to its
// tenant; any other is reported as ErrAdminAssignmentNotFound.
func (m *AdminManager) GetAssignmentForCaller(ctx context.Context, id string) (*AdminAssignment, error) {
	tenant, system, err := assignmentCaller(ctx)
	if err != nil {
		return nil, err
	}
	assignment, err := m.GetAssignment(ctx, id)
	if err != nil {
		return nil, err
	}
	if !system && !assignmentMatchesTenant(assignment, tenant) {
		return nil, ErrAdminAssignmentNotFound
	}
	return assignment, nil
}

// UpdateAssignmentForCaller updates an assignment on behalf of the caller
// bound to ctx. A non-system caller may only change an assignment wholly in
// its tenant (any other is reported as ErrAdminAssignmentNotFound), and new
// TenantIDs, when given, must be non-empty and all name its tenant
// (otherwise ErrForbidden). The check runs under the same lock as the write.
func (m *AdminManager) UpdateAssignmentForCaller(ctx context.Context, id string, opts UpdateAdminAssignmentOptions) (*AdminAssignment, error) {
	tenant, system, err := assignmentCaller(ctx)
	if err != nil {
		return nil, err
	}
	var check func(*AdminAssignment) error
	if !system {
		if opts.TenantIDs != nil {
			if err := checkAssignmentTenantIDs(assignmentScopeOp, tenant, opts.TenantIDs); err != nil {
				return nil, err
			}
		}
		check = func(a *AdminAssignment) error {
			if !assignmentWithinTenant(a, tenant) {
				return ErrAdminAssignmentNotFound
			}
			return nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateAssignment(ctx, id, opts, check)
}

// DeleteAssignmentForCaller deletes an assignment on behalf of the caller
// bound to ctx. A non-system caller may only delete an assignment wholly in
// its tenant; any other is reported as ErrAdminAssignmentNotFound. The check
// runs under the same lock as the delete.
func (m *AdminManager) DeleteAssignmentForCaller(ctx context.Context, id string) error {
	tenant, system, err := assignmentCaller(ctx)
	if err != nil {
		return err
	}
	var check func(*AdminAssignment) error
	if !system {
		check = func(a *AdminAssignment) error {
			if !assignmentWithinTenant(a, tenant) {
				return ErrAdminAssignmentNotFound
			}
			return nil
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteAssignment(ctx, id, check)
}

// ListAssignmentsForCaller lists assignments on behalf of the caller bound
// to ctx. For a non-system caller, a TenantID filter naming another tenant
// is refused with ErrForbidden, and the filter is always set to the
// caller's tenant, so only assignments that apply to it are returned.
func (m *AdminManager) ListAssignmentsForCaller(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error) {
	tenant, system, err := assignmentCaller(ctx)
	if err != nil {
		return nil, err
	}
	if !system {
		if opts.TenantID != "" && opts.TenantID != tenant {
			return nil, assignmentCrossTenant(assignmentScopeOp, tenant, opts.TenantID)
		}
		opts.TenantID = tenant
	}
	return m.ListAssignments(ctx, opts)
}
