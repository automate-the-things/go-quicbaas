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

package apimodule

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// The gate in this file holds on every host that mounts the module. The node's
// own authorizer decides each operation first, but on a standard-posture
// installation first boot seeds the system Owner with every registered
// permission, so a host that installs go-qrdb's authorizer unchanged admits
// the Owner to a permission reserved for the Security Officer
// (permission.SecurityOfficerOnly, #1656). Only pkg/server decorates that
// authorizer; a standalone SDK host does not, so the module checks too.

// SecurityOfficerRequiredError refuses an operation reserved for the system
// Security Officer to a caller who is not one.
type SecurityOfficerRequiredError struct {
	// Permission is the reserved permission the operation needs.
	Permission qrdbsdk.Permission
}

// Error implements the error interface.
func (e *SecurityOfficerRequiredError) Error() string {
	return "permission denied: " + string(e.Permission) + " is reserved for the system Security Officer"
}

// ErrorCode classifies the refusal for the MCP surface.
func (e *SecurityOfficerRequiredError) ErrorCode() qberrors.ErrorCode { return qberrors.ErrForbidden }

// SecurityOfficerUndecidedError reports that the host's authorizer could not
// decide whether the caller is the Security Officer. The operation is refused.
type SecurityOfficerUndecidedError struct {
	// Permission is the reserved permission the operation needs.
	Permission qrdbsdk.Permission
	// Cause is the authorizer's error, or nil when the host has none yet.
	Cause error
}

// Error implements the error interface. It leaves the cause out, because the
// text is returned to the caller; Unwrap carries it.
func (e *SecurityOfficerUndecidedError) Error() string {
	return string(e.Permission) + " cannot be decided now"
}

// Unwrap returns the authorizer's error.
func (e *SecurityOfficerUndecidedError) Unwrap() error { return e.Cause }

// ErrorCode classifies the failure for the MCP surface.
func (e *SecurityOfficerUndecidedError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrUnavailable
}

// SecurityOfficerAuthorizer returns the authorizer that decides the
// permissions reserved for the Security Officer, or nil while the host has
// none yet.
type SecurityOfficerAuthorizer func() qrdbsdk.Authorizer

// WithSecurityOfficerAuthorizer wires the authorizer that decides the
// permissions reserved for the Security Officer, for a host that can read the
// caller's stored roles. It replaces the module's own check, so it must itself
// admit only a holder of the system Security Officer role: go-qrdb's RBAC
// authorizer alone does not, because it admits a seeded Owner.
//
// Without this option the module admits a caller only when it is in the system
// tenant, did not authenticate with a quicbaas bearer token, and carries the
// derived identifier of the system Security Officer role. A token is refused
// because the roles it carries date from its issuance and the module has no
// account store to check them against.
func WithSecurityOfficerAuthorizer(resolve SecurityOfficerAuthorizer) Option {
	return func(m *Module) { m.resolveSecurityOfficer = resolve }
}

// requireSecurityOfficer returns nil when perm is not reserved for the
// Security Officer, or when the caller bound to ctx is the Security Officer.
// Every other outcome is an error, including a call without an identity.
func (m *Module) requireSecurityOfficer(ctx context.Context, perm qrdbsdk.Permission) error {
	if !permission.SecurityOfficerOnly(perm) {
		return nil
	}
	refused := &SecurityOfficerRequiredError{Permission: perm}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return refused
	}
	if m.resolveSecurityOfficer == nil {
		if isSystemSecurityOfficer(identity) {
			return nil
		}
		return refused
	}
	authz := m.resolveSecurityOfficer()
	if authz == nil {
		return &SecurityOfficerUndecidedError{Permission: perm}
	}
	resource, action, _ := strings.Cut(string(perm), ":")
	err := authz.Authorize(ctx, identity, resource, action)
	if err == nil {
		return nil
	}
	var denied *qrdbsdk.PermissionDeniedError
	if errors.As(err, &denied) {
		return refused
	}
	m.log.WithFields(map[string]interface{}{
		"permission": string(perm),
		"error":      err.Error(),
	}).Error("the Security Officer check could not be decided; the call is refused")
	return &SecurityOfficerUndecidedError{Permission: perm, Cause: err}
}

// isSystemSecurityOfficer reports whether identity is a system-tenant identity
// whose roles, resolved for this request, include the system Security Officer.
func isSystemSecurityOfficer(identity *qrdbsdk.Identity) bool {
	// IsSystemTenant also answers true for "", which names no tenant here.
	if identity.TenantID == "" || !qrdbsdk.IsSystemTenant(identity.TenantID) {
		return false
	}
	if auth.IsTokenSubject(identity) {
		return false
	}
	return slices.Contains(identity.Roles, qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameSO))
}

// authorizeRequest is the gate every unary gRPC, QUIC and Unix call passes
// after the node's interceptor: the Security Officer check on the method's
// permission, then the permissions the request's own fields demand.
func (m *Module) authorizeRequest(ctx context.Context, fullMethod string, req any) error {
	if err := m.requireSecurityOfficer(ctx, declaredPermission(fullMethod)); err != nil {
		var undecided *SecurityOfficerUndecidedError
		if errors.As(err, &undecided) {
			return status.Error(codes.Unavailable, err.Error())
		}
		return status.Error(codes.PermissionDenied, err.Error())
	}
	return m.authorizeRequestFields(ctx, fullMethod, req)
}

// declaredPermission returns the (qrdb.v1.permission) option of the method
// named by fullMethod ("/package.Service/Method"), the one the node's
// interceptor enforces, or "" when it declares none. The node refuses a
// method that declares none.
func declaredPermission(fullMethod string) qrdbsdk.Permission {
	name := strings.ReplaceAll(strings.TrimPrefix(fullMethod, "/"), "/", ".")
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		return ""
	}
	method, ok := desc.(protoreflect.MethodDescriptor)
	if !ok {
		return ""
	}
	return qrdbsdk.Permission(methodPermission(method))
}

// securityOfficerHTTP wraps next with the Security Officer check when perm is
// reserved, and returns next unchanged otherwise.
func (m *Module) securityOfficerHTTP(perm qrdbsdk.Permission, next http.HandlerFunc) http.HandlerFunc {
	if !permission.SecurityOfficerOnly(perm) {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if err := m.requireSecurityOfficer(r.Context(), perm); err != nil {
			code := http.StatusForbidden
			var undecided *SecurityOfficerUndecidedError
			if errors.As(err, &undecided) {
				code = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), code)
			return
		}
		next(w, r)
	}
}
