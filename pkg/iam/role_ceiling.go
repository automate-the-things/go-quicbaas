package iam

import (
	"context"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// roleCeilingRefusal is the fixed, generic text of a role-ceiling refusal. It
// never names the permission the caller lacks.
const roleCeilingRefusal = "the role grants permissions the caller does not hold in this tenant"

// RoleCeilingError reports that a role's permission set exceeds what the
// caller holds in the target tenant. Err keeps the decider's own error (for
// example an unavailable authorizer) in the chain for errors.As.
type RoleCeilingError struct {
	Err error
}

// Error returns a generic refusal that does not name any permission.
func (e *RoleCeilingError) Error() string {
	return roleCeilingRefusal
}

// Unwrap returns the decider's error, if any.
func (e *RoleCeilingError) Unwrap() error {
	return e.Err
}

// PermissionDecider decides whether the caller holds resource:action in the
// target tenant. A nil return means the caller holds it.
type PermissionDecider func(resource, action string) error

// CheckRoleCeiling is the one role-ceiling check every transport uses (REST
// now; gRPC and MCP use the same function). Defining a role's permissions or
// binding a role to a user requires the caller to hold every permission the
// role grants. The decider must decide with the caller's own identity bound to
// the target tenant, so a system administrator acting for a tenant is bounded
// by its own grants there, exactly like any other caller.
//
// Permissions are trimmed, blanks skipped and duplicates asked once, in order.
// Each permission is split into resource and action and passed to decide;
// wildcard matching (for example "kv:*" held only through "kv:*" or "*:*")
// is the authorizer's. An empty set asks nothing. A nil decider with any
// permission left fails closed. The first refusal returns a
// *RoleCeilingError wrapping the decider's error.
func CheckRoleCeiling(permissions []string, decide PermissionDecider) error {
	seen := make(map[string]struct{}, len(permissions))
	wanted := make([]string, 0, len(permissions))
	for _, p := range permissions {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		wanted = append(wanted, p)
	}
	if len(wanted) == 0 {
		return nil
	}
	if decide == nil {
		return &RoleCeilingError{}
	}
	for _, p := range wanted {
		perm := qrdbsdk.Permission(p)
		if err := decide(qrdbsdk.PermissionResource(perm), qrdbsdk.PermissionAction(perm)); err != nil {
			return &RoleCeilingError{Err: err}
		}
	}
	return nil
}

// roleCeilingUnavailable is the fixed text when no authorizer can decide the
// role ceiling.
const roleCeilingUnavailable = "the role ceiling cannot be decided: no authorizer is configured"

// roleCeilingUnauthenticated is the fixed text when the caller has no
// authenticated identity to bound the role ceiling by.
const roleCeilingUnauthenticated = "authentication required to define or assign a role"

// RoleCeilingUnavailableError reports that no authorizer is configured to
// decide the role ceiling. The write is refused (fail closed).
type RoleCeilingUnavailableError struct{}

// Error returns a fixed text that names no permission.
func (e *RoleCeilingUnavailableError) Error() string {
	return roleCeilingUnavailable
}

// RoleCeilingUnauthenticatedError reports that the caller has no identity to
// bound the role ceiling by. The write is refused (fail closed).
type RoleCeilingUnauthenticatedError struct{}

// Error returns a fixed text that names no permission.
func (e *RoleCeilingUnauthenticatedError) Error() string {
	return roleCeilingUnauthenticated
}

// hasPermission reports whether permissions holds any non-blank entry.
func hasPermission(permissions []string) bool {
	for _, p := range permissions {
		if strings.TrimSpace(p) != "" {
			return true
		}
	}
	return false
}

// AuthorizeRoleCeiling is the one role-ceiling decision every transport makes.
// Each transport resolves its authorizer and the caller's identity and maps
// the typed result onto its own status codes. A set that is empty after
// trimming asks nothing and returns nil. Otherwise a nil authz returns
// *RoleCeilingUnavailableError, a nil identity *RoleCeilingUnauthenticatedError,
// and each permission is decided with the caller's own identity bound to
// tenantID through CheckRoleCeiling, whose refusal is a *RoleCeilingError.
func AuthorizeRoleCeiling(ctx context.Context, authz qrdbsdk.Authorizer, identity *qrdbsdk.Identity, tenantID string, permissions []string) error {
	if !hasPermission(permissions) {
		return nil
	}
	if authz == nil {
		return &RoleCeilingUnavailableError{}
	}
	if identity == nil {
		return &RoleCeilingUnauthenticatedError{}
	}
	tenantCtx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	return CheckRoleCeiling(permissions, func(resource, action string) error {
		return authz.Authorize(tenantCtx, identity, resource, action)
	})
}

// RoleLookup returns the role roleID names in tenantID.
type RoleLookup func(ctx context.Context, tenantID, roleID string) (*Role, error)

// RolePermissions gathers the permissions of every role roleIDs names in
// tenantID, skipping a nil role. It returns the first lookup error unchanged,
// so a role that does not exist is refused as not found before any ceiling is
// decided.
func RolePermissions(ctx context.Context, lookup RoleLookup, tenantID string, roleIDs []string) ([]string, error) {
	var permissions []string
	for _, id := range roleIDs {
		role, err := lookup(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		if role != nil {
			permissions = append(permissions, role.Permissions...)
		}
	}
	return permissions, nil
}
