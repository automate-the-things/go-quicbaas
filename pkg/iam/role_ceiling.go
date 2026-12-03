package iam

import (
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
// by its own grants there, exactly like any other caller. The ceiling applies
// to every caller, the system admin included, with no exemption (owner
// decision, #2866).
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
