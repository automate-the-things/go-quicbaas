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
	"fmt"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// UnmappedMethodError is returned by the gRPC PEP when a protected method has no
// qrdb-canonical permission mapping. Under RequireAuthz the gate is default-deny,
// so an unmapped protected surface is denied rather than admitted.
type UnmappedMethodError struct {
	Method string
}

func (e *UnmappedMethodError) Error() string {
	return "no qrdb permission mapping for gRPC method: " + e.Method
}

// MissingTokenError is returned when a protected gRPC method is invoked without
// an inbound bearer token.
type MissingTokenError struct {
	Method string
}

func (e *MissingTokenError) Error() string {
	return "authentication required for gRPC method: " + e.Method
}

// CrossTenantMethodError is returned when a gRPC method restricted to the
// system tenant is invoked by an identity of any other tenant.
type CrossTenantMethodError struct {
	Method string
}

func (e *CrossTenantMethodError) Error() string {
	return "gRPC method is restricted to the system tenant: " + e.Method
}

// bearerFromContext extracts the bearer token from the inbound "authorization"
// metadata ("Bearer <token>"). It returns the empty string when no token is
// present.
func bearerFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	values := md.Get("authorization")
	if len(values) == 0 {
		return ""
	}
	raw := values[0]
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "Bearer ") {
		return strings.TrimSpace(raw[7:])
	}
	return strings.TrimSpace(raw)
}

// authorizeGRPCRequest is the shared decision path for the unary and stream
// interceptors. It is the single gRPC (and Unix-over-gRPC) policy enforcement
// point, backed by the central platform-token Validator: ONE Authorize call does
// offline signature / iss / aud / exp verification, DPoP sender-constraint for
// cnf.jkt-bound tokens, the offline scp -> permission decision, and the
// per-tenant liveness/revocation check. The validator thus authenticates the
// token and caps it by scp; then go-qrdb's authorizer (cfg.rbac, the embedded
// node's RBAC with its ABAC decorator) decides for the token's subject, tenant
// and roles. Both must allow.
//
// On allow it returns the context enriched with the authenticated Subject
// reconstructed from the verified AuthorizedContext; on deny it returns a gRPC
// status error mapped by validatorGRPCStatus or rbacGRPCStatus.
//
// The decision is default-deny under RequireAuthz: a public method bypasses; a
// missing token, an unmapped method, an invalid/inactive token, or a missing
// scope all reject the call. The gRPC metadata path carries no DPoP proof, so
// the empty dpopProof / htm / htu args are passed deliberately (see
// GRPCValidatorAuthorizer).
func authorizeGRPCRequest(ctx context.Context, fullMethod string, authorizer GRPCValidatorAuthorizer, cfg authzInterceptorConfig) (context.Context, error) {
	if isPublicGRPCMethod(fullMethod) {
		return ctx, nil
	}

	// Sealed-window authentication bypass. WHILE the barrier is SEALED the
	// sealed-window allowlist IS the entire control surface: possession of
	// unseal material is the authorization, because a sealed IAM plane
	// cannot mint or validate tokens. The sealed-window interceptor ahead
	// of this gate already rejected every non-allowlisted method, so the
	// predicate only ever admits the allowlisted unseal-flow verbs — and it
	// emits an audit event (reason "sealed-window allowlist") on every
	// admit. Unsealed, the predicate is always false and enforcement below
	// is unchanged; the handlers keep their own credential checks (officer
	// cert + nonce verification) on the share-claim verbs.
	if cfg.sealedBypass.BypassesGRPC(fullMethod) {
		return ctx, nil
	}

	token := bearerFromContext(ctx)
	if token == "" {
		return ctx, status.Error(codes.Unauthenticated, (&MissingTokenError{Method: fullMethod}).Error())
	}

	// IdentityGated verbs (the qrdb barrier share-claim methods): any
	// AUTHENTICATED principal is admitted — the validator's scope-free
	// Validate path performs the full offline token validation and liveness
	// check without demanding a registered scp permission, and the HANDLER
	// enforces the real credential (registered-officer lookup, mTLS SPKI
	// thumbprint match, nonce signature verification). Exact parity with
	// qrdb's permission.IdentityGated sentinel. Fail closed: an authorizer
	// without the authenticated seam denies these verbs outright, and every
	// validation failure denies via validatorGRPCStatus like any other
	// decision.
	if qrdbIdentityGatedMethods[fullMethod] {
		authenticator, ok := authorizer.(GRPCValidatorAuthenticator)
		if !ok {
			return ctx, status.Error(codes.PermissionDenied, "permission denied")
		}
		authzCtx, err := authenticator.Validate(ctx, token, "", "", "")
		if err != nil {
			return ctx, validatorGRPCStatus(err)
		}
		// Fail closed: a validator that returns no context has bound no
		// subject, and binding a nil context would dereference it.
		if authzCtx == nil {
			return ctx, status.Error(codes.PermissionDenied, "permission denied")
		}
		return contextWithAuthorizedSubject(ctx, authzCtx), nil
	}

	resource, action, ok := grpcResourceAndAction(fullMethod)
	if !ok {
		return ctx, status.Error(codes.PermissionDenied, (&UnmappedMethodError{Method: fullMethod}).Error())
	}

	authzCtx, err := authorizer.Authorize(ctx, token, resource+":"+action, "", "", "")
	if err != nil {
		return ctx, validatorGRPCStatus(err)
	}
	// Fail closed before the subject is bound or RBAC is asked: an
	// authorizer that returns no context has authorized no one.
	if authzCtx == nil {
		return ctx, status.Error(codes.PermissionDenied, "permission denied")
	}

	// The token allows it; go-qrdb decides. The authenticated context binds
	// the caller's tenant, which go-qrdb's authorizer reads.
	authedCtx := contextWithAuthorizedSubject(ctx, authzCtx)
	if err := rbacAuthorize(authedCtx, cfg, authzCtx, resource+":"+action); err != nil {
		return ctx, err
	}
	// Cross-tenant methods (the qrdb.v1 backup RPCs act on every tenant's
	// data): the permission alone is not enough, the caller must be the
	// system tenant. Fail closed when the authorizer returns no context.
	if isSystemTenantOnlyGRPCMethod(fullMethod) && (authzCtx == nil || authzCtx.TenantID != qrdbsdk.SystemTenantID) {
		return ctx, status.Error(codes.PermissionDenied, (&CrossTenantMethodError{Method: fullMethod}).Error())
	}

	return authedCtx, nil
}

