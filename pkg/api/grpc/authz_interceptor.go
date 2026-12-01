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

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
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
// per-tenant liveness/revocation check. This REPLACES the prior online qrdb
// role-PDP two-step (validate token + authorize).
//
// On allow it returns the context enriched with the authenticated Subject
// reconstructed from the verified AuthorizedContext; on deny it returns a gRPC
// status error mapped by validatorGRPCStatus.
//
// The decision is default-deny under RequireAuthz: a public method bypasses; a
// missing token, an unmapped method, an invalid/inactive token, or a missing
// scope all reject the call. The gRPC metadata path carries no DPoP proof, so
// the empty dpopProof / htm / htu args are passed deliberately (see
// GRPCValidatorAuthorizer). A call with no bearer is decided by
// authorizeVerifiedCertificate: only a chain-verified client certificate,
// offered to an authorizer that has the certificate seam, can admit it.
func authorizeGRPCRequest(ctx context.Context, fullMethod string, authorizer GRPCValidatorAuthorizer, sealedBypass *sealedwindow.AuthBypass) (context.Context, error) {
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
	if sealedBypass.BypassesGRPC(fullMethod) {
		return ctx, nil
	}

	token := bearerFromContext(ctx)
	if token == "" {
		return authorizeVerifiedCertificate(ctx, fullMethod, authorizer)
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

	// Cross-tenant methods (the qrdb.v1 backup RPCs act on every tenant's
	// data): the permission alone is not enough, the caller must be the
	// system tenant. Fail closed when the authorizer returns no context.
	if isSystemTenantOnlyGRPCMethod(fullMethod) && (authzCtx == nil || authzCtx.TenantID != qrdbsdk.SystemTenantID) {
		return ctx, status.Error(codes.PermissionDenied, (&CrossTenantMethodError{Method: fullMethod}).Error())
	}

	return contextWithAuthorizedSubject(ctx, authzCtx), nil
}

// authorizeVerifiedCertificate decides a call that carries no bearer. It is
// admitted only when the authorizer has the certificate seam, the method is
// not IdentityGated (those verbs keep requiring a validated token), and the
// TLS handshake VERIFIED the peer's chain; the leaf is then checked against
// the method's mapped permission exactly as a bearer would be. Every other
// bearer-less call is MissingTokenError, as before.
func authorizeVerifiedCertificate(ctx context.Context, fullMethod string, authorizer GRPCValidatorAuthorizer) (context.Context, error) {
	missing := status.Error(codes.Unauthenticated, (&MissingTokenError{Method: fullMethod}).Error())
	certAuthorizer, ok := authorizer.(GRPCVerifiedCertificateAuthorizer)
	if !ok || qrdbIdentityGatedMethods[fullMethod] {
		return ctx, missing
	}
	leaf := verifiedPeerCertFromGRPC(ctx)
	if leaf == nil {
		return ctx, missing
	}
	resource, action, ok := grpcResourceAndAction(fullMethod)
	if !ok {
		return ctx, status.Error(codes.PermissionDenied, (&UnmappedMethodError{Method: fullMethod}).Error())
	}
	authzCtx, err := certAuthorizer.AuthorizeVerifiedCertificate(ctx, leaf, resource+":"+action)
	if err != nil {
		return ctx, validatorGRPCStatus(err)
	}
	return contextWithAuthorizedSubject(ctx, authzCtx), nil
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
	return ctx
}

// UnaryAuthorizationInterceptor enforces platform-token authorization on every
// unary RPC. It is installed only when RequireAuthz=true; when authz is off this
// interceptor is never added to the chain, so behavior is unchanged. Both the
// TCP gRPC listener and the Unix-domain-socket gRPC listener share this chain,
// so a single installation covers both the gRPC and Unix transports.
func UnaryAuthorizationInterceptor(authorizer GRPCValidatorAuthorizer, opts ...AuthzInterceptorOption) grpc.UnaryServerInterceptor {
	cfg := resolveAuthzInterceptorOptions(opts)
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		authedCtx, err := authorizeGRPCRequest(ctx, info.FullMethod, authorizer, cfg.sealedBypass)
		if err != nil {
			return nil, err
		}
		if err := authorizeGRPCRequestFields(ctx, info.FullMethod, req, authorizer, cfg.sealedBypass); err != nil {
			return nil, err
		}
		// A handler whose further grant depends on stored state decides it
		// with the same token and authorizer (requireCallerGrant).
		return handler(contextWithGrantChecker(authedCtx, authorizer), req)
	}
}

// authorizeGRPCRequestFields renders the further permissions a request's own
// fields demand (grpcRequestPermissions) after the method's grant has been
// decided. A public or sealed-window bypassed method, or one with no entry,
// needs nothing more. Each permission is decided by the same token authorizer
// as the method grant; a denial maps through validatorGRPCStatus, and a request
// the table cannot read is refused (fail closed).
func authorizeGRPCRequestFields(ctx context.Context, fullMethod string, req interface{}, authorizer GRPCValidatorAuthorizer, sealedBypass *sealedwindow.AuthBypass) error {
	// The table is consulted first: BypassesGRPC audits every admit it
	// makes, so it is asked only for a method that has an entry, and an
	// allowlisted unseal verb is never audited twice.
	fields, ok := grpcRequestPermissions[fullMethod]
	if !ok {
		return nil
	}
	if isPublicGRPCMethod(fullMethod) || sealedBypass.BypassesGRPC(fullMethod) {
		return nil
	}
	perms, err := fields(req)
	if err != nil {
		return status.Error(codes.PermissionDenied, "permission denied")
	}
	token := bearerFromContext(ctx)
	for _, perm := range perms {
		if _, err := authorizer.Authorize(ctx, token, perm.resource+":"+perm.action, "", "", ""); err != nil {
			return validatorGRPCStatus(err)
		}
	}
	return nil
}

// StreamAuthorizationInterceptor is the streaming counterpart of
// UnaryAuthorizationInterceptor. It authorizes the stream open and wraps the
// stream so downstream handlers observe the authenticated context.
func StreamAuthorizationInterceptor(authorizer GRPCValidatorAuthorizer, opts ...AuthzInterceptorOption) grpc.StreamServerInterceptor {
	cfg := resolveAuthzInterceptorOptions(opts)
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		authedCtx, err := authorizeGRPCRequest(ss.Context(), info.FullMethod, authorizer, cfg.sealedBypass)
		if err != nil {
			return err
		}
		if authedCtx != ss.Context() {
			ss = wrapServerStream(ss, authedCtx)
		}
		return handler(srv, ss)
	}
}
