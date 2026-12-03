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

package grpc

import (
	"context"
	"strings"
	"sync/atomic"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// requireCallerTenant refuses a request whose tenant_id is not the caller's
// own tenant. The tenant_id field is caller-supplied, so it is honoured only
// as tenantctx.Target allows: a tenantless caller is refused, and the system
// tenant gets no lift into another tenant (#1150).
func requireCallerTenant(ctx context.Context, op, tenantID string) error {
	_, err := targetTenant(ctx, op, tenantID)
	return err
}

// targetTenant is requireCallerTenant for a handler that also needs the tenant
// it resolved: an empty request names the caller's own tenant, which is
// returned in its place.
func targetTenant(ctx context.Context, op, tenantID string) (string, error) {
	resolved, err := tenantctx.Target(ctx, op, tenantID)
	if err != nil {
		return "", toProtoError(err)
	}
	return resolved, nil
}

// RoleReader resolves a role of a tenant by ID. The identity store is one.
type RoleReader interface {
	GetRole(ctx context.Context, tenantID, roleID string) (*iam.Role, error)
}

// RoleReaderFunc returns the role reader when a request needs it; the identity
// store may come up after the gRPC chain is built.
type RoleReaderFunc func(ctx context.Context) (RoleReader, error)

// tenantAuthorizerHolder boxes the process decider so it can live in an
// atomic.Pointer.
type tenantAuthorizerHolder struct{ authz qrdbsdk.Authorizer }

var (
	processTenantAuthorizer atomic.Pointer[tenantAuthorizerHolder]
	processTenantRoleReader atomic.Pointer[RoleReaderFunc]
)

// SetTenantAuthorizer installs the decider the Federation service uses to
// answer a permission for the request identity in a named tenant: the second
// check a system-tenant admin passes before it acts in that tenant, and every
// role-ceiling decision (owner decisions, #2866). Nil leaves the service fail
// closed: such requests are answered Unavailable.
func SetTenantAuthorizer(authz qrdbsdk.Authorizer) {
	if authz == nil {
		processTenantAuthorizer.Store(nil)
		return
	}
	processTenantAuthorizer.Store(&tenantAuthorizerHolder{authz: authz})
}

// SetTenantRoleReader installs the role reader the Federation role ceiling
// resolves a provider's role IDs with. Nil leaves the ceiling fail closed.
func SetTenantRoleReader(read RoleReaderFunc) {
	if read == nil {
		processTenantRoleReader.Store(nil)
		return
	}
	processTenantRoleReader.Store(&read)
}

// tenantAuthorizer is the server's own decider when one is set, else the
// process decider.
func (s *FederationServer) tenantAuthorizer() qrdbsdk.Authorizer {
	if s.tenantAuthz != nil {
		return s.tenantAuthz
	}
	if h := processTenantAuthorizer.Load(); h != nil {
		return h.authz
	}
	return nil
}

// tenantRoleReader is the server's own role reader when one is set, else the
// process role reader.
func (s *FederationServer) tenantRoleReader() RoleReaderFunc {
	if s.roleReader != nil {
		return s.roleReader
	}
	if f := processTenantRoleReader.Load(); f != nil {
		return *f
	}
	return nil
}

// federationTargetTenant resolves the tenant a Federation request names and
// returns the context bound to it. One cross-tenant admin rule holds on every
// transport (owner decision, #2866): a system-tenant admin may act in a named
// tenant, subject to a second permission check in that tenant, and to the
// role ceiling where the request binds roles. tenantctx.AdminTarget resolves
// the tenant (a non-system caller still gets only its own); when the tenant
// is not the caller's, resource:action — the method's own permission — is
// decided for the request identity in the target tenant. A refusal is
// PermissionDenied. This is the REST urlTenant rule; every other gRPC service
// keeps requireCallerTenant.
func (s *FederationServer) federationTargetTenant(ctx context.Context, op, tenantID, resource, action string) (context.Context, string, error) {
	lifted, target, err := tenantctx.AdminTarget(ctx, op, tenantID)
	if err != nil {
		return nil, "", toProtoError(err)
	}
	caller, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return nil, "", toProtoError(err)
	}
	if target != caller {
		if err := s.authorizeInTenant(ctx, target, resource, action); err != nil {
			return nil, "", err
		}
	}
	return lifted, target, nil
}

// authorizeInTenant decides resource:action for the request identity with the
// decision bound to tenantID.
func (s *FederationServer) authorizeInTenant(ctx context.Context, tenantID, resource, action string) error {
	authz := s.tenantAuthorizer()
	if authz == nil {
		return status.Error(codes.Unavailable, "the tenant permission decider is not configured")
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	if err := authz.Authorize(qrdbsdk.ContextWithTenant(ctx, tenantID), identity, resource, action); err != nil {
		return status.Errorf(codes.PermissionDenied, "%s:%s is required in the requested tenant", resource, action)
	}
	return nil
}

// providerRoleIDs lists the roles a provider binds to the users it federates:
// its DefaultRoles and the roles its claim mappings map IdP groups to.
func providerRoleIDs(p *iam.ExternalProvider) []string {
	if p == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, id := range p.DefaultRoles {
		add(id)
	}
	if p.ClaimMappings != nil {
		for _, m := range p.ClaimMappings.GroupRoleMappings {
			add(m.RoleID)
		}
	}
	return ids
}

// checkProviderRoleCeiling bounds a provider's roles by the caller's grants in
// tenantID: every permission of every role the provider binds must be one the
// caller holds there. It applies to every caller, the system admin included,
// with no exemption (owner decision, #2866). A refusal is PermissionDenied and
// is returned before anything is written.
func (s *FederationServer) checkProviderRoleCeiling(ctx context.Context, tenantID string, p *iam.ExternalProvider) error {
	roleIDs := providerRoleIDs(p)
	if len(roleIDs) == 0 {
		return nil
	}
	authz := s.tenantAuthorizer()
	read := s.tenantRoleReader()
	if authz == nil || read == nil {
		return status.Error(codes.Unavailable, "the role ceiling is not configured")
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	roles, err := read(ctx)
	if err != nil || roles == nil {
		return status.Error(codes.Unavailable, "the role ceiling cannot read roles")
	}
	var permissions []string
	for _, id := range roleIDs {
		role, err := roles.GetRole(ctx, tenantID, id)
		if err != nil {
			return toProtoError(err)
		}
		if role != nil {
			permissions = append(permissions, role.Permissions...)
		}
	}
	decideCtx := qrdbsdk.ContextWithTenant(ctx, tenantID)
	if err := iam.CheckRoleCeiling(permissions, func(resource, action string) error {
		return authz.Authorize(decideCtx, identity, resource, action)
	}); err != nil {
		return status.Error(codes.PermissionDenied, "the provider's roles grant permissions the caller does not hold in the requested tenant")
	}
	return nil
}