// contextWithAuthorizedSubject reconstructs the principal from the verified
// AuthorizedContext so the service-layer per-key authorization
// (auth.SubjectFromContext) sees an authenticated subject, and injects the
// tenant context key so the service / storage layer resolves row-level
// isolation from iam.TenantFromContext (the canonical RLS source), matching
// the REST and MCP validator-allow paths. Shared by the scoped Authorize
// path and the IdentityGated Validate path so both admit decisions produce
// identical downstream identity context.
func contextWithAuthorizedSubject(ctx context.Context, authzCtx *platformtoken.AuthorizedContext) context.Context {
	// The AuthorizedContext is the canonical post-validation identity;
	// Username carries the token name claim so principal matching by
	// username (in addition to ID) is preserved.
	ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            authzCtx.Subject,
		Username:      authzCtx.Username,
		TenantID:      authzCtx.TenantID,
		Roles:         authzCtx.Roles,
		Authenticated: true,
		Attributes:    make(map[string]interface{}),
		// The validated token's sub is the login name and its uid the
		// account; Username is only the token's name claim.
		IDKind: auth.SubjectIDKindOf(authzCtx.Subject),
		UserID: authzCtx.UserID,
	})

	// Only set the tenant key when the token carries a tenant; an empty
	// TenantID leaves single-tenant behavior unchanged.
	if authzCtx.TenantID != "" {
		ctx = tenantctx.WithTenant(ctx, authzCtx.TenantID)
	}
	// Bind the full verified identity, scopes included, so later checks
	// (argument authorization) see the same grant as the method check.
	ctx = qrdbsdk.WithIdentity(ctx, authorizedContextToQRDBIdentity(authzCtx))
	return ctx
}

// UnaryAuthorizationInterceptor enforces platform-token authorization on every
// unary RPC. It is installed only when RequireAuthz=true; when authz is off this
// interceptor is never added to the chain, so behavior is unchanged. Both the
// TCP gRPC listener and the Unix-domain-socket gRPC listener share this chain,
// so a single installation covers both the gRPC and Unix transports. The
// validator authenticates the token and caps it by scp, then go-qrdb's
// authorizer (WithRBACAuthorizer) decides; both must allow.
func UnaryAuthorizationInterceptor(authorizer GRPCValidatorAuthorizer, opts ...AuthzInterceptorOption) grpc.UnaryServerInterceptor {
	cfg := resolveAuthzInterceptorOptions(opts)
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		authedCtx, err := authorizeGRPCRequest(ctx, info.FullMethod, authorizer, cfg)
		if err != nil {
			return nil, err
		}
		if err := authorizeGRPCArguments(authedCtx, info.FullMethod, req, authorizer, cfg); err != nil {
			return nil, err
		}
		// A handler whose further grant depends on stored state decides it
		// with the same token and authorizer (requireCallerGrant).
		return handler(contextWithGrantChecker(authedCtx, authorizer), req)
	}
}

