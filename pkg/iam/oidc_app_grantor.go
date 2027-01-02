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

package iam

import (
	"context"
	"errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

var (
	// ErrScopeNotGrantable is the coded sentinel ScopeNotGrantableError
	// unwraps to: the caller asked to grant a permission it does not hold.
	ErrScopeNotGrantable = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.update",
		Err:  &IAMMessageError{Message: "application update grants a scope the caller does not hold"},
	}

	// ErrGrantorUnresolved is the coded sentinel GrantorUnresolvedError
	// unwraps to: the caller's permissions could not be resolved, so no
	// permission scope may be granted and no credential changed.
	ErrGrantorUnresolved = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.update",
		Err:  &IAMMessageError{Message: "application update needs the caller's permissions and they cannot be resolved"},
	}

	// ErrAppCredentialNotGranted is the coded sentinel
	// AppCredentialGrantError unwraps to: the caller changes a client's
	// credential without the tenant-level grant that takes.
	ErrAppCredentialNotGranted = &dberrors.QBError{
		Code: dberrors.ErrForbidden,
		Op:   "iam.app.update",
		Err:  &IAMMessageError{Message: "application update changes the client's credential without the grant for it"},
	}
)

// AppCredentialPermission is the tenant-level permission the secret rotation
// routes take.
const AppCredentialPermission = "tenants:update"

// AppCredentialUpdatePermission is the tenant-level permission a caller on a
// network transport needs for an update that changes a client's credential: its
// authentication method, its certificate pin, its JWK Set or the address of
// that set. Such an update can replace the certificates a client logs in with,
// so it takes the permission that registers a tenant's login material.
const AppCredentialUpdatePermission = "tenants:create"

// AppCredentialGrantError reports that an application update changed the
// client's credential and the caller does not hold Permission in the client's
// tenant. The application is unchanged.
type AppCredentialGrantError struct {
	// ClientID is the application the update targeted.
	ClientID string
	// Permission is the grant the caller does not hold.
	Permission string
}

// Error implements error.
func (e *AppCredentialGrantError) Error() string {
	return "iam: changing the credential of client " + e.ClientID + " needs " + e.Permission
}

// Unwrap returns ErrAppCredentialNotGranted so callers can match the coded
// sentinel.
func (e *AppCredentialGrantError) Unwrap() error {
	return ErrAppCredentialNotGranted
}

// appCaller is the kind of caller an application change comes from. It
// decides which checks a change of the client's credential takes. Submitted
// scopes are gated for every kind.
type appCaller int

const (
	// appCallerNetwork is a principal on a network transport: a credential
	// change needs the client's scopes and AppCredentialUpdatePermission.
	appCallerNetwork appCaller = iota
	// appCallerRegistration is a client managing its own registration
	// (RFC 7592): a credential change needs the client's scopes, and a
	// certificate client may not switch itself to a method that needs a
	// secret.
	appCallerRegistration
	// appCallerEmbedded is code that links the SDK, which is the grant: a
	// credential change needs an identity and no permission.
	appCallerEmbedded
)

// authorizeCredentialChange checks a change of clientID's credential, whose
// scopes are scopes after the change, for a caller of the given kind.
func (m *AppManager) authorizeCredentialChange(ctx context.Context, caller appCaller, tenantID, clientID string, scopes []string) error {
	if caller == appCallerEmbedded {
		if grantorIdentity(ctx) == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no caller identity"}
		}
		return nil
	}
	if err := m.authorizeScopeGrant(ctx, tenantID, clientID, scopes); err != nil {
		return err
	}
	if caller == appCallerRegistration {
		return nil
	}
	err := m.authorizePermissions(ctx, tenantID, clientID, []string{AppCredentialUpdatePermission})
	var refused *ScopeNotGrantableError
	if errors.As(err, &refused) {
		return &AppCredentialGrantError{ClientID: clientID, Permission: AppCredentialUpdatePermission}
	}
	return err
}

// ScopeNotGrantableError reports that an application update submitted a
// permission scope the calling identity's qrdb effective permissions do not
// cover. The whole update is refused and the application is unchanged.
type ScopeNotGrantableError struct {
	// ClientID is the application the update targeted.
	ClientID string
	// Scope is the first submitted permission scope the caller does not hold.
	Scope string
}

// Error implements error.
func (e *ScopeNotGrantableError) Error() string {
	return "iam: caller may not grant scope " + e.Scope + " to client " + e.ClientID
}

// Unwrap returns ErrScopeNotGrantable so callers can match the coded sentinel.
func (e *ScopeNotGrantableError) Unwrap() error {
	return ErrScopeNotGrantable
}

// GrantorUnresolvedError reports that an application update carried
// permission scopes, or changed the client's credential, but the caller's
// authority could not be resolved: no
// identity in the context, no qrdb RBAC client, an RBAC error, or, for a
// bearer-token caller, no verified user ID, no user lookup, a lookup error or
// no stored user. The gate fails closed, so the update is refused and the
// application is unchanged.
type GrantorUnresolvedError struct {
	// ClientID is the application the update targeted.
	ClientID string
	// Reason says which part of the resolution was missing.
	Reason string
	// Cause is the RBAC or user lookup error, when there was one.
	Cause error
}

