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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestErrorsIsCannotDistinguishIAMSentinels pins the reason the predicates in
// errors_conditions.go exist, so nobody re-derives the obvious wrong
// implementation. Every assertion here is about errors.Is, and every one of
// them is TRUE for a pair of sentinels that mean different things: QBError is
// an alias for go-qrdb's QRDBError, whose Is compares the error CODE alone.
//
// The paired predicate assertion is what the call sites depend on.
func TestErrorsIsCannotDistinguishIAMSentinels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// err and target are two DIFFERENT conditions carrying one code.
		err, target error
		// narrow is the predicate written for target's condition. It must
		// refuse err even though errors.Is accepts it.
		narrow func(error) bool
	}{
		{
			name:   "a rejected PIV certificate is forbidden, like a spent invite",
			err:    ErrPIVCertRejected,
			target: ErrInviteExpired,
			narrow: IsInviteUnusable,
		},
		{
			name:   "a spent invite is forbidden, like a rejected PIV certificate",
			err:    ErrInviteUsed,
			target: ErrPIVCertRejected,
			narrow: IsPIVCertRejected,
		},
		{
			name:   "a suspended tenant is forbidden, like an expired invite",
			err:    ErrTenantSuspended,
			target: ErrInviteExpired,
			narrow: IsInviteUnusable,
		},
		{
			name:   "an absent role is not-found, like an absent user",
			err:    ErrRoleNotFound,
			target: ErrUserNotFound,
			narrow: IsUserNotFound,
		},
		{
			name:   "an absent user is not-found, like an absent MFA enrollment",
			err:    ErrUserNotFound,
			target: ErrMFANotEnrolled,
			narrow: IsMFANotEnrolled,
		},
		{
			name:   "an absent session is not-found, like an absent role",
			err:    ErrSessionNotFound,
			target: ErrRoleNotFound,
			narrow: IsRoleNotFound,
		},
		{
			name:   "a revoked session is forbidden, like an expired session",
			err:    ErrSessionRevoked,
			target: ErrSessionExpired,
			narrow: IsSessionExpired,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.True(t, errors.Is(tc.err, tc.target),
				"errors.Is stopped comparing codes; the predicates may no longer be needed")
			assert.False(t, tc.narrow(tc.err),
				"the narrow predicate matched a different condition with the same code")
		})
	}
}

// TestIAMConditionPredicatesMatchTheirOwnSentinel is the positive half: each
// predicate must still recognise the condition it is named for, both as the
// bare sentinel and wrapped.
func TestIAMConditionPredicatesMatchTheirOwnSentinel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		err    error
		narrow func(error) bool
	}{
		{"user not found", ErrUserNotFound, IsUserNotFound},
		{"role not found", ErrRoleNotFound, IsRoleNotFound},
		{"MFA not enrolled", ErrMFANotEnrolled, IsMFANotEnrolled},
		{"MFA code invalid", ErrMFACodeInvalid, IsMFACodeInvalid},
		{"session expired", ErrSessionExpired, IsSessionExpired},
		{"invite absent", ErrInviteNotFound, IsInviteUnusable},
		{"invite expired", ErrInviteExpired, IsInviteUnusable},
		{"invite spent", ErrInviteUsed, IsInviteUnusable},
		{"user not pending", ErrUserNotPending, IsUserNotPending},
		{"grace period active", ErrGracePeriodActive, IsGracePeriodActive},
		{"PIV certificate rejected", ErrPIVCertRejected, IsPIVCertRejected},
		{"role name taken", ErrRoleAlreadyExists, IsRoleAlreadyExists},
		{"role id taken", ErrRoleIDAlreadyExists, IsRoleIDAlreadyExists},
		{"system role immutable", ErrSystemRoleImmutable, IsSystemRoleImmutable},
		{"reserved role name", ErrReservedRoleName, IsReservedRoleName},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.True(t, tc.narrow(tc.err), "the predicate refused its own sentinel")
			assert.True(t, tc.narrow(&IAMContextError{Message: "wrapped", Cause: tc.err}),
				"the predicate refused its own sentinel through a wrapper")
			assert.False(t, tc.narrow(nil), "the predicate matched a nil error")
		})
	}
}

