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

package server

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// This file owns the host permission-vocabulary seam: the supported way a
// downstream host (go-trusted-platform) declares the permissions its own
// operations check — device:read, say — together with each one's tenancy
// reach and its default built-in role grants.
//
// WHY A HOST NEEDS IT. go-qrdb's authorizer refuses a permission that is not
// in its registry, and one whose scope nobody declared, on every call and for
// every grant, a wildcard grant included (go-qrdb#504). A host that checks its
// own scopes through IAM PEP Check therefore gets a denial for every caller,
// whatever role it holds, until the vocabulary is declared. The registration
// has to land before the node seeds and reconciles the built-in roles, which
// is why it is a NewServer option and not something a host calls later.

// PermissionScope is a permission's tenancy reach: PermissionScopeSelf,
// PermissionScopeTenantOnly or PermissionScopeCross.
type PermissionScope = qrdbsdk.PermissionScope

const (
	// PermissionScopeSelf acts on the caller's own tenant; a system-tenant
	// caller reaches every tenant.
	PermissionScopeSelf = qrdbsdk.PermissionScopeSelf
	// PermissionScopeTenantOnly acts only inside the caller's own tenant and
	// is denied to the system tenant.
	PermissionScopeTenantOnly = qrdbsdk.PermissionScopeTenantOnly
	// PermissionScopeCross acts across tenants and is held only by
	// system-tenant callers.
	PermissionScopeCross = qrdbsdk.PermissionScopeCross
)

// PermissionDeclaration declares one host permission.
//
// Permission is "resource:action" (for example "device:read"); neither part
// may be a wildcard. Scope is required: go-qrdb has no default reach. Roles
// names the built-in roles granted the permission by default, from "admin",
// "operator", "user" and "auditor"; the owner role holds every registered
// permission without a grant. The Security Officer role is not accepted: it
// holds governance duties only, and a host's operational vocabulary is not
// one.
type PermissionDeclaration struct {
	Permission string
	Scope      PermissionScope
	Roles      []string
}

// hostGrantableRoles are the built-in roles a host declaration may grant.
var hostGrantableRoles = []string{
	qrdbsdk.PermissionRoleAdmin,
	qrdbsdk.PermissionRoleOperator,
	qrdbsdk.PermissionRoleUser,
	qrdbsdk.PermissionRoleAuditor,
}

// InvalidPermissionDeclarationError reports a WithPermissions declaration
// NewServer refuses. Index is the declaration's position across every
// WithPermissions option, in order; Permission is its text as given.
type InvalidPermissionDeclarationError struct {
	Index      int
	Permission string
	Reason     string
}

// Error implements the error interface.
func (e *InvalidPermissionDeclarationError) Error() string {
	return "server: permission declaration " + strconv.Itoa(e.Index) + " (" +
		strconv.Quote(e.Permission) + "): " + e.Reason
}

// PermissionDeclarationConflictError reports a WithPermissions declaration
// that names a permission already in the registry with another author's
// definition: one go-qrdb, go-xkms or QuicBaaS itself declares, or one an
// earlier declaration in this process gave a different scope or grants. A
// host declares its own vocabulary only; it cannot re-scope or re-grant a
// permission it does not own.
type PermissionDeclarationConflictError struct {
	Index      int
	Permission string
}

// Error implements the error interface.
func (e *PermissionDeclarationConflictError) Error() string {
	return "server: permission declaration " + strconv.Itoa(e.Index) + " (" +
		strconv.Quote(e.Permission) + ") names a permission already registered " +
		"with a different definition; a host declares only its own permissions"
}

// hostPermissionRegistry records every host declaration this process has
// registered, so that a second NewServer with the same declaration (a test,
// or a host that rebuilds its server) is a no-op rather than a conflict.
var hostPermissionRegistry = struct {
	mu       sync.Mutex
	declared map[qrdbsdk.Permission]PermissionDeclaration
}{declared: map[qrdbsdk.Permission]PermissionDeclaration{}}