// roleAssignmentPermission is the permission the AssignRole verb declares.
const roleAssignmentPermission = "roles:assign"

// roleUnassignmentPermission is asked, after roles:assign, for an update that
// replaces a user's role list: the replacement can remove roles.
const roleUnassignmentPermission = "roles:unassign"

// rolesCarrier is a request that can carry a roles list.
type rolesCarrier interface {
	GetRoles() []string
}

// requireRolesAssign asks for roles:assign when the request carries roles. A
// user create or update that sets roles assigns them as surely as AssignRole
// does: without this, a caller holding only users:update could write the
// tenant Admin role into its own account. proto3 repeated fields have no
// presence, so an empty list means the request sets no roles.
func requireRolesAssign(req interface{}) []string {
	carrier, ok := req.(rolesCarrier)
	if !ok || len(carrier.GetRoles()) == 0 {
		return nil
	}
	return []string{roleAssignmentPermission}
}

// requireUserUpdateArguments is requireRolesAssign plus roles:unassign for a
// role list (it replaces the user's roles, so it can remove some), and the
// attributes and lifecycle rules. A user's attributes feed ABAC, so writing them is an
// authorization write like writing roles and needs roles:assign (asked once
// when the request carries both). Moving a user to "active" needs
// users:enable and to any other lifecycle users:disable, as REST's approve
// and reject routes declare, so users:update alone cannot approve or suspend
// a user.
func requireUserUpdateArguments(req interface{}) ([]string, error) {
	update, ok := req.(*iampb.UpdateUserRequest)
	if !ok || update == nil {
		return nil, fmt.Errorf("unexpected request type %T for UpdateUser", req)
	}
	perms := requireRolesAssign(update)
	if len(perms) > 0 {
		// The role list replaces the user's roles, so it can remove roles too.
		perms = append(perms, roleUnassignmentPermission)
	}
	if len(update.GetAttributes()) > 0 && len(perms) == 0 {
		perms = append(perms, roleAssignmentPermission)
	}
	if update.GetEmail() != "" || update.GetUsername() != "" || update.GetAuthMethods() != nil {
		// Changing a user's email, username or auth methods rebinds how the
		// account signs in (the username is the password-login handle and a
		// caller-resolution key); REST gates the same change on
		// tenants:create, with no self exemption.
		perms = append(perms, "tenants:create")
	}
	if update.GetLifecycle() == "" {
		return perms, nil
	}
	if update.GetLifecycle() == string(iam.LifecycleActive) {
		return append(perms, "users:enable"), nil
	}
	return append(perms, "users:disable"), nil
}

// requireUserCreateArguments is requireRolesAssign plus the attributes rule.
// A user's attributes feed ABAC, so setting them at create is an
// authorization write like setting roles, as for UpdateUser, and needs
// roles:assign (asked once when the request carries both). Without it a
// caller holding only users:create could create a user whose attributes
// match a privileged ABAC policy.
func requireUserCreateArguments(req interface{}) ([]string, error) {
	create, ok := req.(*iampb.CreateUserRequest)
	if !ok || create == nil {
		return nil, fmt.Errorf("unexpected request type %T for CreateUser", req)
	}
	perms := requireRolesAssign(create)
	if len(create.GetAttributes()) > 0 && len(perms) == 0 {
		perms = append(perms, roleAssignmentPermission)
	}
	return perms, nil
}

