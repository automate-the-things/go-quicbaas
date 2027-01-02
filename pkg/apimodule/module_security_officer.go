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
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/securityofficer"
)

// SecurityOfficerRoles returns the role store the module resolves the system
// Security Officer role through, or nil while none is available. For a
// caller whose token names an account, the store must also implement
// SecurityOfficerAccountRoles; without it such a call is undecided and
// answers Unavailable.
type SecurityOfficerRoles func() qrdbsdk.RoleNameResolver

// SecurityOfficerAccountRoles is the account lookup of the role store: the
// role identifiers an account in tenantID holds now. A caller whose token
// names an account is decided by these roles alone.
type SecurityOfficerAccountRoles = securityofficer.StoredRoles

// WithSecurityOfficerRoles wires the role store the module decides a
// permission reserved for the Security Officer with (shared_state:manage,
// #1656). The module decides it on every transport after the host's
// authorizer admitted the call: a host that mounts the module on qrdb's
// standard RBAC authorizer seeds its system Owner with every registered
// permission, so the host's decision alone would let the Owner flush the
// cache every tenant shares (#3453). Without this option a reserved
// permission cannot be decided and every call needing it is refused.
func WithSecurityOfficerRoles(resolve SecurityOfficerRoles) Option {
	return func(m *Module) { m.resolveSORoles = resolve }
}

// requireSecurityOfficer returns nil unless perm is reserved for the
// Security Officer and the identity on ctx is not the system Security
// Officer (securityofficer.Require).
func (m *Module) requireSecurityOfficer(ctx context.Context, perm qrdbsdk.Permission) error {
	resource, action, _ := strings.Cut(string(perm), ":")
	if !securityofficer.Reserved(resource, action) {
		return nil
	}
	var roles qrdbsdk.RoleNameResolver
	if m.resolveSORoles != nil {
		roles = m.resolveSORoles()
	}
	return securityofficer.Require(ctx, qrdbsdk.IdentityFromContext(ctx), resource, action, roles)
}

// gateRequest is the gRPC gate of every module method: the Security Officer
// check of a reserved method permission, then the request-field permissions.
func (m *Module) gateRequest(ctx context.Context, fullMethod string, req any) error {
	if perm := fullMethodPermission(fullMethod); perm != "" {
		if err := m.requireSecurityOfficer(ctx, qrdbsdk.Permission(perm)); err != nil {
			return securityOfficerStatus(err)
		}
	}
	return m.authorizeRequestFields(ctx, fullMethod, req)
}

// securityOfficerStatus maps a securityofficer.Require error to a gRPC
// status: Unavailable when the role could not be resolved, PermissionDenied
// otherwise.
func securityOfficerStatus(err error) error {
	var unresolved *securityofficer.RoleUnresolvedError
	if errors.As(err, &unresolved) {
		return status.Error(codes.Unavailable, "permission cannot be decided: the system Security Officer role is unresolved")
	}
	return status.Error(codes.PermissionDenied, "permission denied: "+err.Error())
}

// securityOfficerToolError classes a securityofficer.Require error for an MCP
// tool result as securityOfficerStatus does for gRPC: unavailable when the
// role could not be resolved, so the SDK caller reads the missing dependency,
// and permission denied otherwise. Neither is left to answer as an internal
// error.
func securityOfficerToolError(err error) error {
	var unresolved *securityofficer.RoleUnresolvedError
	if errors.As(err, &unresolved) {
		return qberrors.Wrap(err, qberrors.ErrUnavailable, "security officer check")
	}
	return qberrors.New(qberrors.ErrForbidden, "security officer check", "permission denied: "+err.Error())
}

// fullMethodPermission returns the (qrdb.v1.permission) option of the method
// named "/package.Service/Method", or "" when the method is unknown or
// declares none.
func fullMethodPermission(fullMethod string) string {
	name := strings.TrimPrefix(fullMethod, "/")
	i := strings.LastIndex(name, "/")
	if i < 0 {
		return ""
	}
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(name[:i] + "." + name[i+1:]))
	if err != nil {
		return ""
	}
	method, ok := desc.(protoreflect.MethodDescriptor)
	if !ok {
		return ""
	}
	return methodPermission(method)
}

// securityOfficerHTTP serves h only to the Security Officer when perm is
// reserved for it, and h itself otherwise.
func (m *Module) securityOfficerHTTP(perm qrdbsdk.Permission, h http.HandlerFunc) http.HandlerFunc {
	resource, action, _ := strings.Cut(string(perm), ":")
	if !securityofficer.Reserved(resource, action) {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if err := m.requireSecurityOfficer(r.Context(), perm); err != nil {
			var unresolved *securityofficer.RoleUnresolvedError
			if errors.As(err, &unresolved) {
				http.Error(w, "permission cannot be decided: the system Security Officer role is unresolved", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, "permission denied: "+string(perm), http.StatusForbidden)
			return
		}
		h(w, r)
	}
}
