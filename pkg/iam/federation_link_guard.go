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

package iam

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// LinkTargetGuard decides whether an existing local account may receive a
// federated identity link. CheckLinkTarget returns nil when the account may
// receive a federated link; any error refuses the link.
type LinkTargetGuard interface {
	CheckLinkTarget(ctx context.Context, tenantID string, user *User) error
}

// Link target refusal reasons. They are recorded in the audit event only; the
// caller always receives the generic ErrLinkTargetIneligible.
const (
	linkRefusalNoGuard       = "no_guard"
	linkRefusalUnresolvable  = "unresolvable"
	linkRefusalAdministrator = "administrative_account"
	linkRefusalOwner         = "tenant_owner"
	linkRefusalTOTP          = "totp_second_factor"
	linkRefusalWebAuthn      = "webauthn_second_factor"
	linkRefusalCertificate   = "certificate_second_factor"
	linkRefusalRecoveryCodes = "recovery_codes"
	linkRefusalAuthFactor    = "auth_factor_second_factor"
)

// linkTargetRefusalError is the error a guard returns. Reason names the rule that
// matched, for the audit trail.
type linkTargetRefusalError struct {
	Reason string
	Cause  error
}

func (e *linkTargetRefusalError) Error() string {
	return "iam: account linking denied: " + e.Reason
}

func (e *linkTargetRefusalError) Unwrap() error { return e.Cause }

// LinkTargetRoleReader reads one role by its identifier. The guard reads the
// account's roles through it to learn the permissions they carry.
type LinkTargetRoleReader interface {
	GetRole(ctx context.Context, tenantID, roleID string) (*Role, error)
}

// LinkTargetGuardConfig holds what the production link guard reads.
type LinkTargetGuardConfig struct {
	// Users re-reads the account, so the roles the guard judges are the
	// stored ones and not those of a caller's copy.
	Users WebAuthnUserResolver
	// RoleNames resolves the identifiers of the tenant's owner system role.
	RoleNames qrdbsdk.RoleNameResolver
	// Roles reads each role the account holds, for its permissions.
	Roles LinkTargetRoleReader
	// MFA holds TOTP secrets and recovery codes.
	MFA MFAStorage
	// WebAuthn lists the account's WebAuthn credentials. Nil means the node
	// cannot read them, and every link is refused.
	WebAuthn WebAuthnCredentialLister
	// Factors resolves qrdb's user-factor store, which holds the factors
	// added through the auth-factor service (mTLS, PIV, FIDO2, PKCS#11). It
	// is resolved on every check because the store comes up independently
	// of IAM. A nil resolver, or one returning nil, refuses every link.
	Factors func() qrdbsdk.ActiveFactorChecker
	// Admins lists the account's delegated admin assignments. An account with
	// an active assignment, in any tenant scope, is never linked. Nil refuses
	// every link.
	Admins LinkTargetAdminLister
}

// LinkTargetAdminLister lists delegated admin assignments. AdminManager
// satisfies it.
type LinkTargetAdminLister interface {
	ListAssignments(ctx context.Context, opts ListAdminAssignmentsOptions) ([]*AdminAssignment, error)
}

// linkTargetGuard refuses a link to the tenant owner, to an account holding a
// role that carries an administrative permission, and to an account that has
// a second factor (a verified TOTP secret, a WebAuthn credential, a PIV or
// mTLS certificate binding, an active factor in qrdb's user-factor store, or
// recovery codes). Every check fails closed.
type linkTargetGuard struct {
	cfg LinkTargetGuardConfig
}

// NewLinkTargetGuard returns the production LinkTargetGuard. Any nil
// dependency makes every check fail closed: without it the guard cannot show
// the account is eligible.
func NewLinkTargetGuard(cfg LinkTargetGuardConfig) LinkTargetGuard {
	return &linkTargetGuard{cfg: cfg}
}

