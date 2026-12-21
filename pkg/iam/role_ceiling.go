package iam

import (
	"context"
	"errors"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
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
// A token-bound identity is first held to its token scope: every permission
// the role grants must be within the scope the token was issued with, because
// the authorizer may decide on the account's stored roles alone and the
// caller can delegate no more than its bearer token carries.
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
	if err := checkRoleCeilingScope(identity, permissions); err != nil {
		return err
	}
	tenantCtx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	return CheckRoleCeiling(permissions, func(resource, action string) error {
		return authz.Authorize(tenantCtx, identity, resource, action)
	})
}

// checkRoleCeilingScope refuses, with a *RoleCeilingError carrying no cause,
// a permission outside the token scope of a token-bound identity (one marked
// as a token subject, or one carrying scope permissions), as the gRPC stored
// permission check holds a caller to its scope before asking the authorizer.
// An identity bound to no token asks nothing here.
func checkRoleCeilingScope(identity *qrdbsdk.Identity, permissions []string) error {
	if !auth.IsTokenSubject(identity) && len(identity.ScopePermissions) == 0 {
		return nil
	}
	scope := &platformtoken.AuthorizedContext{Scopes: identity.ScopePermissions}
	for _, p := range permissions {
		p = strings.TrimSpace(p)
		if p != "" && !scope.HasScope(p) {
			return &RoleCeilingError{}
		}
	}
	return nil
}

// RoleCeilingUndecided reports whether err is a role-ceiling refusal the
// authorizer could not decide (a node not up, a failed stored-user lookup, a
// cancelled context) rather than a denial. go-qrdb's RBAC denial and its ABAC
// explicit deny are denials, and so is a refusal with no cause (the token
// scope, or no decider). A transport answers an undecided refusal as
// unavailable, with the same fixed text, and never as permission denied.
func RoleCeilingUndecided(err error) bool {
	var refused *RoleCeilingError
	if !errors.As(err, &refused) || refused.Err == nil {
		return false
	}
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	return !errors.As(refused.Err, &rbacDenied) && !errors.As(refused.Err, &abacDenied)
}

// RoleGrantCheck decides whether the caller may grant role. The store calls
// it inside the write, with the role as read in the same attempt as the
// write, so the decision is made on the definition that is bound.
type RoleGrantCheck func(role *Role) error

// grantedRole validates the role a grant names before its permissions are
// used as authorization input: it must exist and be owned by tenantID, as
// IdentityStore.resolveRoleBinding requires. Role storage may look a role up
// by its globally unique ID without filtering by tenant, so a missing role or
// one owned by another tenant is ErrRoleNotFound and the whole write is
// refused.
func grantedRole(role *Role, tenantID string) (*Role, error) {
	if role == nil || !strings.EqualFold(role.TenantID, tenantID) {
		return nil, ErrRoleNotFound
	}
	return role, nil
}

// RoleLookup returns the role roleID names in tenantID.
// RoleCeilingCheck returns the RoleGrantCheck every transport passes to
// AssignRoleBounded and AddUserRoleBindingBounded: the role's permissions are
// decided by AuthorizeRoleCeiling with the caller's identity bound to
// tenantID.
func RoleCeilingCheck(ctx context.Context, authz qrdbsdk.Authorizer, identity *qrdbsdk.Identity, tenantID string) RoleGrantCheck {
	return func(role *Role) error {
		return AuthorizeRoleCeiling(ctx, authz, identity, tenantID, role.Permissions)
	}
}

type RoleLookup func(ctx context.Context, tenantID, roleID string) (*Role, error)

// RolePermissions gathers the permissions of every role roleIDs names in
// tenantID. It returns the first lookup error unchanged, and a role the
// lookup does not return or that another tenant owns is ErrRoleNotFound
// (grantedRole), so such a role is refused as not found before any ceiling is
// decided and never contributes an empty permission set.
func RolePermissions(ctx context.Context, lookup RoleLookup, tenantID string, roleIDs []string) ([]string, error) {
	var permissions []string
	for _, id := range roleIDs {
		role, err := lookup(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		role, err = grantedRole(role, tenantID)
		if err != nil {
			return nil, err
		}
		permissions = append(permissions, role.Permissions...)
	}
	return permissions, nil
}

// roleCeilingContextKey keys the role-ceiling decider a transport binds to a
// request context (ContextWithRoleCeiling).
type roleCeilingContextKey struct{}

// roleCeilingBinding is the authorizer and caller identity a transport bound.
type roleCeilingBinding struct {
	authz    qrdbsdk.Authorizer
	identity *qrdbsdk.Identity
}

// ContextWithRoleCeiling binds the authorizer and the caller's identity the
// role ceiling is decided by to ctx. A transport binds them before it calls a
// shared role write (the RBAC role service) that decides the ceiling itself,
// with RoleCeilingCheckFromContext, inside the write.
func ContextWithRoleCeiling(ctx context.Context, authz qrdbsdk.Authorizer, identity *qrdbsdk.Identity) context.Context {
	return context.WithValue(ctx, roleCeilingContextKey{}, roleCeilingBinding{authz: authz, identity: identity})
}

// RoleCeilingCheckFromContext returns the RoleGrantCheck of the authorizer and
// identity bound to ctx (ContextWithRoleCeiling), decided in tenantID. Nothing
// bound decides with neither, so a role that grants any permission is refused
// with *RoleCeilingUnavailableError (fail closed); a role that grants nothing
// asks nothing, as AuthorizeRoleCeiling does.
func RoleCeilingCheckFromContext(ctx context.Context, tenantID string) RoleGrantCheck {
	b, _ := ctx.Value(roleCeilingContextKey{}).(roleCeilingBinding)
	return RoleCeilingCheck(ctx, b.authz, b.identity, tenantID)
}
