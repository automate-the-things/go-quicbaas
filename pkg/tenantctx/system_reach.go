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

package tenantctx

import "context"

// Operation names what the system tenant asks to do in another tenant.
type Operation int

const (
	// Other is every operation that reaches into a tenant: its users,
	// roles, role bindings, sessions, secrets, certificates, applications,
	// providers and policies. It is the zero value, so an operation nobody
	// classified is refused.
	Other Operation = iota
	// TenantCreate provisions a new tenant.
	TenantCreate
	// FirstOwnerInvite issues the invite of the tenant's first owner.
	FirstOwnerInvite
	// Suspend, Resume, Delete, Quotas and Seal are the tenant's lifecycle.
	Suspend
	Resume
	Delete
	Quotas
	Seal
	// TenantRecord reads or updates the tenant's catalog record (its name,
	// status and settings) in the system catalog: the tenant as a resource,
	// none of the data inside it.
	TenantRecord
)

// OwnerProbe reports whether tenantID has an active owner: at least one
// enabled user holding the tenant's administrator role. Transports inject
// it; tenantctx does not read the identity store itself.
type OwnerProbe func(ctx context.Context, tenantID string) (bool, error)

// SystemReach is the one decision of whether the system tenant may act in
// a tenant other than its own for op. It may create a tenant and run the
// tenant's lifecycle at any time. It may issue the first owner invite only
// while the tenant has no active owner. Everything else is refused, before
// and after an owner exists.
func SystemReach(op Operation, hasActiveOwner bool) bool {
	switch op {
	case TenantCreate, Suspend, Resume, Delete, Quotas, Seal, TenantRecord:
		return true
	case FirstOwnerInvite:
		return !hasActiveOwner
	default:
		return false
	}
}

// needsOwnerProbe reports whether SystemReach's answer for op depends on
// whether the tenant has an active owner.
func needsOwnerProbe(op Operation) bool {
	return op == FirstOwnerInvite
}

// systemReachError answers whether the system caller may act in tenantID
// for op, as a forbidden *CrossTenantError when it may not. The probe is
// asked only when the answer depends on it. It fails closed: a nil probe,
// or a probe that errors, counts as an owner existing.
func systemReachError(ctx context.Context, opName string, op Operation, caller, tenantID string, probe OwnerProbe) error {
	hasOwner := true
	if needsOwnerProbe(op) && probe != nil {
		owned, err := probe(ctx, tenantID)
		if err == nil {
			hasOwner = owned
		}
	}
	if SystemReach(op, hasOwner) {
		return nil
	}
	return forbidden(opName, &CrossTenantError{Operation: opName, CallerTenant: caller, TargetTenant: tenantID})
}