// administrativePermissions returns the permissions this build treats as
// administrative: those the built-in Admin, Security Officer and Owner roles
// are granted by default and the built-in User role is not. A wildcard grant
// counts as every registered permission it matches, and Owner's defaults are
// every registered permission, so the set is every registered concrete
// permission outside User's effective grants. It reads the live permission
// registry on every call, so a permission registered late counts.
func administrativePermissions() map[string]struct{} {
	registered := qrdbsdk.AllPermissions()
	ordinary := make(map[string]struct{})
	for _, grant := range qrdbsdk.PermissionsForRole(qrdbsdk.PermissionRoleUser) {
		for _, p := range expandPermissionGrant(string(grant), registered) {
			ordinary[p] = struct{}{}
		}
	}
	admin := make(map[string]struct{})
	add := func(p string) {
		if _, ok := ordinary[p]; !ok {
			admin[p] = struct{}{}
		}
	}
	for _, roleName := range []string{qrdbsdk.PermissionRoleAdmin, qrdbsdk.PermissionRoleSO} {
		for _, grant := range qrdbsdk.PermissionsForRole(roleName) {
			for _, p := range expandPermissionGrant(string(grant), registered) {
				add(p)
			}
		}
	}
	// Owner's defaults: every registered concrete permission.
	for _, p := range registered {
		if !isWildcardPermission(p) {
			add(string(p))
		}
	}
	return admin
}

// expandPermissionGrant returns the concrete permissions grant stands for:
// grant itself when it is concrete, and every registered concrete permission
// whose resource and action it matches when it is a whole-segment wildcard.
func expandPermissionGrant(grant string, registered []qrdbsdk.Permission) []string {
	g := qrdbsdk.Permission(grant)
	if !isWildcardPermission(g) {
		return []string{grant}
	}
	resource, action := qrdbsdk.PermissionResource(g), qrdbsdk.PermissionAction(g)
	var out []string
	for _, candidate := range registered {
		if isWildcardPermission(candidate) {
			continue
		}
		if (resource == "*" || qrdbsdk.PermissionResource(candidate) == resource) &&
			(action == "*" || qrdbsdk.PermissionAction(candidate) == action) {
			out = append(out, string(candidate))
		}
	}
	return out
}

// isWildcardPermission reports whether p has a whole-segment "*" resource or
// action.
func isWildcardPermission(p qrdbsdk.Permission) bool {
	return qrdbsdk.PermissionResource(p) == "*" || qrdbsdk.PermissionAction(p) == "*"
}

// isAdministrativePermission reports whether p is administrative. A wildcard
// permission is administrative: it can stand for any permission.
func isAdministrativePermission(admin map[string]struct{}, p string) bool {
	if strings.Contains(p, "*") {
		return true
	}
	_, ok := admin[p]
	return ok
}

// CheckLinkTarget implements LinkTargetGuard. The checks run in order: the
// tenant owner, an administrative permission on any role, then each second
// factor.
func (g *linkTargetGuard) CheckLinkTarget(ctx context.Context, tenantID string, user *User) error {
	if g == nil || user == nil || user.Email == "" || tenantID == "" {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
	}
	cfg := g.cfg
	if cfg.Users == nil || cfg.RoleNames == nil || cfg.Roles == nil || cfg.MFA == nil || cfg.Admins == nil {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
	}
	lookupCtx := tenantctx.WithTenant(ctx, tenantID)
	stored, err := cfg.Users.GetUserByEmail(lookupCtx, tenantID, user.Email)
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable, Cause: err}
	}
	if stored == nil || stored.ID != user.ID {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
	}
	// Only an active account is a link target: a pending one may be a user a
	// JIT login is still provisioning, which that login removes again if its
	// own link is refused.
	if stored.Lifecycle != LifecycleActive {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
	}

	if err := g.checkPrivilege(lookupCtx, tenantID, stored); err != nil {
		return err
	}
	return g.checkSecondFactors(lookupCtx, tenantID, stored)
}

