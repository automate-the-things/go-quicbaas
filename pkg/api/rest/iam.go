//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package rest

import (
	"context"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// IAMHandler handles all IAM-related REST API endpoints including
// OIDC, tenant management, user/group/role management, policies, and WebAuthn.
type IAMHandler struct {
	server *Server

	// selfSignedAuth authenticates mTLS clients via pinned SHA-256 cert thumbprint
	// (self_signed_tls_client_auth per RFC 8705 §2.2). Wired at startup.
	selfSignedAuth iam.MTLSClientAuthenticator

	// pkiAuth authenticates mTLS clients by verifying the cert chain against a
	// trusted root pool and matching Subject DN or SAN dNSName (tls_client_auth
	// per RFC 8705 §2.1). Wired at startup when an operator CA pool is available.
	pkiAuth iam.MTLSClientAuthenticator

	// tpmResolver classifies the peer certificate origin for amr/attest_method
	// claim enrichment. May be nil; defaults to AttestMethodManual when absent.
	tpmResolver *iam.TPMAttestationResolver
}

// IAMHandlerDependencies contains dependencies for the IAM handler.
type IAMHandlerDependencies struct {
	Server *Server
}

// NewIAMHandler creates a new IAM handler with the specified dependencies.
//
// The invite store is NOT constructed here. The one-time activation invite
// first-boot prints is written to the canonical PERSISTENT InviteStore owned by
// the IAM components (pkg/server/iam_init.go), and the invite endpoints resolve
// that same store lazily via getInviteStore — a previous fork that built a
// disjoint in-memory store here made the banner token permanently unredeemable.
func NewIAMHandler(deps IAMHandlerDependencies) *IAMHandler {
	return &IAMHandler{
		server: deps.Server,
	}
}

// RegisterRoutes registers all IAM routes on the provided router.
// Note: This expects the root router. OIDC endpoints are registered at root level,
// while IAM API endpoints are registered under /api/v1/iam and /api/v1/tenants.
func (h *IAMHandler) RegisterRoutes(router chi.Router) {
	// OIDC/OAuth discovery endpoints (public) - must be at root level per specs
	router.Get("/.well-known/openid-configuration", h.GetOIDCConfig)
	router.Get("/.well-known/oauth-authorization-server", h.GetOAuthASMetadata)         // RFC 8414
	router.Get("/.well-known/oauth-protected-resource", h.GetProtectedResourceMetadata) // RFC 9728
	router.Get("/.well-known/jwks.json", h.GetJWKS)

	// OAuth2/OIDC endpoints (public)
	router.Get("/oauth2/authorize", h.Authorize)
	// Token, Revoke and Introspect are rate-limited: each authenticates its
	// caller through ValidateClientSecret, so every unauthenticated attempt
	// costs a PBKDF2 derivation (#118 F1). They share one per-source-IP bucket
	// (middleware.go oauth2ClientAuthLimiter) because the capped resource is
	// total KDF CPU per source, not per-route fairness.
	//
	// These hand-written registrations are what the legacy in-process listener
	// serves, and Server.registerRoutes never binds GroupOAuth2Core, so the
	// spec-level wrappers (routes_iam.go) do not reach here — this path carries
	// its own. No request passes through both wrappers.
	//
	// token-mtls and userinfo are deliberately NOT limited: the former
	// authenticates by client certificate on the TLS handshake and the latter by
	// bearer token, so neither reaches the KDF as an anonymous caller.
	router.Post("/oauth2/token", RateLimitOAuth2ClientAuth(h.Token))
	router.Post("/oauth2/token-mtls", h.TokenMTLS) // RFC 8705 §5 mTLS alias
	router.Get("/oauth2/userinfo", h.UserInfo)
	router.Post("/oauth2/revoke", RateLimitOAuth2ClientAuth(h.Revoke))
	router.Post("/oauth2/introspect", RateLimitOAuth2ClientAuth(h.Introspect)) // RFC 7662 token introspection

	// Dynamic Client Registration (RFC 7591) + its management protocol
	// (RFC 7592). Registered as a group on the ROOT router of the legacy
	// in-process listener, which the unified-API-server architecture never
	// starts a listener for (pkg/server/lifecycle_rest.go startRESTServer);
	// it carries no authorization gate here. Live enforcement is the
	// module-only GroupOAuth2Register RouteSpecs (routes_iam.go): POST (create)
	// is frozen to tenants:create, and the presented platform token doubles as
	// the RFC 7591 initial access token. The three RFC 7592 management verbs
	// below are RouteAuthPublic in the frozen table: per RFC 7592 §2 their
	// credential is the per-client registration access token, which the
	// registrant holds instead of a platform token — a real, fail-closed gate
	// verified by constant-time comparison for that exact client_id
	// (IAMHandler.authorizeRegistrationAccess).
	router.Route("/oauth2/register", func(r chi.Router) {
		r.Post("/", h.RegisterDynamicClient)
		r.Get("/{client_id}", h.GetDynamicClient)
		r.Put("/{client_id}", h.UpdateDynamicClient)
		r.Delete("/{client_id}", h.DeleteDynamicClient)
	})

	// Token management endpoints (public). P3.3 dropped the module-surface
	// RouteSpecs for all four token-lifecycle verbs (routes_iam.go
	// apiAuthPublicRouteSpecs) because on a composed node xkms's module owns
	// the identical /api/v1/auth/{refresh,logout,validate,login/piv} paths as
	// part of its own session-login plane; a standalone (non-composed)
	// quicbaas deployment still needs them, so this hand-mount is
	// deliberately untouched. All four ALSO get a second, permanent mount
	// below at their IAM-namespaced homes (/api/v1/iam/{login/piv,refresh,
	// validate,logout}) so the module surface and the legacy listener agree
	// on where a composed node reaches them.
	router.Route("/api/v1/auth", func(r chi.Router) {
		r.Post("/refresh", h.RefreshToken)   // Refresh access token
		r.Post("/logout", h.Logout)          // Revoke access token
		r.Post("/validate", h.ValidateToken) // Validate access token

		// Unified login ceremony (mtls / fido2 / piv) — delegates to the
		// composed qrdb node via the LoginCeremony() facade. Public: the
		// ceremony itself authenticates (mtls handshake / signature).
		r.Post("/login/begin", h.CeremonyBeginLogin)
		r.Post("/login/finish", h.CeremonyFinishLogin)

		// Self-service registration (public — no auth required).
		// Gated by iam.self_service_registration.enabled in config. Begin
		// persists a tenant, an account and an Admin grant per request, so it
		// is limited per source (RateLimitSelfRegistrationBegin); the live
		// RouteSpec wraps it the same way, and a request takes one path.
		r.Post("/register/begin", RateLimitSelfRegistrationBegin(h.RegisterSelfBegin))
		r.Post("/register/finish", h.RegisterSelfFinish)
	})

	// OIDC-session PIV login (P3.3 de-collision): moved from
	// /api/v1/auth/login/piv, see the comment above and
	// routes_iam.go iamManagedRouteSpecs for the module-surface twin.
	router.Post("/api/v1/iam/login/piv", h.PIVLogin)

	// OIDC-session renewal (go-quicbaas#221): the same de-collision, for the
	// verb that renews what the login ceremony above minted. The module
	// surface is the only one a running node serves (startRESTServer binds no
	// listener of its own), so this mount is not what fixes #221 — the
	// RouteSpec in routes_iam.go is. It exists so the two surfaces do not
	// disagree about where renewal lives, exactly as login/piv does above: a
	// client written against one must not 404 against the other.
	router.Post("/api/v1/iam/refresh", h.RefreshToken)

	// OIDC-session validate + logout (go-quicbaas#256): the same
	// de-collision, for the two verbs #221 left behind. xkms's module
	// registers GET (not POST) /api/v1/auth/validate, so the SPA's POST
	// matched no route on a composed node and go-qrdb's router-wide auth
	// middleware answered 401 no_peer_cert — the daemon rejecting a bearer it
	// had just minted. Logout did reach xkms's handler but redeemed against
	// xkms's token store, so a quicbaas-minted session was never revoked. As
	// with refresh above, the RouteSpecs in routes_iam.go are what a running
	// node serves; these mounts keep the two surfaces from disagreeing.
	router.Post("/api/v1/iam/validate", h.ValidateToken)
	router.Post("/api/v1/iam/logout", h.Logout)

	// Federated authentication endpoints (public)
	RegisterFederationAuthRoutes(router, h)

	// IAM Management API (protected)
	// Note: We register directly under /api/v1/tenants and /api/v1/iam
	// to avoid conflicting with the main /api/v1 route block in server.go

	// Tenants management
	router.Route("/api/v1/tenants", func(r chi.Router) {
		// This group is registered at the ROOT router of the legacy in-process
		// listener, which the unified-API-server architecture never starts a
		// listener for (pkg/server/lifecycle_rest.go startRESTServer); it
		// carries no authorization gate here. Live enforcement for the
		// tenant-management surface is the module-only GroupIAM RouteSpecs
		// (routes_iam.go), frozen to the tenants:*/tenant_barrier:* permission
		// families, served through go-qrdb's unified-server authorizer via BindRoute.
		//
		// The WebAuthn ceremony no longer lives on this mount: the xkms-native
		// mount under /api/v1/iam/{tenant_id}/webauthn is the single
		// tenant-scoped ceremony surface, and browser login rides the unified
		// ceremony at /api/v1/auth/login/{begin,finish} (RouteAuthPublic).
		r.Get("/", h.ListTenants)
		r.Post("/", h.CreateTenant)
		r.Get("/{tenant_id}", h.GetTenant)
		r.Put("/{tenant_id}", h.UpdateTenant)
		r.Delete("/{tenant_id}", h.DeleteTenant)
		r.Patch("/{tenant_id}/quotas", h.UpdateTenantEngineQuotas)
		r.Patch("/{tenant_id}/entitlements", h.UpdateTenantEngineEntitlements)
		r.Post("/{tenant_id}/provision", h.ProvisionTenant)

		// Per-tenant barrier lifecycle (delegates to the embedded qrdb node via
		// the broker's TenantBarrierServicer facade). Authorized as the
		// tenant_barrier resource (see pepSpecialRules), tenant-scoped.
		// The IAM route group is registered outside the standard BodyLimitMiddleware
		// group (pkg/api/rest/server.go), so body limiting is applied explicitly here
		// using the same MaxBodySize knob as the standard API routes.
		r.Route("/{tenant_id}/barrier", func(r chi.Router) {
			r.Use(BodyLimitMiddleware(h.server.config.MaxBodySize))
			r.Post("/init", h.server.HandleTenantBarrierInit)
			r.Post("/unseal", h.server.HandleTenantBarrierUnseal)
			r.Post("/unseal-share", h.server.HandleTenantBarrierUnsealShare)
			r.Post("/seal", h.server.HandleTenantBarrierSeal)
			r.Get("/status", h.server.HandleTenantBarrierStatus)
			r.Post("/enable-encryption", h.server.HandleTenantBarrierEnableEncryption)
		})

		// Tenant-scoped resources
		r.Route("/{tenant_id}/users", func(r chi.Router) {
			r.Get("/", h.ListUsers)
			r.Post("/", h.CreateUser)
			r.Get("/{user_id}", h.GetUser)
			r.Put("/{user_id}", h.UpdateUser)
			r.Delete("/{user_id}", h.DeleteUser)
			r.Post("/{user_id}/roles", h.AssignRole)
			r.Delete("/{user_id}/roles/{role}", h.RevokeRole)
			r.Get("/{user_id}/role-bindings", h.ListUserRoleBindings)
			r.Post("/{user_id}/role-bindings", h.AddUserRoleBinding)
			r.Delete("/{user_id}/role-bindings/{role}", h.RemoveUserRoleBinding)

			// User sessions (tenant-scoped). GET/DELETE on the collection are
			// the parameterized admin surface the SDK Session List/RevokeAll
			// verbs target on REST (gRPC parity: SessionService
			// ListSessions/RevokeAllSessions).
			r.Route("/{user_id}/sessions", func(r chi.Router) {
				r.Get("/", h.ListUserSessions)
				r.Post("/", h.CreateSession)
				r.Delete("/", h.RevokeAllUserSessions)
			})

			// GDPR routes (nested under user)
			r.Route("/{user_id}/gdpr", func(userRouter chi.Router) {
				RegisterGDPRRoutes(userRouter, h)
			})

			// MFA endpoints (nested under user)
			r.Route("/{user_id}/mfa", func(r chi.Router) {
				r.Get("/", h.GetMFAStatus)
				r.Delete("/", h.DisableMFA)
				r.Post("/enroll", h.BeginMFAEnrollment)
				r.Post("/verify", h.CompleteMFAEnrollment)
				r.Delete("/enroll/{enrollment_id}", h.CancelMFAEnrollment)
				r.Post("/challenge", h.BeginMFAChallenge)
				r.Post("/verify-challenge", h.VerifyMFAChallenge)
				r.Get("/backup-codes", h.GetBackupCodeStatus)
				r.Post("/backup-codes", h.GenerateBackupCodes)
			})

			// WebAuthn credential administration (nested under user).
			// Administrative verbs over another user's authenticators —
			// the only surface that can see or remove a stored credential.
			r.Route("/{user_id}/webauthn/credentials", func(r chi.Router) {
				r.Get("/", h.ListUserWebAuthnCredentials)
				r.Delete("/", h.DeleteUserWebAuthnCredentials)
				r.Delete("/{credential_id}", h.DeleteUserWebAuthnCredential)
			})

			// Federation identity link routes (nested under user)
			r.Route("/{user_id}/links", func(r chi.Router) {
				r.Post("/", h.LinkAccount)
				r.Get("/", h.GetUserLinks)
				r.Delete("/{provider_id}", h.UnlinkAccount)
			})
		})

		r.Route("/{tenant_id}/roles", func(r chi.Router) {
			r.Get("/", h.ListRoles)
			r.Post("/", h.CreateRole)
			// Registered ahead of the {role_id} patterns: "reconcile" is a
			// literal segment, never a role identifier.
			r.Post("/reconcile", h.ReconcileRoles)
			// Registered ahead of the {role_id} patterns: "by-name" is a
			// literal segment, never a role identifier.
			r.Get("/by-name/{name}", h.GetRoleByName)
			r.Get("/{role_id}", h.GetRole)
			r.Put("/{role_id}", h.UpdateRole)
			r.Delete("/{role_id}", h.DeleteRole)
		})

		r.Route("/{tenant_id}/apps", func(r chi.Router) {
			r.Get("/", h.ListApps)
			r.Post("/", h.RegisterApp)
			r.Get("/{client_id}", h.GetApp)
			r.Put("/{client_id}", h.UpdateApp)
			r.Delete("/{client_id}", h.DeleteApp)
			r.Post("/{client_id}/rotate-secret", h.RotateSecret)
		})

		r.Route("/{tenant_id}/policies", func(r chi.Router) {
			r.Get("/", h.ListPolicies)
			r.Post("/", h.CreatePolicy)
			r.Get("/{policy_name}", h.GetPolicy)
			r.Put("/{policy_name}", h.UpdatePolicy)
			r.Delete("/{policy_name}", h.DeletePolicy)
			r.Post("/validate", h.ValidatePolicy)
			r.Post("/test", h.TestPolicy)
			r.Post("/simulate", h.SimulatePolicy)
			r.Post("/effective-permissions", h.GetEffectivePermissions)
		})

		// Federation provider management (tenant-scoped)
		r.Route("/{tenant_id}/providers", func(r chi.Router) {
			r.Post("/", h.RegisterProvider)
			r.Get("/", h.ListProviders)
			r.Get("/{provider_id}", h.GetProvider)
			r.Put("/{provider_id}", h.UpdateProvider)
			r.Delete("/{provider_id}", h.DeleteProvider)
		})
	})

	// Invite activation endpoints (public — no auth required).
	// These are intentionally outside the /api/v1/iam auth block so that
	// new users can activate before they have a session token.
	// The tenant is part of the path because invitations live in that tenant's
	// own store: a token issued for one tenant is not present in another's, so
	// the store cannot be resolved without knowing which tenant to ask. That is
	// what makes isolation structural — a token replayed against the wrong
	// tenant is not found at all, indistinguishable from one that never
	// existed, rather than being found and then rejected by a check.
	//
	// It costs the invited user nothing: the link is generated server-side and
	// carries the tenant, exactly as it already carries the token.
	router.Route("/api/v1/iam/{tenant_id}/invites", func(r chi.Router) {
		r.Get("/{token}", h.GetInvite)
		r.Post("/{token}/activate/fido2/begin", h.ActivateFIDO2Begin)
		r.Post("/{token}/activate/fido2/finish", h.ActivateFIDO2Finish)
		r.Post("/{token}/activate/piv", h.ActivatePIV)
	})

	// IAM utility endpoints (not tenant-scoped)
	router.Route("/api/v1/iam", func(r chi.Router) {
		// This group is registered at the ROOT router of the legacy
		// in-process listener (like /api/v1/tenants above); it carries no
		// authorization gate here. Live enforcement for the sessions / audit /
		// PEP-check / approval surface is the module-only GroupIAM RouteSpecs
		// (routes_iam.go, authz_iam_utility expectations frozen into
		// routes_permissions_generated.go), served through BindRoute's
		// go-qrdb's unified-server authorizer via BindRoute. EVERY route in this group is a
		// RouteAuthPermission entry — there is no anonymous surface here.
		// The login UI does not enumerate tenants; the operator types the
		// organization id, so no pre-auth tenant listing exists to leak one
		// tenant's namespace to another.

		// Admin approval/rejection for pending self-registered users.
		// Requires Admin@system scope; tenant_id passed as query parameter.
		r.Post("/users/{user_id}/approve", h.ApproveUser)
		r.Post("/users/{user_id}/reject", h.RejectUser)

		r.Post("/validate-client", h.ValidateClient)
		// PEP (Policy Enforcement Point) endpoints
		r.Post("/check", h.CheckAccess)
		r.Post("/check/batch", h.BatchCheckAccess) // Also support /check/batch path
		r.Post("/batch-check", h.BatchCheckAccess)

		// Audit endpoints
		r.Get("/audit", h.ListAuditEvents)
		r.Get("/audit/{id}", h.GetAuditEvent)
		r.Post("/audit", h.RecordAuditEvent)
		r.Delete("/audit", h.DeleteOldAuditEvents)

		// Session management endpoints
		r.Get("/sessions", h.ListSessions)
		r.Delete("/sessions", h.RevokeAllSessions)
		r.Get("/sessions/{id}", h.GetSession)
		r.Delete("/sessions/{id}", h.RevokeSession)
		r.Post("/sessions/revoke-others", h.RevokeOtherSessions)
	})

	// Register delegated admin routes
	RegisterAdminRoutes(router, h)

	// /api/v1/iam/{tenant_id}/webauthn/* is registered ONCE, by the module
	// route table (routes_iam.go iamManagedRouteSpecs), and served by
	// moduleWebAuthnHandler. It is deliberately absent here: a second mount on
	// this router would make a tenant-scoped security path answerable by two
	// handlers chosen by initialization order (#529).
}

// Type aliases to iam package interfaces.
// These are used by the REST handlers to interact with IAM functionality.

// TenantManager interface defines tenant management operations.
type TenantManager = iam.TenantManager

// IdentityStore is the identity store for user/group/role management.
type IdentityStore = iam.IdentityStore

// PolicyEngine is the policy engine for ABAC policy management.
type PolicyEngine = iam.PolicyEngine

// AppManager manages OAuth2 applications.
type AppManager = iam.AppManager

// OIDCProvider handles OIDC operations.
type OIDCProvider = iam.OIDCProvider

// WebAuthnManager handles WebAuthn operations.
type WebAuthnManager = service.WebAuthnManager

// logAuditEvent logs an audit event for IAM operations.
// It fails silently if the audit logger is not available.
func (h *IAMHandler) logAuditEvent(ctx context.Context, tenantID string, eventType iam.AuditEventType, category iam.AuditCategory, action string, outcome iam.AuditOutcome, resource *iam.AuditResource, details map[string]interface{}) {
	// Get audit logger from service
	auditLogger, ok := h.server.service.(interface {
		GetAuditLogger(ctx context.Context) (iam.AuditLogger, error)
	})
	if !ok {
		return
	}

	logger, err := auditLogger.GetAuditLogger(ctx)
	if err != nil || logger == nil {
		return
	}

	event := &iam.AuditEvent{
		ID:        uuid.New().String(),
		TenantID:  tenantID,
		Timestamp: time.Now().UTC(),
		EventType: eventType,
		Category:  category,
		Action:    action,
		Outcome:   outcome,
		Resource:  resource,
		Details:   details,
	}

	// Log asynchronously to avoid blocking the request
	logger.LogAsync(event)
}