// WithPermissions returns a ServerOption that declares a host's permission
// vocabulary: each permission's tenancy reach and its default built-in role
// grants. NewServer validates every declaration and registers them in
// go-qrdb's permission registry before any component starts, so the built-in
// roles of every tenant carry the grants once the node has booted, a custom
// role may name the permissions, and IAM PEP Check on every transport,
// embedded included, decides them by the caller's roles instead of refusing
// them as undeclared.
//
// The option is repeatable; declarations accumulate in order. NewServer
// refuses, with *InvalidPermissionDeclarationError, a malformed or wildcard
// permission, an invalid scope, and a role outside admin, operator, user and
// auditor; and, with *PermissionDeclarationConflictError, a permission some
// other author already registered or that an earlier declaration in this
// process defined differently. Declaring the same definition again is a
// no-op.
func WithPermissions(decls ...PermissionDeclaration) ServerOption {
	return func(o *serverOptions) {
		o.hostPermissions = append(o.hostPermissions, decls...)
	}
}

// normalizedDeclaration is a validated declaration in registry form.
type normalizedDeclaration struct {
	index      int
	permission qrdbsdk.Permission
	decl       PermissionDeclaration
}

// registerHostPermissions validates every host declaration and, only when all
// of them are valid, registers them: permissions first, then their scopes,
// then their role grants, so that no grant ever names a permission without a
// declared reach. Nothing is registered when any declaration is refused.
func registerHostPermissions(decls []PermissionDeclaration) error {
	if len(decls) == 0 {
		return nil
	}

	hostPermissionRegistry.mu.Lock()
	defer hostPermissionRegistry.mu.Unlock()

	pending := make(map[qrdbsdk.Permission]PermissionDeclaration, len(decls))
	var fresh []normalizedDeclaration
	for i, d := range decls {
		n, err := normalizeDeclaration(i, d)
		if err != nil {
			return err
		}
		if prior, seen := pending[n.permission]; seen {
			if !sameDeclaration(prior, n.decl) {
				return &PermissionDeclarationConflictError{Index: i, Permission: d.Permission}
			}
			continue
		}
		if prior, seen := hostPermissionRegistry.declared[n.permission]; seen {
			if !sameDeclaration(prior, n.decl) {
				return &PermissionDeclarationConflictError{Index: i, Permission: d.Permission}
			}
			pending[n.permission] = n.decl
			continue
		}
		if qrdbsdk.IsPermissionRegistered(n.permission) {
			return &PermissionDeclarationConflictError{Index: i, Permission: d.Permission}
		}
		pending[n.permission] = n.decl
		fresh = append(fresh, n)
	}

	for _, n := range fresh {
		qrdbsdk.RegisterPermissions(n.permission)
	}
	for _, n := range fresh {
		qrdbsdk.RegisterPermissionScope(n.decl.Scope, n.permission)
	}
	for _, n := range fresh {
		for _, role := range n.decl.Roles {
			qrdbsdk.RegisterPermissionRoleGrant(role, n.permission)
		}
		hostPermissionRegistry.declared[n.permission] = n.decl
	}
	return nil
}

// normalizeDeclaration validates one declaration and returns it with its
// permission parsed and its roles sorted and de-duplicated.
func normalizeDeclaration(index int, d PermissionDeclaration) (normalizedDeclaration, error) {
	invalid := func(reason string) error {
		return &InvalidPermissionDeclarationError{Index: index, Permission: d.Permission, Reason: reason}
	}

	p, err := qrdbsdk.ParsePermission(d.Permission)
	if err != nil {
		return normalizedDeclaration{}, invalid("not a resource:action permission")
	}
	if strings.Contains(d.Permission, "*") {
		return normalizedDeclaration{}, invalid("a wildcard is not a declarable permission")
	}
	if strings.TrimSpace(d.Permission) != d.Permission {
		return normalizedDeclaration{}, invalid("surrounding whitespace is not allowed")
	}
	if !d.Scope.Valid() {
		return normalizedDeclaration{}, invalid("scope is not one of self, tenant-only or cross")
	}

	roles := make([]string, 0, len(d.Roles))
	for _, r := range d.Roles {
		if !slices.Contains(hostGrantableRoles, r) {
			return normalizedDeclaration{}, invalid("role " + strconv.Quote(r) +
				" is not one of admin, operator, user or auditor")
		}
		if !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	slices.Sort(roles)

	return normalizedDeclaration{
		index:      index,
		permission: p,
		decl:       PermissionDeclaration{Permission: d.Permission, Scope: d.Scope, Roles: roles},
	}, nil
}

// sameDeclaration reports whether two normalized declarations define the
// permission identically.
func sameDeclaration(a, b PermissionDeclaration) bool {
	return a.Permission == b.Permission && a.Scope == b.Scope && slices.Equal(a.Roles, b.Roles)
}