// TestRoleSentinelPredicatesRefuseSiblings pins #449: each role sentinel's
// predicate matches that sentinel and refuses every other sentinel carrying
// the same code, while the code itself -- what a client sees on the wire --
// is unchanged.
func TestRoleSentinelPredicatesRefuseSiblings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		sentinel error
		narrow   func(error) bool
		wantCode dberrors.ErrorCode
		siblings []error
	}{
		{
			name:     "role name taken",
			sentinel: ErrRoleAlreadyExists,
			narrow:   IsRoleAlreadyExists,
			wantCode: dberrors.ErrAlreadyExists,
			siblings: []error{ErrRoleIDAlreadyExists, ErrUserAlreadyExists, ErrEmailAlreadyExists},
		},
		{
			name:     "role id taken",
			sentinel: ErrRoleIDAlreadyExists,
			narrow:   IsRoleIDAlreadyExists,
			wantCode: dberrors.ErrAlreadyExists,
			siblings: []error{ErrRoleAlreadyExists, ErrUserAlreadyExists, ErrEmailAlreadyExists},
		},
		{
			name:     "system role immutable",
			sentinel: ErrSystemRoleImmutable,
			narrow:   IsSystemRoleImmutable,
			wantCode: dberrors.ErrForbidden,
			siblings: []error{ErrPEPClosed, ErrInviteExpired, ErrPIVCertRejected},
		},
		{
			name:     "reserved role name",
			sentinel: ErrReservedRoleName,
			narrow:   IsReservedRoleName,
			wantCode: dberrors.ErrInvalidInput,
			siblings: []error{ErrInvalidCheckRequest},
		},
		{
			name:     "grace period active",
			sentinel: ErrGracePeriodActive,
			narrow:   IsGracePeriodActive,
			wantCode: dberrors.ErrForbidden,
			siblings: []error{ErrDeletionCancelled, ErrInviteExpired},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var coded *dberrors.QBError
			require.ErrorAs(t, tc.sentinel, &coded)
			assert.Equal(t, tc.wantCode, coded.Code, "the wire code changed")

			assert.True(t, tc.narrow(tc.sentinel), "the predicate refused its own sentinel")
			for _, sibling := range tc.siblings {
				assert.True(t, errors.Is(sibling, tc.sentinel),
					"%v no longer shares the code; pick a sibling that does", sibling)
				assert.False(t, tc.narrow(sibling), "the predicate matched sibling %v", sibling)
			}
		})
	}
}

// TestIsMFACodeInvalidRefusesOtherUnauthorized pins the narrowing: a wrong
// backup code or an mTLS refusal carries the same Unauthorized code, so
// errors.Is would match them, but they are not a wrong TOTP code and must not
// count as a failed enrollment attempt.
func TestIsMFACodeInvalidRefusesOtherUnauthorized(t *testing.T) {
	t.Parallel()
	for _, err := range []error{ErrMFABackupCodeInvalid, ErrMTLSNoCertificate, ErrWebAuthnAuthenticationFailed} {
		require.ErrorIs(t, err, ErrMFACodeInvalid, "precondition: the code alone cannot tell these apart")
		assert.False(t, IsMFACodeInvalid(err), "%v must not read as a wrong MFA code", err)
	}
}

// TestIAMSentinelMessagesAreUnchanged guards the swap from IAMMessageError to
// the dedicated condition types: the rendered text is part of the API surface
// (it reaches operators through the REST error envelope), so it must not have
// moved when the inner error's TYPE did.
func TestIAMSentinelMessagesAreUnchanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		want string
	}{
		{ErrUserNotFound, "iam.user: not_found: user not found"},
		{ErrRoleNotFound, "iam.role: not_found: role not found"},
		{ErrMFANotEnrolled, "iam.mfa: not_found: MFA not enrolled"},
		{ErrMFACodeInvalid, "iam.mfa.verify: unauthorized: invalid MFA code"},
		{ErrSessionExpired, "iam.session: forbidden: session expired"},
		{ErrInviteNotFound, "iam.invite: not_found: invite not found"},
		{ErrInviteExpired, "iam.invite: forbidden: invite has expired"},
		{ErrInviteUsed, "iam.invite: forbidden: invite has already been used"},
		{ErrUserNotPending, "iam.invite.activate: conflict: user is not in pending state"},
		{ErrGracePeriodActive, "iam.gdpr.deletion: forbidden: grace period still active"},
		{ErrPIVCertRejected, "iam.invite.activate.piv: forbidden: PIV certificate rejected"},
		{ErrRoleAlreadyExists, "iam.role: already_exists: role already exists"},
		{ErrRoleIDAlreadyExists, "iam.role: already_exists: role id already exists"},
		{ErrSystemRoleImmutable, "iam.role: forbidden: system roles cannot be modified or deleted"},
		{ErrReservedRoleName, "iam.role: invalid_input: role name is reserved for a system role"},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, tc.err.Error())
	}
}

// TestMemoryStorageAnswersIdentityLookupsWithSentinels proves the in-memory
// backend reports an absent user or role as the SENTINEL rather than a bare
// not-found code. Callers narrow on the sentinel's typed inner error; a bare
// QBError{ErrNotFound} carries no such identity and would be read as an
// unrelated store failure.
func TestMemoryStorageAnswersIdentityLookupsWithSentinels(t *testing.T) {
	t.Parallel()
	m := NewMemoryStorage()
	ctx := context.Background()

	_, err := m.GetUser(ctx, "acme", 404)
	assert.True(t, IsUserNotFound(err), "GetUser: %v", err)

	_, err = m.GetUserByEmail(ctx, "acme", "nobody@acme.com")
	assert.True(t, IsUserNotFound(err), "GetUserByEmail: %v", err)

	_, err = m.GetUserByUsername(ctx, "acme", "nobody")
	assert.True(t, IsUserNotFound(err), "GetUserByUsername: %v", err)

	_, err = m.GetUserByPIVThumbprint(ctx, "no-such-thumbprint")
	assert.True(t, IsUserNotFound(err), "GetUserByPIVThumbprint: %v", err)

	_, err = m.GetRole(ctx, "acme", "404")
	assert.True(t, IsRoleNotFound(err), "GetRole: %v", err)

	// The code is still what the REST bridges map to a status.
	require.True(t, dberrors.IsNotFound(err))
}
