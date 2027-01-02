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
	"context"
	"errors"

	"github.com/jeremyhahn/go-qrdb/pkg/auth/abac"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	ggrpc "google.golang.org/grpc"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	qbsealedwindow "github.com/jeremyhahn/go-quicbaas/pkg/api/sealedwindow"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// errGRPCOIDCProviderUnavailable indicates the IAM OIDC provider that signs and
// validates access tokens is not yet initialized. The gRPC authz path treats
// this as a token-validation failure rather than a server error.
var errGRPCOIDCProviderUnavailable = errors.New("oidc provider unavailable")

// grpcOIDCProviderGetter is the narrow accessor the gRPC authz wiring uses to
// reach the IAM OIDC provider that signs and validates every access token. It
// mirrors the REST authz getter so the same in-process provider validates
// tokens across REST, gRPC, QUIC, and MCP. buildPlatformValidator uses it to
// source the live JWKS and liveness backend for the platform-token Validator.
type grpcOIDCProviderGetter interface {
	GetOIDCProvider(ctx context.Context) (*iam.OIDCProvider, error)
}

// GRPCAuthzError wraps a failure that occurs while building or wiring the gRPC
// authorization gate (e.g. the OIDC provider that backs the platform-token
// Validator is unavailable). It carries the failing operation and the underlying
// cause.
type GRPCAuthzError struct {
	Op    string
	Cause error
}

func (e *GRPCAuthzError) Error() string {
	if e.Cause != nil {
		return "grpc authz: " + e.Op + ": " + e.Cause.Error()
	}
	return "grpc authz: " + e.Op
}

func (e *GRPCAuthzError) Unwrap() error { return e.Cause }

// AuthzGateConstructionError is returned when RequireAuthz=true and the
// authorization gate for a transport cannot be constructed (no OIDC
// provider, or the platform-token Validator failed to build). Under the
// refuse-to-start posture this error ABORTS daemon startup: a transport is
// never served with a silently-missing authorization gate. Gate
// construction happens in the post-unseal boot phase, where the OIDC /
// validator dependencies are guaranteed by ordering; while sealed, the
// sealed-window allowlist gates are the control and no authz gate exists.
type AuthzGateConstructionError struct {
	Transport string
	Op        string
	Cause     error
}

