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

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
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
	linkRefusalTOTP          = "totp_second_factor"
	linkRefusalWebAuthn      = "webauthn_second_factor"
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

// linkTargetGuard refuses a link to an administrative account and to an
// account that has a second factor (a verified TOTP secret or a WebAuthn
// credential). Every check fails closed.
type linkTargetGuard struct {
	admins   WebAuthnAdminResolver
	mfa      MFAStorage
	webauthn WebAuthnCredentialLister
}

// NewLinkTargetGuard returns the production LinkTargetGuard.
//
// A nil admins or mfa makes every check fail closed: without them the guard
// cannot show the account is eligible. A nil webauthn means WebAuthn is not
// configured on this node, so no account can hold a WebAuthn credential here
// and that check is skipped.
func NewLinkTargetGuard(admins WebAuthnAdminResolver, mfa MFAStorage, webauthn WebAuthnCredentialLister) LinkTargetGuard {
	return &linkTargetGuard{admins: admins, mfa: mfa, webauthn: webauthn}
}

// CheckLinkTarget implements LinkTargetGuard. The checks run in order: an
// administrative role, a verified TOTP secret, then WebAuthn credentials.
func (g *linkTargetGuard) CheckLinkTarget(ctx context.Context, tenantID string, user *User) error {
	if g == nil || g.admins == nil || g.mfa == nil || user == nil || user.Email == "" || tenantID == "" {
		return &linkTargetRefusalError{Reason: linkRefusalUnresolvable}
	}

	isAdmin, err := g.admins.IsAdministrativeAccount(ctx, tenantID, user.Email)
	if err != nil {
		return &linkTargetRefusalError{Reason: linkRefusalAdministrator, Cause: err}
	}
	if isAdmin {
		return &linkTargetRefusalError{Reason: linkRefusalAdministrator}
	}

	secret, err := g.mfa.GetSecret(ctx, user.ID, tenantID)
	switch {
	case err == nil:
		if secret != nil && secret.Verified {
			return &linkTargetRefusalError{Reason: linkRefusalTOTP}
		}
	case errors.Is(err, ErrMFANotEnrolled) || dberrors.IsNotFound(err):
		// No TOTP secret.
	default:
		return &linkTargetRefusalError{Reason: linkRefusalTOTP, Cause: err}
	}

	if g.webauthn != nil {
		creds, err := g.webauthn.ListCredentials(ctx, tenantID, user.Email)
		if err != nil {
			return &linkTargetRefusalError{Reason: linkRefusalWebAuthn, Cause: err}
		}
		if len(creds) > 0 {
			return &linkTargetRefusalError{Reason: linkRefusalWebAuthn}
		}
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

// checkLinkAllowed applies the rules every link to an existing local account
// must pass: the provider lists its allowed email domains, the email is in
// that list, and the account is eligible for federated linking. A refusal is
// audited and returned as a typed error.
func (m *DefaultFederationManager) checkLinkAllowed(ctx context.Context, provider *ExternalProvider, tenantID, email string, user *User, op string) error {
	if len(provider.AllowedEmailDomains) == 0 || !emailDomainAllowed(provider.AllowedEmailDomains, email) {
		m.logLinkEvent(ctx, tenantID, user, provider, "link", false, map[string]interface{}{
			"reason": "email_domain_not_allowed",
		})
		return NewIAMError(ErrEmailDomainNotAllowed, op,
			"account linking requires the email domain to be in the provider allowlist",
			&EmailDomainNotAllowedError{Domain: emailDomain(email)})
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
		m.logLinkEvent(ctx, tenantID, user, provider, "link", false, map[string]interface{}{
			"reason": reason,
		})
		return NewIAMError(ErrLinkTargetIneligible, op,
			"account is not eligible for federated linking", &LinkTargetIneligibleError{})
	}
	return nil
}
