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

package helpers

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
)

// TestEnrollSystemRolePrincipal_SendsSystemBearerAndRole: the system
// Admin-only enroller creates its user with the system admin's bearer as the
// bearer and the role's ID among the roles. Swapped, the role ID goes out as
// the bearer and the server answers 401.
func TestEnrollSystemRolePrincipal_SendsSystemBearerAndRole(t *testing.T) {
	const (
		baseURL      = "https://node.invalid:8443"
		systemBearer = "system-admin-bearer"
	)
	wantRole := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin)

	var loginURL, gotURL, gotTenant, gotPrincipal, gotBearer string
	var gotRoles []string
	login := func(_ context.Context, url string) (string, error) {
		loginURL = url
		return systemBearer, nil
	}
	enroll := func(_ context.Context, url, tenantID, principal, adminBearer string, roleIDs ...string) (string, []byte, []byte, error) {
		gotURL, gotTenant, gotPrincipal, gotBearer = url, tenantID, principal, adminBearer
		gotRoles = append([]string(nil), roleIDs...)
		return "user-1", []byte("cert"), []byte("key"), nil
	}

	got, err := enrollSystemRolePrincipalWith(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin, login, enroll)(context.Background(), baseURL)

	require.NoError(t, err)
	require.Equal(t, baseURL, loginURL)
	require.Equal(t, baseURL, gotURL)
	require.Equal(t, qrdbsdk.SystemTenantID, gotTenant)
	require.True(t, strings.HasPrefix(gotPrincipal, "sysadmin-"), "principal %q", gotPrincipal)
	require.Equal(t, systemBearer, gotBearer, "the create-user request carries the system admin's bearer")
	require.Equal(t, []string{wantRole}, gotRoles, "the create-user request carries the role ID, and only it")
	require.Equal(t, qrdbsdk.SystemTenantID, got.tenantID)
	require.Equal(t, []byte("cert"), got.certPEM)
	require.Equal(t, []byte("key"), got.keyPEM)
}

// TestEnrollSystemRolePrincipal_LoginFailureStopsEnrolment: a failed system
// admin login is reported as that step and nothing is enrolled.
func TestEnrollSystemRolePrincipal_LoginFailureStopsEnrolment(t *testing.T) {
	cause := errors.New("login refused")
	login := func(context.Context, string) (string, error) { return "", cause }
	enrolled := false
	enroll := func(context.Context, string, string, string, string, ...string) (string, []byte, []byte, error) {
		enrolled = true
		return "", nil, nil, nil
	}

	got, err := enrollSystemRolePrincipalWith(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin, login, enroll)(context.Background(), "https://node.invalid:8443")

	require.Nil(t, got)
	require.ErrorIs(t, err, cause)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.Equal(t, "system admin login", authErr.Step)
	require.False(t, enrolled, "no user is enrolled without the system bearer")
}
