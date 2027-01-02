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

//go:build integration
// +build integration

package iam_test

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// uniquenessUser is the part of a created user these tests read. The create
// response also carries the one-time invite token, so no assertion prints a
// uniquenessUser: only its fields other than the token.
type uniquenessUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Lifecycle   string `json:"lifecycle"`
	InviteToken string `json:"invite_token,omitempty"`
}

// listedUser is the part of a listed or read user these tests read. It has
// no token field, so an assertion that prints listed records prints none.
type listedUser struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	Lifecycle string `json:"lifecycle"`
}

// uniquenessStatusError is a refused request. It carries the status and the
// error code and message of the answer, never the rest of the body, which
// for a created user holds its invite token.
type uniquenessStatusError struct {
	Status  int
	Summary string
}

func (e *uniquenessStatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Summary)
}

// redactedError is a failed request whose message had the invite token
// replaced: the activation route carries the token in its path, and a
// transport error names the URL.
type redactedError struct {
	Message string
}

func (e *redactedError) Error() string { return e.Message }

// apiErrorSummary returns the error code and message of an answer body and
// nothing else of it.
func apiErrorSummary(body []byte) string {
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(body, &answer); err != nil {
		return fmt.Sprintf("answer is not a JSON object (%d bytes)", len(body))
	}
	code, message := jsonString(answer["code"]), jsonString(answer["message"])
	if raw, ok := answer["error"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil {
			if code == "" {
				code = jsonString(nested["code"])
			}
			if message == "" {
				message = jsonString(nested["message"])
			}
		} else if message == "" {
			message = jsonString(raw)
		}
	}
	return fmt.Sprintf("code=%q message=%q", code, message)
}

// jsonString returns raw as a string when it is a JSON string, else "".
func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// redactToken returns err with token, raw and path-escaped, replaced in its
// message, and an AuthBadStatusError reduced to its status and the error
// code and message of its body.
func redactToken(err error, token string) error {
	if err == nil {
		return nil
	}
	var badStatus *helpers.AuthBadStatusError
	if stderrors.As(err, &badStatus) {
		return &uniquenessStatusError{Status: badStatus.Status, Summary: apiErrorSummary([]byte(badStatus.Body))}
	}
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, url.PathEscape(token), "[invite token]")
		msg = strings.ReplaceAll(msg, token, "[invite token]")
	}
	return &redactedError{Message: msg}
}

// activateInvitePIV is helpers.ActivateInvitePIV with its error passed
// through redactToken.
func activateInvitePIV(ctx context.Context, baseURL, tenantID, token string, certPEM []byte) error {
	return redactToken(helpers.ActivateInvitePIV(ctx, baseURL, tenantID, token, certPEM), token)
}

// loginWithCert is helpers.LoginWithCert with a refused login reduced to its
// status and the error code and message of its body.
func loginWithCert(ctx context.Context, baseURL string, certPEM, keyPEM []byte) error {
	_, err := helpers.LoginWithCert(ctx, baseURL, certPEM, keyPEM)
	return redactToken(err, "")
}

// uniqueLoginNames returns a username and an email built from the full
// nanosecond clock plus suffix. generateUniqueUsername keeps only six digits,
// which two users made in one test can share.
func uniqueLoginNames(suffix string) (username, email string) {
	n := time.Now().UnixNano()
	return fmt.Sprintf("uniq-%d-%s", n, suffix), fmt.Sprintf("uniq-%d-%s@integration.test", n, suffix)
}

// sendRequest sends a request and returns its status and raw body,
// repeating it with a bounded backoff only while the answer is a transient
// server failure, as postJSON does. A transport error is repeated too and, if
// it persists, is returned. The raw body never reaches an assertion.
func sendRequest(tc *testCluster, method, path string, body interface{}) (int, []byte, error) {
	backoff := retryBackoff{delay: retryDelay}
	var (
		status  int
		data    []byte
		lastErr error
	)
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff.wait()
		}
		resp, err := tc.doHTTPRequest(method, path, body)
		if err != nil {
			lastErr = err
			continue
		}
		data, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		status, lastErr = resp.StatusCode, nil
		if !isRetryableError(status, string(data)) {
			break
		}
	}
	if lastErr != nil {
		return 0, nil, lastErr
	}
	return status, data, nil
}

