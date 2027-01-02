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

package grpc

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestFederationServer_LinkAccount_RefusalsArePermissionDenied checks that
// every typed account link refusal reaches the caller as PermissionDenied
// with its reason, the same answer the REST link endpoint gives as 403.
func TestFederationServer_LinkAccount_RefusalsArePermissionDenied(t *testing.T) {
	const op = "iam.federation.link"
	const noDomainsMsg = "account linking requires the provider to list its allowed email domains"
	const ineligibleMsg = "account is not eligible for federated linking"
	ineligible := iam.NewIAMError(iam.ErrLinkTargetIneligible, op, ineligibleMsg, &iam.LinkTargetIneligibleError{})
	// The claim refusals DefaultFederationManager.LinkAccount returns, each with its own reason.
	const missingEmailMsg = "email claim missing from IdP token"
	const unverifiedMsg = "IdP email is not verified"
	const mismatchMsg = "the provider's verified email does not match the account's email"
	const domainMsg = "account linking requires the email domain to be in the provider allowlist"

	cases := []struct {
		name   string
		err    error
		msg    string
		hidden string
	}{
		{"linking disabled", iam.ErrAccountLinkingDisabled, "account linking is disabled for this provider", ""},
		{"no domain list", iam.NewIAMError(iam.ErrEmailDomainNotAllowed, op, noDomainsMsg, &iam.EmailDomainNotAllowedError{}), noDomainsMsg, ""},
		{"ineligible target", ineligible, ineligibleMsg, ""},
		{"missing email claim", iam.NewIAMError(iam.ErrMissingEmailClaim, op, missingEmailMsg, &iam.MissingEmailClaimError{}), missingEmailMsg, ""},
		{"unverified email", iam.NewIAMError(iam.ErrEmailNotVerified, op, unverifiedMsg, &iam.EmailNotVerifiedError{Email: "alice@example.com"}), unverifiedMsg, ""},
		{"verified email differs from the account", iam.NewIAMError(iam.ErrLinkTargetIneligible, op, mismatchMsg, &iam.LinkTargetIneligibleError{}), mismatchMsg, ""},
		{"domain outside the allowlist", iam.NewIAMError(iam.ErrEmailDomainNotAllowed, op, domainMsg, &iam.EmailDomainNotAllowedError{Domain: "other.example"}), domainMsg, ""},
		{
			"re-check refuses and cannot delete the link",
			errors.Join(ineligible, fmt.Errorf("failed to delete identity link %s after the eligibility re-check: %w", "link-1", errors.New("link store unavailable"))),
			ineligibleMsg,
			"link store unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, mgr := newTestFederationServer(t)
			mgr.On("LinkAccount", mock.Anything, uint64(10001), "t-1", "p-1", "token").Return(tc.err)

			_, err := srv.LinkAccount(callerContext("t-1"), &iampb.LinkAccountRequest{
				UserId: "10001", TenantId: "t-1", ProviderId: "p-1", ExternalToken: "token",
			})
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), tc.msg)
			if tc.hidden != "" {
				assert.NotContains(t, status.Convert(err).Message(), tc.hidden)
				assert.NotContains(t, status.Convert(err).Message(), "failed to delete identity link")
			}
		})
	}
}