func (e *AuthzGateConstructionError) Error() string {
	msg := e.Transport + " authz gate construction: " + e.Op +
		" (RequireAuthz=true refuses to start without an enforcement gate)"
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

func (e *AuthzGateConstructionError) Unwrap() error { return e.Cause }

// grpcAuthorizationInterceptors builds the gRPC unary + stream authorization
// interceptors when RequireAuthz=true. Gate construction is FAIL-CLOSED:
// when RequireAuthz=true and the OIDC provider or the platform-token
// Validator cannot be built, a typed *AuthzGateConstructionError is
// returned and daemon startup ABORTS (refuse-to-start posture). It never
// returns (nil, nil, nil) under RequireAuthz. With RequireAuthz=false it
// returns (nil, nil, nil) and the gRPC chain adds no authorization gate —
// preserving the pre-authz behavior exactly. The same chain backs the
// Unix-domain-socket gRPC listener, so this builder covers both the gRPC
// and Unix transports in one place.
//
// Construction runs in the post-unseal boot phase (startGRPCServer runs
// after startService completes IAM init), so the OIDC / validator
// dependencies are guaranteed by ordering; while sealed, the sealed-window
// allowlist interceptors are the control and no authz gate exists.
//
// The interceptors authenticate through the SAME central platform-token
// Validator the REST gate uses (buildPlatformValidator): one Authorize call per
// request does offline signature / iss / aud / exp verification, the per-tenant
// liveness/revocation check, and caps the request by the token's scp. go-qrdb's
// authorizer (qrdbGRPCRBACAuthorizer: the embedded node's RBAC with its ABAC
// decorator) then decides; a request passes only when both allow.
func (s *Server) grpcAuthorizationInterceptors() (ggrpc.UnaryServerInterceptor, ggrpc.StreamServerInterceptor, error) {
	if s.config == nil || !s.config.Security.RequireAuthz {
		return nil, nil, nil
	}

	getter, ok := s.quicBaaSService.(grpcOIDCProviderGetter)
	if !ok {
		return nil, nil, &AuthzGateConstructionError{
			Transport: "grpc",
			Op:        "service does not expose an OIDC provider",
		}
	}
	if provider, err := getter.GetOIDCProvider(context.Background()); err != nil || provider == nil {
		if err == nil {
			err = errGRPCOIDCProviderUnavailable
		}
		return nil, nil, &AuthzGateConstructionError{
			Transport: "grpc",
			Op:        "resolve OIDC provider",
			Cause:     err,
		}
	}

	// Build the single central platform-token Validator and install the
	// validator-backed enforcement gate. One Validator call per request does
	// offline signature / iss / aud / exp verification, the offline scp ->
	// permission decision, and the per-tenant liveness/revocation check.
	validator, err := s.buildPlatformValidator(context.Background())
	if err != nil {
		return nil, nil, &AuthzGateConstructionError{
			Transport: "grpc",
			Op:        "build platform-token validator",
			Cause:     err,
		}
	}

	// Sealed-window authentication bypass (owner-approved contract): while
	// the barrier is sealed — a post-boot RE-SEAL, since this builder runs in
	// the post-unseal boot phase — the sealed-window allowlist IS the entire
	// control surface. The sealed-window interceptors ahead of this gate
	// already deny every off-allowlist method, and the gate itself admits the
	// allowlisted unseal-flow verbs WITHOUT authentication (a sealed IAM
	// plane cannot mint tokens), audited with reason "sealed-window
	// allowlist". Unsealed, the predicate is inert and enforcement is
	// unchanged. Same single probe instance as every other transport gate.
	sealedBypass := qbsealedwindow.NewAuthBypass(
		s.SealedWindowProbe(), s.OperationalProbe(),
		qbsealedwindow.NewLoggerAuditSink(s.logger))

	// go-qrdb decides each call the token's scp allows; the node is resolved
	// per call and a call before it is up fails closed.
	rbac := &qrdbGRPCRBACAuthorizer{server: s}

	return grpcapi.UnaryAuthorizationInterceptor(validator,
			grpcapi.WithSealedWindowAuthBypass(sealedBypass), grpcapi.WithRBACAuthorizer(rbac)),
		grpcapi.StreamAuthorizationInterceptor(validator,
			grpcapi.WithSealedWindowAuthBypass(sealedBypass), grpcapi.WithRBACAuthorizer(rbac)), nil
}

// qrdbGRPCRBACAuthorizer is go-qrdb's decision point for the gRPC and Unix
// gate: the embedded node's composed RBAC+ABAC authorizer recorded by
// nodeAuthorizerCapture, resolved per call because the node is built later
// than the gate. It is asked with the full qrdbsdk.Identity, so a token's
// verified scp reaches go-qrdb as ScopePermissions, and, for a user token,
// with the user record's stored attributes, so ABAC policies selected by
// user_attrs apply as they do on REST. Before the node is built it fails
// closed with QRDBNodeClientUnavailableError, and a user record it cannot read
// fails closed with GRPCUserAttributesUnavailableError.
type qrdbGRPCRBACAuthorizer struct{ server *Server }

var _ grpcapi.GRPCRBACAuthorizer = (*qrdbGRPCRBACAuthorizer)(nil)

// Authorize asks the embedded node's composed authorizer whether identity may
// perform action on resource, in the tenant bound to ctx, with the caller's
// stored user attributes.
func (a *qrdbGRPCRBACAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	authz := a.server.capturedNodeAuthorizer()
	if authz == nil {
		return &QRDBNodeClientUnavailableError{}
	}
	identity, err := a.server.withStoredUserAttributes(ctx, identity)
	if err != nil {
		return err
	}
	return authz.Authorize(ctx, identity, resource, action)
}

// GRPCUserAttributesUnavailableError reports that the gRPC gate could not read
// the caller's user record to give go-qrdb its stored attributes. The call is
// refused; it is not a denial, so the gate answers Unavailable.
type GRPCUserAttributesUnavailableError struct {
	Cause error
}

// grpcArgumentAuthorizer is the authorizer the gRPC IAM handlers ask for the
// permissions a user write's own arguments demand. It is the gate's
// qrdbGRPCRBACAuthorizer, so the handler decides on the same stored user
// identity as the gate; it is nil until the node's authorizer is built, which
// the handlers refuse.
func (s *Server) grpcArgumentAuthorizer() qrdbsdk.Authorizer {
	if s.capturedNodeAuthorizer() == nil {
		return nil
	}
	return &qrdbGRPCRBACAuthorizer{server: s}
}

func (e *GRPCUserAttributesUnavailableError) Error() string {
	if e.Cause == nil {
		return "grpc authz: user attributes unavailable"
	}
	return "grpc authz: user attributes unavailable: " + e.Cause.Error()
}

func (e *GRPCUserAttributesUnavailableError) Unwrap() error { return e.Cause }

var errGRPCIdentityStoreUnavailable = errors.New("identity store unavailable")

// withStoredUserAttributes returns identity as the user its token uid names
// stands now: the roles the record holds directly or through a role binding in
// the user's own tenant, its attributes, and no scope grants.
// go-qrdb's middleware loads the user record for REST; this gate bypasses
// that middleware, so the record is loaded here, and ABAC policies selected
// by user attributes apply alike. A user token's scp was resolved from the
// roles the user held at issuance, and go-qrdb treats ScopePermissions as
// additive grants, so a user identity carries none: the validator already
// enforces scp as the ceiling, and go-qrdb decides on the current roles, so a
// role revoked, or a binding removed, after issuance no longer authorizes. A token with no uid
// (a service or app token) keeps its scope grants; the node's authorizer
// (tokenAttributesAuthorizer) ignores any role it carries. Every token's
// identity carries auth.WithTokenAttributes' constant entry, so a policy that
// denies on a missing attribute refuses a user without attributes and a
// service. An identity no token authenticated is returned as is. A
// lookup that fails refuses the call. The caller's identity is never mutated;
// Subject, TenantID and Metadata are kept.
func (s *Server) withStoredUserAttributes(ctx context.Context, identity *qrdbsdk.Identity) (*qrdbsdk.Identity, error) {
	if !auth.IsTokenSubject(identity) {
		return identity, nil
	}
	uid := auth.SubjectFromIdentity(identity).UserID
	if uid == 0 {
		return auth.WithTokenAttributes(identity, nil), nil
	}
	accessor, ok := s.quicBaaSService.(identityStoreAccessor)
	if !ok {
		return nil, &GRPCUserAttributesUnavailableError{Cause: errGRPCIdentityStoreUnavailable}
	}
	store, err := accessor.GetIdentityStore(ctx)
	if err != nil {
		return nil, &GRPCUserAttributesUnavailableError{Cause: err}
	}
	if store == nil {
		return nil, &GRPCUserAttributesUnavailableError{Cause: errGRPCIdentityStoreUnavailable}
	}
	user, err := store.GetUser(ctx, identity.TenantID, uid)
	if err != nil {
		return nil, &GRPCUserAttributesUnavailableError{Cause: err}
	}
	if user == nil {
		return nil, &GRPCUserAttributesUnavailableError{Cause: errGRPCIdentityStoreUnavailable}
	}
	stored := auth.WithTokenAttributes(identity, user.Attributes)
	stored.Roles = iam.EffectiveRoleIDs(user)
	stored.ScopePermissions = nil
	return stored, nil
}

// authorizeTokenAndStoredUser asks authz with the roles and scopes the identity
// presents and, for a user token, again with the stored user's current roles;
// both must allow. A role revoked after the token was minted thus no longer
// authorizes, and the stored record never widens what the token itself
// carries. The user record is loaded first, so both decisions see the stored
// attributes; a record that cannot be read is an outage, not a denial. A
// service token is asked once, without any user attribute, and an identity no
// token authenticated is asked once as it is.
func (s *Server) authorizeTokenAndStoredUser(ctx context.Context, authz qrdbsdk.Authorizer, identity *qrdbsdk.Identity, resource, action string) error {
	stored, err := s.withStoredUserAttributes(ctx, identity)
	if err != nil {
		return err
	}
	if auth.IsTokenSubject(identity) && !auth.IsUnboundTokenSubject(identity) {
		presented := auth.WithTokenAttributes(identity, stored.Attributes)
		if err := authz.Authorize(ctx, presented, resource, action); err != nil {
			return err
		}
	}
	return authz.Authorize(ctx, stored, resource, action)
}

// storedUserAuthorizer is the node authorizer with the stored-user re-check
// of authorizeTokenAndStoredUser.
type storedUserAuthorizer struct {
	server *Server
	node   qrdbsdk.Authorizer
}

func (a *storedUserAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	return a.server.authorizeTokenAndStoredUser(ctx, a.node, identity, resource, action)
}

// storedUserDenyAuthorizer returns an authorizer that denies exactly the
// callers policy denies, and allows every other one. The caller reaches policy
// as it reaches the node's own policies: with the stored-user re-check and the
// token attributes. A policy go-qrdb does not accept is an error.
func (s *Server) storedUserDenyAuthorizer(policy *qrdbsdk.ABACPolicy) (qrdbsdk.Authorizer, error) {
	decorated, err := abac.Decorate(allowUndenied{}, abac.WithPolicies([]*qrdbsdk.ABACPolicy{policy}))
	if err != nil {
		return nil, &GRPCAuthzError{Op: "compile deny rule", Cause: err}
	}
	return &storedUserAuthorizer{server: s, node: &tokenAttributesAuthorizer{inner: decorated}}, nil
}

// allowUndenied allows every call. storedUserDenyAuthorizer puts one deny rule
// in front of it, so that only the rule can refuse.
type allowUndenied struct{}

func (allowUndenied) Authorize(context.Context, *qrdbsdk.Identity, string, string) error { return nil }

// storedUserNodeAuthorizer resolves the authorizer the MCP handlers and the
// unified server's request-field check decide their further permissions with:
// the node authorizer with the stored-user re-check, or nil while the node
// authorizer is not yet captured.
func (s *Server) storedUserNodeAuthorizer() qrdbsdk.Authorizer {
	authz := s.capturedNodeAuthorizer()
	if authz == nil {
		return nil
	}
	return &storedUserAuthorizer{server: s, node: authz}
}