// postStatus sends a POST and returns its status and the error code and
// message of the answer, never the rest of its body: a created user's body
// carries its invite token. A transport error is reported as status 0.
func postStatus(tc *testCluster, path string, body interface{}) (int, string) {
	status, data, err := sendRequest(tc, http.MethodPost, path, body)
	if err != nil {
		return 0, err.Error()
	}
	return status, apiErrorSummary(data)
}

// requestJSON sends a request and decodes a 200 or 201 answer into target. A
// refused request is a uniquenessStatusError, which prints no body.
func requestJSON(tc *testCluster, method, path string, body, target interface{}) error {
	status, data, err := sendRequest(tc, method, path, body)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return &uniquenessStatusError{Status: status, Summary: apiErrorSummary(data)}
	}
	if err := json.Unmarshal(data, target); err != nil {
		return &redactedError{Message: fmt.Sprintf("decode the HTTP %d answer: %T", status, err)}
	}
	return nil
}

// listTenantUsers reads every user of tenantID through view, page by page to
// the last one. The REST listing pages by offset; a cursor, if the response
// carries one, is followed instead.
func listTenantUsers(t *testing.T, view *testCluster, tenantID string) []listedUser {
	t.Helper()
	const limit = 1000
	var all []listedUser
	offset, cursor, usingCursor := 0, "", false
	for page := 0; page < 1000; page++ {
		path := fmt.Sprintf("/api/v1/tenants/%s/users?limit=%d", tenantID, limit)
		if usingCursor {
			path += "&cursor=" + url.QueryEscape(cursor)
		} else {
			path += fmt.Sprintf("&offset=%d", offset)
		}
		var resp struct {
			Users  []listedUser `json:"users"`
			Cursor string       `json:"cursor"`
		}
		require.NoError(t, requestJSON(view, http.MethodGet, path, nil, &resp), "list users of %s", tenantID)
		all = append(all, resp.Users...)
		if resp.Cursor != "" {
			usingCursor, cursor = true, resp.Cursor
			continue
		}
		if usingCursor || len(resp.Users) < limit {
			return all
		}
		offset += len(resp.Users)
	}
	t.Fatalf("listing users of %s did not reach its last page", tenantID)
	return nil
}

// recordsWith returns the records whose username (byEmail false) or email
// (byEmail true) is value.
func recordsWith(users []listedUser, value string, byEmail bool) []listedUser {
	var out []listedUser
	for _, u := range users {
		field := u.Username
		if byEmail {
			field = u.Email
		}
		if field == value {
			out = append(out, u)
		}
	}
	return out
}

// TestDuplicateUserIsAConflict proves that REST refuses a user whose username
// or email the tenant already holds with 409, and that the tenant keeps
// exactly one record of each: the first user's.
func TestDuplicateUserIsAConflict(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)
	member := cluster.inTenant(t, tenantID)
	usersPath := fmt.Sprintf("/api/v1/tenants/%s/users", tenantID)

	username, email := uniqueLoginNames("dup")
	var first uniquenessUser
	require.NoError(t, requestJSON(member, http.MethodPost, usersPath, map[string]interface{}{
		"email":    email,
		"username": username,
		"roles":    fixtureRoles(tenantID),
		"name":     "Duplicate Test First",
	}, &first), "create the first user")
	require.NotEmpty(t, first.ID, "first user id")

	newUsername, newEmail := uniqueLoginNames("dup-new")
	cases := []struct {
		name        string
		username    string
		email       string
		refusedName string // a new username no record may hold
		refusedMail string // a new email no record may hold
	}{
		{name: "SameUsername", username: username, email: newEmail, refusedMail: newEmail},
		{name: "SameEmail", username: newUsername, email: email, refusedName: newUsername},
		{name: "SameUsernameAndEmail", username: username, email: email},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, summary := postStatus(member, usersPath, map[string]interface{}{
				"email":    tc.email,
				"username": tc.username,
				"roles":    fixtureRoles(tenantID),
				"name":     "Duplicate Test Second",
			})
			require.Equal(t, http.StatusConflict, status, "duplicate create: %s", summary)

			users := listTenantUsers(t, admin, tenantID)
			byName := recordsWith(users, username, false)
			require.Len(t, byName, 1, "records with username %s", username)
			require.Equal(t, first.ID, byName[0].ID, "the username's record")
			byMail := recordsWith(users, email, true)
			require.Len(t, byMail, 1, "records with email %s", email)
			require.Equal(t, first.ID, byMail[0].ID, "the email's record")
			if tc.refusedName != "" {
				require.Empty(t, recordsWith(users, tc.refusedName, false), "refused username %s", tc.refusedName)
			}
			if tc.refusedMail != "" {
				require.Empty(t, recordsWith(users, tc.refusedMail, true), "refused email %s", tc.refusedMail)
			}
		})
	}
}

