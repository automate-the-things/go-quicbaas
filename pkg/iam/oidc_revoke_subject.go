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
	"fmt"
)

// CredentialRevocationInputError reports a RevokeSubjectCredentials call that
// did not name the tenant or the subject whose credentials it should end.
type CredentialRevocationInputError struct {
	// Field is the missing input: "tenant_id" or "subject".
	Field string
}

func (e *CredentialRevocationInputError) Error() string {
	return fmt.Sprintf("iam: credential revocation requires %s", e.Field)
}

// CredentialRevocationError reports a stored credential that could not be
// listed or revoked while ending a subject's login credentials.
type CredentialRevocationError struct {
	// Op is the step that failed: "fence", "list" or "revoke". After a failed
	// "list" or "revoke" the account's earlier tokens are refused all the same.
	Op string
	// JTI names the token a failed "revoke" was for.
	JTI string
	// Cause is the storage error.
	Cause error
}

func (e *CredentialRevocationError) Error() string {
	if e.JTI != "" {
		return fmt.Sprintf("iam: credential revocation %s of token %s: %v", e.Op, e.JTI, e.Cause)
	}
	return fmt.Sprintf("iam: credential revocation %s: %v", e.Op, e.Cause)
}

func (e *CredentialRevocationError) Unwrap() error {
	return e.Cause
}

// RevokeSubjectCredentials revokes every stored access and refresh credential
// the account with qrdb user id uid holds in tenantID, which is what logging
// out everywhere has to end: a login keeps no session record, so deleting
// session records alone leaves its bearer and refresh credential usable.
// Credentials are matched on their recorded owner (Token.UserID, or for a
// refresh token written before that field, the account of the login session
// it renews) and not by subject, because
// each login method puts a different subject on them (the decimal uid for a
// hardware login, the ceremony subject for a session login), and a subject
// string can name another account. A token with no recorded owner (a
// service-account token records no user) is never revoked by an account's
// logout-all. Each token is revoked under its own tenant. It returns how many
// tokens it revoked, and every failure joined: a logout that could not
// revoke a credential must not report success.
//
// The account's revocation generation moves on first. When a later step fails,
// every token the account got before the call is already refused, the one that
// authorized the call too. The caller then signs in again and repeats the call
// with the new login, and the repeated call ends what was left.
func (p *OIDCProvider) RevokeSubjectCredentials(ctx context.Context, tenantID string, uid uint64) (int, error) {
	if tenantID == "" {
		return 0, &CredentialRevocationInputError{Field: "tenant_id"}
	}
	if uid == 0 {
		return 0, &CredentialRevocationInputError{Field: "uid"}
	}
	if p.tokenService == nil || p.tokenService.storage == nil {
		return 0, &SessionRefreshUnavailableError{}
	}
	storage := p.tokenService.storage

	// Move the account's revocation generation on before the sweep. A refresh
	// that read the old generation and stores its successor after the sweep
	// listed the account's tokens leaves a record stamped with the old
	// generation, which validation and refresh then refuse.
	if gens, ok := storage.(AccountRevocationGenerations); ok {
		if _, err := gens.BumpAccountRevocationGeneration(withTokenTenant(ctx, tenantID), tenantID, uid); err != nil {
			return 0, &CredentialRevocationError{Op: "fence", Cause: err}
		}
	}

	tokens, err := storage.ListTokensByOwner(withTokenTenant(ctx, tenantID), tenantID, uid)
	if err != nil {
		return 0, &CredentialRevocationError{Op: "list", Cause: err}
	}

	count := 0
	var errs []error
	for _, token := range tokens {
		if token == nil || token.TenantID != tenantID {
			// The same sub in another tenant is another account.
			continue
		}
		if token.Revoked {
			continue
		}
		if err := storage.RevokeToken(withTokenTenant(ctx, token.TenantID), token.JTI); err != nil {
			errs = append(errs, &CredentialRevocationError{Op: "revoke", JTI: token.JTI, Cause: err})
			continue
		}
		count++
	}
	return count, errors.Join(errs...)
}