// checkPrivilege refuses the tenant owner and an account any of whose roles
// carries an administrative permission. It decides from the permissions the
// stored roles carry, never from a role's name.
func (g *linkTargetGuard) checkPrivilege(ctx context.Context, tenantID string, user *User) error {
	// qrdb decides who holds the tenant's owner role from the persisted role,
	// resolved by name (maintainer decision 2026-12-11). A lookup error
	// refuses the link, failing closed.
	holds, err := qrdbsdk.HoldsSystemRole(ctx, g.cfg.RoleNames, tenantID, user.Roles, qrdbsdk.RoleNameOwner)
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalOwner, Cause: err}
	}
	if holds {
		return &linkTargetRefusalError{Reason: linkRefusalOwner}
	}
	admin := administrativePermissions()
	for _, roleID := range user.Roles {
		role, err := g.cfg.Roles.GetRole(ctx, tenantID, roleID)
		if err != nil {
			return &linkTargetRefusalError{Reason: linkRefusalAdministrator, Cause: err}
		}
		if role == nil {
			return &linkTargetRefusalError{Reason: linkRefusalAdministrator}
		}
		for _, p := range role.Permissions {
			if isAdministrativePermission(admin, p) {
				return &linkTargetRefusalError{Reason: linkRefusalAdministrator}
			}
		}
	}
	// Delegated admin assignments grant administrative access outside the
	// account's roles; any active one refuses the link.
	assignments, err := g.cfg.Admins.ListAssignments(ctx, ListAdminAssignmentsOptions{UserID: user.ID, ActiveOnly: true})
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalAdministrator, Cause: err}
	}
	for _, a := range assignments {
		if a != nil && a.UserID == user.ID {
			return &linkTargetRefusalError{Reason: linkRefusalAdministrator}
		}
	}
	return nil
}

// checkSecondFactors refuses an account that has any second factor: in the
// MFA store, on the account's certificate bindings or login methods, in qrdb's
// user-factor store, or in the WebAuthn credential store.
func (g *linkTargetGuard) checkSecondFactors(ctx context.Context, tenantID string, user *User) error {
	secret, err := g.cfg.MFA.GetSecret(ctx, user.ID, tenantID)
	switch {
	case err == nil:
		if secret != nil && secret.Verified {
			return &linkTargetRefusalError{Reason: linkRefusalTOTP}
		}
	case IsMFANotEnrolled(err):
		// No TOTP secret.
	default:
		return &linkTargetRefusalError{Reason: linkRefusalTOTP, Cause: err}
	}

	if len(user.CertBindings) > 0 {
		return &linkTargetRefusalError{Reason: linkRefusalCertificate}
	}
	for _, method := range user.AuthMethods {
		switch strings.ToLower(strings.TrimSpace(method)) {
		case AuthMethodPIV, AuthMethodMTLS:
			return &linkTargetRefusalError{Reason: linkRefusalCertificate}
		}
	}

	// Factors added through qrdb's auth-factor service live only in the
	// user-factor store. A node that cannot reach it cannot show the
	// account has none: refuse.
	var factors qrdbsdk.ActiveFactorChecker
	if g.cfg.Factors != nil {
		factors = g.cfg.Factors()
	}
	if factors == nil {
		return &linkTargetRefusalError{Reason: linkRefusalAuthFactor}
	}
	hasFactor, err := factors.HasActiveFactor(qrdbsdk.ContextWithTenant(ctx, tenantID), user.ID)
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalAuthFactor, Cause: err}
	}
	if hasFactor {
		return &linkTargetRefusalError{Reason: linkRefusalAuthFactor}
	}

	codes, err := g.cfg.MFA.GetBackupCodes(ctx, user.ID, tenantID)
	switch {
	case err == nil:
		if codes != nil && len(codes.Codes) > 0 {
			return &linkTargetRefusalError{Reason: linkRefusalRecoveryCodes}
		}
	case IsMFANotEnrolled(err):
		// No recovery codes.
	default:
		return &linkTargetRefusalError{Reason: linkRefusalRecoveryCodes, Cause: err}
	}

	// A node without a WebAuthn manager cannot read the stored credentials,
	// so it cannot show the account has none: refuse.
	if g.cfg.WebAuthn == nil {
		return &linkTargetRefusalError{Reason: linkRefusalWebAuthn}
	}
	creds, err := g.cfg.WebAuthn.ListCredentials(ctx, tenantID, user.Email)
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalWebAuthn, Cause: err}
	}
	if len(creds) > 0 {
		return &linkTargetRefusalError{Reason: linkRefusalWebAuthn}
	}
	return nil
}

// WithFederationLinkTargetGuard sets the guard that decides whether an
// existing local account may receive a federated link. Without a guard every
// link to an existing account is refused.
func WithFederationLinkTargetGuard(g LinkTargetGuard) FederationManagerOption {
	return func(m *DefaultFederationManager) {
		m.linkGuard = g
	}
}

