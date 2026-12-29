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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// uniquenessUser is the part of a user record these tests read. The create
// response also carries the one-time invite token.
type uniquenessUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Lifecycle   string `json:"lifecycle"`
	InviteToken string `json:"invite_token,omitempty"`
}

// uniqueLoginNames returns a username and an email built from the full
// nanosecond clock plus suffix. generateUniqueUsername keeps only six digits,
// which two users made in one test can share.
func uniqueLoginNames(suffix string) (username, email string) {
	n := time.Now().UnixNano()
	return fmt.Sprintf("uniq-%d-%s", n, suffix), fmt.Sprintf("uniq-%d-%s@integration.test", n, suffix)
}

// postStatus sends a POST and returns its status and body, repeating it with
// a bounded backoff only while the answer is a transient server failure, as
// postJSON does. A transport error is repeated too and, if it persists, is
// reported as status 0.
func postStatus(tc *testCluster, path string, body interface{}) (int, string) {
	backoff := retryBackoff{delay: retryDelay}
	status, respBody := 0, ""
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff.wait()
		}
		resp, err := tc.doHTTPRequest(http.MethodPost, path, body)
		if err != nil {
			status, respBody = 0, err.Error()
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		status, respBody = resp.StatusCode, string(data)
		if !isRetryableError(status, respBody) {
			break
		}
	}
	return status, respBody
}

// listTenantUsers reads every user of tenantID through view, page by page to
// the last one. The REST listing pages by offset; a cursor, if the response
// carries one, is followed instead.
func listTenantUsers(t *testing.T, view *testCluster, tenantID string) []uniquenessUser {
	t.Helper()
	const limit = 1000
	var all []uniquenessUser
	offset, cursor, usingCursor := 0, "", false
	for page := 0; page < 1000; page++ {
		path := fmt.Sprintf("/api/v1/tenants/%s/users?limit=%d", tenantID, limit)
		if usingCursor {
			path += "&cursor=" + url.QueryEscape(cursor)
		} else {
			path += fmt.Sprintf("&offset=%d", offset)
		}
		var resp struct {
			Users  []uniquenessUser `json:"users"`
			Cursor string           `json:"cursor"`
		}
		require.NoError(t, view.getJSON(path, &resp), "list users of %s", tenantID)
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
func recordsWith(users []uniquenessUser, value string, byEmail bool) []uniquenessUser {
	var out []uniquenessUser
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
	require.NoError(t, member.postJSON(usersPath, map[string]interface{}{
		"email":    email,
		"username": username,
		"roles":    fixtureRoles(tenantID),
		"name":     "Duplicate Test First",
	}, &first))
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
			status, body := postStatus(member, usersPath, map[string]interface{}{
				"email":    tc.email,
				"username": tc.username,
				"roles":    fixtureRoles(tenantID),
				"name":     "Duplicate Test Second",
			})
			require.Equal(t, http.StatusConflict, status, "duplicate create: %s", body)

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
		require.NoError(t, member.postJSON(usersPath, map[string]interface{}{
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
	require.NoError(t, helpers.ActivateInvitePIV(ctx, base.httpEndpoint, tenantID, userA.InviteToken, certA.CertificatePEM),
		"activate A with a certificate naming A")
	_, err = helpers.LoginWithCert(ctx, base.httpEndpoint, certA.CertificatePEM, certA.PrivateKeyPEM)
	require.NoError(t, err, "A logs in with A's certificate")

	// B's invite with a certificate that names A is a conflict.
	forged := issue(usernameA, emailB)
	err = helpers.ActivateInvitePIV(ctx, base.httpEndpoint, tenantID, userB.InviteToken, forged.CertificatePEM)
	var activateErr *helpers.AuthBadStatusError
	require.ErrorAs(t, err, &activateErr, "activate B with a certificate naming A")
	require.Equal(t, http.StatusConflict, activateErr.Status, "activation body: %s", activateErr.Body)

	var readB uniquenessUser
	require.NoError(t, admin.getJSON(usersPath+"/"+userB.ID, &readB), "read B")
	require.Equal(t, string(iam.LifecyclePending), readB.Lifecycle, "B after the refused activation")

	_, err = helpers.LoginWithCert(ctx, base.httpEndpoint, forged.CertificatePEM, forged.PrivateKeyPEM)
	var loginErr *helpers.AuthBadStatusError
	require.ErrorAs(t, err, &loginErr, "login with the certificate naming A, enrolled for no one")
	require.GreaterOrEqual(t, loginErr.Status, 400, "login body: %s", loginErr.Body)
	require.Less(t, loginErr.Status, 500, "login body: %s", loginErr.Body)

	_, err = helpers.LoginWithCert(ctx, base.httpEndpoint, certA.CertificatePEM, certA.PrivateKeyPEM)
	require.NoError(t, err, "A still logs in with A's certificate")

	// The refusal did not spend B's invite.
	certB := issue(usernameB, emailB)
	require.NoError(t, helpers.ActivateInvitePIV(ctx, base.httpEndpoint, tenantID, userB.InviteToken, certB.CertificatePEM),
		"activate B with a certificate naming B")
}
