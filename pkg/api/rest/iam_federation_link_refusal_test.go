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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// linkWithAccessToken posts a link request that carries the access token
// (the CLI's auth code) and no external_id, as the SDK REST client sends it.
func linkWithAccessToken(t *testing.T, fedMgr *mockFederationManager) *httptest.ResponseRecorder {
	t.Helper()
	handler, _ := createFederationTestHandler(fedMgr)

	body := `{"provider_id":"prov_google","access_token":"tok"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant123/users/10123/links", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant123")
	rctx.URLParams.Add("user_id", "10123")
	req = req.WithContext(callerRouteContext(req.Context(), rctx))

	rec := httptest.NewRecorder()
	handler.LinkAccount(rec, req)
	return rec
}

func TestLinkAccount_AccessTokenWithoutExternalIDReachesManager(t *testing.T) {
	fedMgr := newMockFederationManager()
	rec := linkWithAccessToken(t, fedMgr)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "tok", fedMgr.linkAccountToken)

	var link AccountLink
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &link))
	assert.Empty(t, link.ExternalID)
}

// TestLinkAccount_RefusalsAreForbidden checks that every typed account link
// refusal answers 403 with its reason over REST, as gRPC answers
// PermissionDenied with the same reason.
func TestLinkAccount_RefusalsAreForbidden(t *testing.T) {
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
			fedMgr := newMockFederationManager()
			fedMgr.linkAccountErr = tc.err

			rec := linkWithAccessToken(t, fedMgr)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tc.msg)
			if tc.hidden != "" {
				assert.NotContains(t, rec.Body.String(), tc.hidden)
				assert.NotContains(t, rec.Body.String(), "failed to delete identity link")
			}
		})
	}
}