// Link refusal reasons recorded by the manager itself, next to the guard's.
const (
	linkRefusalMissingEmail        = "email_missing"
	linkRefusalUnverified          = "email_not_verified"
	linkRefusalEmailMismatch       = "email_mismatch"
	linkRefusalDomain              = "email_domain_not_allowed"
	linkRefusalAlreadyLinked       = "already_linked"
	linkRefusalLinkWrite           = "link_write_failed"
	linkRefusalRoleSync            = "role_sync_failed"
	linkRefusalAdminRoleGrant      = "role_sync_grants_administrative_permission"
	linkRefusalDisabled            = "linking_disabled"
	linkRefusalClaims              = "claims_unavailable"
	linkRefusalCodeExchange        = "code_exchange_failed"
	linkRefusalMissingSubject      = "subject_missing"
	linkRefusalLookup              = "link_lookup_failed"
	linkRefusalUserNotFound        = "user_not_found"
	linkRefusalProviderUnavailable = "provider_unavailable"
)

// auditLinkRefusal writes the audit event for a refused link and returns err.
// user is the account the link would have joined (nil when none was found)
// and externalID the provider subject that asked for it.
func (m *DefaultFederationManager) auditLinkRefusal(ctx context.Context, tenantID string, user *User, provider *ExternalProvider, externalID, reason string, err error) error {
	m.logLinkEvent(ctx, tenantID, user, provider, "link", false, map[string]interface{}{
		"reason":           reason,
		"external_subject": externalID,
	})
	return err
}

// auditPreResolutionLinkRefusal records a link refused before the user or the
// provider could be resolved, naming the requested IDs, and returns err. The
// external token is never recorded.
func (m *DefaultFederationManager) auditPreResolutionLinkRefusal(ctx context.Context, tenantID string, user *User, userID uint64, providerID, reason string, err error) error {
	m.logLinkEvent(ctx, tenantID, user, nil, "link", false, map[string]interface{}{
		"reason":            reason,
		"requested_user_id": strconv.FormatUint(userID, 10),
		"provider_id":       providerID,
	})
	return err
}

// auditLinkSuccess writes the audit event for a link that was written,
// naming the account and the provider subject joined.
func (m *DefaultFederationManager) auditLinkSuccess(ctx context.Context, tenantID string, user *User, provider *ExternalProvider, identity *FederatedIdentity) {
	details := map[string]interface{}{}
	if identity != nil {
		details["external_subject"] = identity.ExternalID
		details["link_id"] = identity.ID
	}
	m.logLinkEvent(ctx, tenantID, user, provider, "link", true, details)
}

// checkLinkAllowed applies the rules every link to an existing local account
// must pass: the provider lists its allowed email domains, the email is in
// that list, and the account is eligible for federated linking. A refusal is
// audited and returned as a typed error.
func (m *DefaultFederationManager) checkLinkAllowed(ctx context.Context, provider *ExternalProvider, tenantID, email, externalID string, user *User, op string) error {
	if len(provider.AllowedEmailDomains) == 0 || !emailDomainAllowed(provider.AllowedEmailDomains, email) {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, linkRefusalDomain,
			NewIAMError(ErrEmailDomainNotAllowed, op,
				"account linking requires the email domain to be in the provider allowlist",
				&EmailDomainNotAllowedError{Domain: emailDomain(email)}))
	}

	var guardErr error
	if m.linkGuard == nil {
		guardErr = &linkTargetRefusalError{Reason: linkRefusalNoGuard}
	} else {
		guardErr = m.linkGuard.CheckLinkTarget(ctx, tenantID, user)
	}
	if guardErr != nil {
		reason := "ineligible"
		var refusal *linkTargetRefusalError
		if errors.As(guardErr, &refusal) {
			reason = refusal.Reason
		}
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, reason,
			NewIAMError(ErrLinkTargetIneligible, op,
				"account is not eligible for federated linking", &LinkTargetIneligibleError{}))
	}
	return nil
}