// TestPIVCertificateNamingAnotherUser proves that a PIV certificate whose
// common name is another user's username cannot be enrolled through an
// invite: the activation answers 409, the invited user stays pending, the
// certificate cannot log in, and the invite stays usable with a certificate
// that names no one else.
func TestPIVCertificateNamingAnotherUser(t *testing.T) {
	base := setupTestCluster(t)
	defer base.Close()
	cluster := base.asSystemAdmin()

	tenantID := sharedTenantForTests(t, cluster, "identity")
	defer deleteTenantUnlessShared(cluster, tenantID)
	admin := base.asTenantAdmin(t, tenantID)
	member := cluster.inTenant(t, tenantID)
	usersPath := fmt.Sprintf("/api/v1/tenants/%s/users", tenantID)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	authority, err := helpers.FixtureAuthority(ctx)
	require.NoError(t, err, "fixture CA")

	createPIVUser := func(username, email string) uniquenessUser {
		t.Helper()
		var user uniquenessUser
		require.NoError(t, requestJSON(member, http.MethodPost, usersPath, map[string]interface{}{
			"email":        email,
			"username":     username,
			"name":         "PIV Name Test " + username,
			"enabled":      true,
			"auth_methods": []string{"piv"},
			"roles":        fixtureRoles(tenantID),
		}, &user), "create %s", username)
		require.NotEmpty(t, user.ID, "%s id", username)
		require.NotEmpty(t, user.InviteToken, "%s invite token", username)
		return user
	}
	issue := func(commonName, email string) *certfixture.Issued {
		t.Helper()
		issued, err := authority.IssueClient(ctx, certfixture.ClientFixture{
			CommonName:   commonName,
			Email:        email,
			TenantID:     tenantID,
			ValidityDays: 1,
		})
		require.NoError(t, err, "issue certificate for %s", commonName)
		return issued
	}

	usernameA, emailA := uniqueLoginNames("piv-a")
	usernameB, emailB := uniqueLoginNames("piv-b")
	userA := createPIVUser(usernameA, emailA)
	userB := createPIVUser(usernameB, emailB)

	// A's own name is an allowed common name.
	certA := issue(usernameA, emailA)
	require.NoError(t, activateInvitePIV(ctx, base.httpEndpoint, tenantID, userA.InviteToken, certA.CertificatePEM),
		"activate A with a certificate naming A")
	require.NoError(t, loginWithCert(ctx, base.httpEndpoint, certA.CertificatePEM, certA.PrivateKeyPEM),
		"A logs in with A's certificate")

	// B's invite with a certificate that names A is a conflict.
	forged := issue(usernameA, emailB)
	err = activateInvitePIV(ctx, base.httpEndpoint, tenantID, userB.InviteToken, forged.CertificatePEM)
	var activateErr *uniquenessStatusError
	require.ErrorAs(t, err, &activateErr, "activate B with a certificate naming A")
	require.Equal(t, http.StatusConflict, activateErr.Status, "activation answer: %s", activateErr.Summary)

	var readB listedUser
	require.NoError(t, requestJSON(admin, http.MethodGet, usersPath+"/"+userB.ID, nil, &readB), "read B")
	require.Equal(t, string(iam.LifecyclePending), readB.Lifecycle, "B after the refused activation")

	err = loginWithCert(ctx, base.httpEndpoint, forged.CertificatePEM, forged.PrivateKeyPEM)
	var loginErr *uniquenessStatusError
	require.ErrorAs(t, err, &loginErr, "login with the certificate naming A, enrolled for no one")
	require.GreaterOrEqual(t, loginErr.Status, 400, "login answer: %s", loginErr.Summary)
	require.Less(t, loginErr.Status, 500, "login answer: %s", loginErr.Summary)

	require.NoError(t, loginWithCert(ctx, base.httpEndpoint, certA.CertificatePEM, certA.PrivateKeyPEM),
		"A still logs in with A's certificate")

	// The refusal did not spend B's invite.
	certB := issue(usernameB, emailB)
	require.NoError(t, activateInvitePIV(ctx, base.httpEndpoint, tenantID, userB.InviteToken, certB.CertificatePEM),
		"activate B with a certificate naming B")
}