// grpcArgumentPermissions maps a full method name to the permissions its
// request arguments demand on top of the method's own permission. Each func
// returns an error for a request it cannot read (a nil or another type), so
// the call fails closed rather than passing with no further permission.
var grpcArgumentPermissions = map[string]func(req interface{}) ([]string, error){
	iampb.IAMService_CreateUser_FullMethodName: requireUserCreateArguments,
	iampb.IAMService_UpdateUser_FullMethodName: requireUserUpdateArguments,
	// A provider that provisions users on first login, links a federated
	// login to an existing account, or grants default roles to the users it
	// provisions hands out role membership, so setting any of those also
	// takes roles:assign. The REST provider routes never set them.
	//
	// Turning federated account linking on is administrative: a create or
	// update that sets allow_linking also needs federation_linking:manage.
	// The update applies allow_linking only when it is true, so false asks
	// for nothing more.
	iampb.FederationService_CreateProvider_FullMethodName: func(req interface{}) ([]string, error) {
		r, ok := req.(*iampb.CreateProviderRequest)
		if !ok || r == nil {
			return nil, fmt.Errorf("unexpected request type %T for CreateProvider", req)
		}
		return methodPermissionStrings(providerRequestPermissions(r.GetAutoProvision(), r.GetAllowLinking(), r.GetDefaultRoles())), nil
	},
	iampb.FederationService_UpdateProvider_FullMethodName: func(req interface{}) ([]string, error) {
		r, ok := req.(*iampb.UpdateProviderRequest)
		if !ok || r == nil {
			return nil, fmt.Errorf("unexpected request type %T for UpdateProvider", req)
		}
		return methodPermissionStrings(providerRequestPermissions(r.GetAutoProvision(), r.GetAllowLinking(), r.GetDefaultRoles())), nil
	},
	// Removing a federated sign-in from an account named by the caller also
	// takes tenants:delete, whatever the request, as the MCP handler asks:
	// gRPC has no exemption for the account's owner.
	iampb.FederationService_UnlinkAccount_FullMethodName: func(interface{}) ([]string, error) {
		return []string{"tenants:delete"}, nil
	},
	// Reading an export's status also takes tenants:read, whatever the
	// request, as the REST handler asks for another user's export: gRPC has
	// no exemption for the account's owner.
	iampb.IAMService_GetExportStatus_FullMethodName: func(interface{}) ([]string, error) {
		return []string{"tenants:read"}, nil
	},
}

// methodPermissionStrings renders each permission as "resource:action".
func methodPermissionStrings(perms []methodPermission) []string {
	if len(perms) == 0 {
		return nil
	}
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		out = append(out, p.resource+":"+p.action)
	}
	return out
}

// grpcArgumentPermissionsFor returns the extra permissions req demands for
// fullMethod, nil when the method has none, and an error when the method has
// an entry that cannot read req.
func grpcArgumentPermissionsFor(fullMethod string, req interface{}) ([]string, error) {
	permissionsFor, ok := grpcArgumentPermissions[fullMethod]
	if !ok {
		return nil, nil
	}
	return permissionsFor(req)
}

// authorizeGRPCArguments checks each argument-dependent permission of the
// request, after the method's own permission was granted. It fails closed: a
// request the table cannot read and a missing token are refused, and each
// permission the validator allows is then asked of go-qrdb's authorizer
// (cfg.rbac). ctx is the authenticated context authorizeGRPCRequest returned,
// so go-qrdb reads the caller's tenant from it. A public or sealed-window
// bypassed method needs nothing more; the table is consulted first because
// BypassesGRPC audits every admit it makes, so an allowlisted unseal verb is
// never audited twice.
func authorizeGRPCArguments(ctx context.Context, fullMethod string, req interface{}, authorizer GRPCValidatorAuthorizer, cfg authzInterceptorConfig) error {
	if _, ok := grpcArgumentPermissions[fullMethod]; !ok {
		return nil
	}
	if isPublicGRPCMethod(fullMethod) || cfg.sealedBypass.BypassesGRPC(fullMethod) {
		return nil
	}
	perms, err := grpcArgumentPermissionsFor(fullMethod, req)
	if err != nil {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	if len(perms) == 0 {
		return nil
	}
	token := bearerFromContext(ctx)
	if token == "" {
		return status.Error(codes.Unauthenticated, (&MissingTokenError{Method: fullMethod}).Error())
	}
	for _, perm := range perms {
		authzCtx, err := authorizer.Authorize(ctx, token, perm, "", "", "")
		if err != nil {
			return validatorGRPCStatus(err)
		}
		if err := rbacAuthorize(ctx, cfg, authzCtx, perm); err != nil {
			return err
		}
	}
	return nil
}

// StreamAuthorizationInterceptor is the streaming counterpart of
// UnaryAuthorizationInterceptor. It authorizes the stream open and wraps the
// stream so downstream handlers observe the authenticated context. As on the
// unary path, the token's scp and go-qrdb's authorizer must both allow.
func StreamAuthorizationInterceptor(authorizer GRPCValidatorAuthorizer, opts ...AuthzInterceptorOption) grpc.StreamServerInterceptor {
	cfg := resolveAuthzInterceptorOptions(opts)
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		authedCtx, err := authorizeGRPCRequest(ss.Context(), info.FullMethod, authorizer, cfg)
		if err != nil {
			return err
		}
		if authedCtx != ss.Context() {
			ss = wrapServerStream(ss, authedCtx)
		}
		return handler(srv, ss)
	}
}
