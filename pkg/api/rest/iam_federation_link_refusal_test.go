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
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// linkWithAccessToken posts a link request that carries the access token
// (the CLI's auth code) and no external_id, as the SDK REST client sends it.
func linkWithAccessToken(t *testing.T, fedMgr *mockFederationManager) *httptest.ResponseRecorder {
	t.Helper()
	rec, _ := postLink(t, fedMgr, `{"provider_id":"prov_google","access_token":"tok"}`)
	return rec
}

// postLink posts body to the link endpoint of user 10123 in tenant123 and
// answers the response and the audit logger the handler wrote to.
func postLink(t *testing.T, fedMgr *mockFederationManager, body string) (*httptest.ResponseRecorder, *mockAuditLogger) {
	t.Helper()
	handler, server := createFederationTestHandler(fedMgr)
	audit := server.service.(*mockServiceWithFederation).auditLogger
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/tenant123/users/10123/links", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "tenant123")
	rctx.URLParams.Add("user_id", "10123")
	req = req.WithContext(callerRouteContext(req.Context(), rctx))

	rec := httptest.NewRecorder()
	handler.LinkAccount(rec, req)
	return rec, audit
}

func TestLinkAccount_AccessTokenWithoutExternalIDReachesManager(t *testing.T) {
	fedMgr := newMockFederationManager()
	rec := linkWithAccessToken(t, fedMgr)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "tok", fedMgr.linkAccountToken)

	var link AccountLink
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &link))
	assert.Empty(t, link.ExternalID, "no persisted link to report")
}

// TestLinkAccount_TokenOnlyLinkAnswersResolvedSubject checks that a
// token-only link answers, and audits, the subject the manager resolved
// from the provider and persisted, not the request's empty external_id.
func TestLinkAccount_TokenOnlyLinkAnswersResolvedSubject(t *testing.T) {
	fedMgr := newMockFederationManager()
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fedMgr.userLinks = []*iam.FederatedIdentity{
		{ID: "link-other", UserID: 10123, TenantID: "tenant123", ProviderID: "prov_other", ExternalID: "other-sub", Created: created},
		{ID: "link-1", UserID: 10123, TenantID: "tenant123", ProviderID: "prov_google", ExternalID: "google-sub-42",
			ExternalEmail: "alice@example.com", Created: created, Updated: created},
	}

	rec, audit := postLink(t, fedMgr, `{"provider_id":"prov_google","access_token":"tok"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var link AccountLink
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &link))
	assert.Equal(t, "google-sub-42", link.ExternalID)
	require.Len(t, audit.events, 1)
	assert.Equal(t, "link_account", audit.events[0].Action)
	assert.Equal(t, "google-sub-42", audit.events[0].Details["external_id"])
	assert.Equal(t, "link-1", link.ID)
	assert.Equal(t, "prov_google", link.ProviderID)
	assert.Equal(t, "alice@example.com", link.Email)
	assert.True(t, link.CreatedAt.Equal(created))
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

// TestLinkAccount_AuthCodeIsExchangedNotUsedAsToken checks that the CLI's
// callback code reaches the manager's code linker, which exchanges it for an
// access token, and never LinkAccount as a bearer token.
func TestLinkAccount_AuthCodeIsExchangedNotUsedAsToken(t *testing.T) {
	t.Run("code only", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		rec, _ := postLink(t, fedMgr, `{"provider_id":"prov_google","auth_code":"code-1"}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.Equal(t, "code-1", fedMgr.linkAccountCode)
		assert.Empty(t, fedMgr.linkAccountToken, "the code is not sent as an access token")
	})
	t.Run("access token wins", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		rec, _ := postLink(t, fedMgr, `{"provider_id":"prov_google","auth_code":"code-1","access_token":"tok"}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.Equal(t, "tok", fedMgr.linkAccountToken)
		assert.Empty(t, fedMgr.linkAccountCode)
	})
	t.Run("code link refusal is forbidden", func(t *testing.T) {
		fedMgr := newMockFederationManager()
		fedMgr.linkAccountErr = iam.ErrAccountLinkingDisabled
		rec, _ := postLink(t, fedMgr, `{"provider_id":"prov_google","auth_code":"code-1"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "account linking is disabled for this provider")
	})
}