// Error implements error.
func (e *GrantorUnresolvedError) Error() string {
	msg := "iam: cannot authorize the update of client " + e.ClientID + ": " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns ErrGrantorUnresolved, so the refusal is coded permission
// denied, followed by the RBAC cause when there was one.
func (e *GrantorUnresolvedError) Unwrap() []error {
	if e.Cause == nil {
		return []error{ErrGrantorUnresolved}
	}
	return []error{ErrGrantorUnresolved, e.Cause}
}

// AppManagerOption configures an AppManager.
type AppManagerOption func(*AppManager)

// GrantorUserLookup reads a stored user by tenant and user ID. The grantor
// gate uses it to resolve the current roles of a bearer-token caller, whose
// identity carries none. IdentityStore satisfies it.
type GrantorUserLookup interface {
	GetUser(ctx context.Context, tenantID string, userID uint64) (*User, error)
}

// WithGrantorUsers sets the user lookup the grantor gate resolves a
// bearer-token caller's stored roles through. Without it, an application
// update by a bearer-token caller that submits permission scopes is refused.
func WithGrantorUsers(users GrantorUserLookup) AppManagerOption {
	return func(m *AppManager) {
		m.grantorUsers = users
	}
}

// WithAppAuditLogger sets the audit logger a change of a client's certificates
// (its JWK Set, the address of that set or its pinned thumbprint) is recorded
// on, whichever transport carried the change.
func WithAppAuditLogger(logger AuditLogger) AppManagerOption {
	return func(m *AppManager) {
		m.auditLogger = logger
	}
}

// WithGrantorPermissions sets the qrdb RBAC resolver the grantor gate reads
// the calling identity's effective permissions from. Without it, an
// application update that submits permission scopes is refused.
func WithGrantorPermissions(resolver PermissionResolver) AppManagerOption {
	return func(m *AppManager) {
		m.grantor = resolver
	}
}

// authorizeScopeGrant is the grantor gate for application updates. Every
// permission scope in scopes, including any the application already holds,
// must be covered by the calling identity's qrdb effective permissions in
// tenantID; the first one that is not refuses the update. OIDC protocol
// scopes confer no authority and pass, as they do in ResolveGrantedScopes.
//
// A bearer-token caller (auth.IsTokenSubject) carries no roles, so the gate
// looks the user up by the token's verified user ID in the identity's tenant
// and resolves the permissions of the user's current stored roles
// (EffectiveRoleIDs). Each wanted scope must then also be covered by the
// token's own ScopePermissions: the stored roles bound the token, and the
// token bounds the stored roles. Neither set stands in for the other.
//
// The gate fails closed: no identity, no RBAC client or an RBAC error refuses
// any update that carries a permission scope, as does, for a bearer-token
// caller, a zero user ID, no user lookup, a lookup error or no stored user.
func (m *AppManager) authorizeScopeGrant(ctx context.Context, tenantID, clientID string, scopes []string) error {
	wanted := PermissionScopes(scopes)
	if len(wanted) == 0 {
		return nil
	}
	return m.authorizePermissions(ctx, tenantID, clientID, wanted)
}

// authorizePermissions requires the calling identity to hold every permission
// in wanted, resolved as authorizeScopeGrant describes.
func (m *AppManager) authorizePermissions(ctx context.Context, tenantID, clientID string, wanted []string) error {
	identity := grantorIdentity(ctx)
	if identity == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no caller identity"}
	}
	if m.grantor == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no permission resolver"}
	}
	rbac := m.grantor.RBACClient()
	if rbac == nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "no RBAC client"}
	}

	var tokenSet map[string]struct{}
	bearer := qrdbsdk.IdentityFromContext(ctx)
	isBearer := auth.IsTokenSubject(bearer)
	if isBearer {
		userID := auth.SubjectFromIdentity(bearer).UserID
		if userID == 0 {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "bearer token carries no user ID"}
		}
		if m.grantorUsers == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no user lookup"}
		}
		user, err := m.grantorUsers.GetUser(ctx, bearer.TenantID, userID)
		if err != nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "user lookup failed", Cause: err}
		}
		if user == nil {
			return &GrantorUnresolvedError{ClientID: clientID, Reason: "no stored user"}
		}
		identity.Roles = EffectiveRoleIDs(user)
		tokenSet = make(map[string]struct{}, len(bearer.ScopePermissions))
		for _, p := range bearer.ScopePermissions {
			tokenSet[p] = struct{}{}
		}
	}

	held, err := listEffectivePermissions(ctx, rbac, tenantID, identity)
	if err != nil {
		return &GrantorUnresolvedError{ClientID: clientID, Reason: "permission resolution failed", Cause: err}
	}
	heldSet := make(map[string]struct{}, len(held))
	for _, p := range held {
		heldSet[p] = struct{}{}
	}
	for _, want := range wanted {
		if !scopeCoveredByGrant(heldSet, want) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: want}
		}
		if isBearer && !scopeCoveredByGrant(tokenSet, want) {
			return &ScopeNotGrantableError{ClientID: clientID, Scope: want}
		}
	}
	return nil
}

// grantorIdentity returns the calling identity as qrdb's RBAC sees it: the
// verified qrdb identity when the transport bound one, otherwise the
// authenticated quicbaas Subject the transport projected (the same
// projection the server's PEP authorizer hands qrdb). It returns nil when the
// context carries neither. The result is a copy: the Roles it carries are the
// identity's own, which are empty for a bearer-token caller, and
// authorizeScopeGrant replaces them with that caller's stored roles.
func grantorIdentity(ctx context.Context) *qrdbtransport.Identity {
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil && identity.Subject != "" {
		return &qrdbtransport.Identity{
			Subject:  identity.Subject,
			TenantID: identity.TenantID,
			Roles:    identity.Roles,
			Metadata: identity.Metadata,
		}
	}
	subject, bound := auth.SubjectFromContext(ctx)
	if !bound || !subject.Authenticated || subject.ID == "" {
		return nil
	}
	return &qrdbtransport.Identity{
		Subject:  subject.ID,
		TenantID: subject.TenantID,
		Roles:    subject.Roles,
	}
}