// recheckLinkTarget runs the link-target guard again once the link is
// written, against the account as stored now, so a grant made between the
// first check and the write does not leave an ineligible account linked. On a
// refusal it deletes the link, audits the guard's reason and returns
// ErrLinkTargetIneligible; a failed delete is named in the returned error.
func (m *DefaultFederationManager) recheckLinkTarget(ctx context.Context, tenantID string, user *User, provider *ExternalProvider, identity *FederatedIdentity, op string) error {
	var guardErr error
	if m.linkGuard == nil {
		guardErr = &linkTargetRefusalError{Reason: linkRefusalNoGuard}
	} else {
		current, err := m.identityStore.GetUser(ctx, tenantID, user.ID)
		if err != nil || current == nil {
			guardErr = &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
		} else {
			guardErr = m.linkGuard.CheckLinkTarget(ctx, tenantID, current)
		}
	}
	if guardErr == nil {
		return nil
	}
	reason := "ineligible"
	var refusal *linkTargetRefusalError
	if errors.As(guardErr, &refusal) {
		reason = refusal.Reason
	}
	var refused error = NewIAMError(ErrLinkTargetIneligible, op,
		"account is not eligible for federated linking", &LinkTargetIneligibleError{})
	if delErr := m.linkStorage.DeleteLink(ctx, identity.ID); delErr != nil {
		refused = errors.Join(refused,
			fmt.Errorf("failed to delete identity link %s after the eligibility re-check: %w", identity.ID, delErr))
	}
	return m.auditLinkRefusal(ctx, tenantID, user, provider, identity.ExternalID, reason, refused)
}

// userRoleIDs returns the IDs of the roles the user holds now.
func (m *DefaultFederationManager) userRoleIDs(ctx context.Context, tenantID string, userID uint64) (map[string]struct{}, error) {
	roles, err := m.identityStore.GetUserRoles(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		ids[role.ID] = struct{}{}
	}
	return ids, nil
}

// restoreUserRoles puts the user's roles back to before after a failed role
// sync: it revokes every role held now that is not in before and re-assigns
// every role in before that is no longer held.
func (m *DefaultFederationManager) restoreUserRoles(ctx context.Context, tenantID string, userID uint64, before map[string]struct{}) error {
	now, err := m.userRoleIDs(ctx, tenantID, userID)
	if err != nil {
		return fmt.Errorf("failed to read roles to restore: %w", err)
	}
	var errs []error
	for roleID := range now {
		if _, keep := before[roleID]; keep {
			continue
		}
		if err := m.identityStore.RevokeRole(ctx, tenantID, userID, roleID); err != nil {
			errs = append(errs, fmt.Errorf("failed to revoke role %s while restoring roles: %w", roleID, err))
		}
	}
	for roleID := range before {
		if _, held := now[roleID]; held {
			continue
		}
		// coded-sentinel-ok: the CLASS is the intent. Re-assigning a role the
		// account already holds again is idempotent, so any already-exists
		// answer means the role is held, which is exactly what the restore wants.
		if err := m.identityStore.AssignRole(ctx, tenantID, userID, roleID); err != nil && !errors.Is(err, ErrRoleAlreadyAssigned) {
			errs = append(errs, fmt.Errorf("failed to re-assign role %s while restoring roles: %w", roleID, err))
		}
	}
	return errors.Join(errs...)
}

// checkLinkRoleSync refuses a linking login whose federated role sync would
// give the account a role carrying an administrative permission. The guard
// judges the account's current roles; this judges the roles the sync is about
// to assign, so the sync cannot make an account administrative in the same
// login that links it. A role that cannot be read refuses.
func (m *DefaultFederationManager) checkLinkRoleSync(ctx context.Context, provider *ExternalProvider, tenantID, externalID string, user *User, resolution *RoleResolution, op string) error {
	if resolution == nil || len(resolution.RoleIDs) == 0 {
		return nil
	}
	refuse := func(reason string) error {
		return m.auditLinkRefusal(ctx, tenantID, user, provider, externalID, reason,
			NewIAMError(ErrLinkTargetIneligible, op,
				"account is not eligible for federated linking", &LinkTargetIneligibleError{}))
	}
	if m.identityStore == nil {
		return refuse(linkRefusalRoleSync)
	}
	admin := administrativePermissions()
	for _, roleID := range resolution.RoleIDs {
		role, err := m.identityStore.GetRole(ctx, tenantID, roleID)
		if err != nil || role == nil {
			return refuse(linkRefusalRoleSync)
		}
		for _, p := range role.Permissions {
			if isAdministrativePermission(admin, p) {
				return refuse(linkRefusalAdminRoleGrant)
			}
		}
	}
	return nil
}
