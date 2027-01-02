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
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"
)

const (
	// adminTestLegacyRoleID is the ID an upgraded cluster stored its Admin
	// role under, which no derivation from the name produces.
	adminTestLegacyRoleID = "role-admin-first-stored"
	// adminTestUserID is the user the fake Admin enrollment creates.
	adminTestUserID = "user-sysadmin-3"
)

// adminRolesJSON renders a role list holding the Admin role under adminID and
// the Security Officer role.
func adminRolesJSON(t *testing.T, adminID string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"roles": []map[string]string{
		{"id": "role-so", "name": qrdbsdk.RoleNameSO},
		{"id": adminID, "name": qrdbsdk.RoleNameAdmin},
	}})
	require.NoError(t, err)
	return string(body)
}

// fakeSystemAdminOnly is systemAdminOnlyPrincipal with its cluster calls
// stood in: it logs in with soTestBearer and creates adminTestUserID,
// recording the enrollment in rec.
func fakeSystemAdminOnly(rec *fakeSOEnrollment) systemRolePrincipal {
	p := systemAdminOnlyPrincipal
	p.steps = securityOfficerSteps{
		systemBearer: func(context.Context, string) (string, error) { return soTestBearer, nil },
		enrollUser: func(_ context.Context, _, tenantID, principal, roleID, bearer string) (string, []byte, []byte, error) {
			rec.calls++
			rec.roleID = roleID
			if rec.err != nil {
				return rec.userID, nil, nil, rec.err
			}
			if tenantID != qrdbsdk.SystemTenantID || principal != systemAdminOnlyPrincipal.user || bearer != soTestBearer {
				return "", nil, nil, errors.New("unexpected enrollment of " + principal + " in " + tenantID)
			}
			return adminTestUserID, []byte("cert"), []byte("key"), nil
		},
	}
	return p
}

// The Admin-only user is created with the ID the system tenant stores its
// Admin role under, looked up by name, and its user ID is kept.
func TestSystemAdminOnlyEnroll_CreatesTheUserWithTheStoredAdminRoleID(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID)}
	baseURL := f.start(t)
	rec := &fakeSOEnrollment{}

	principal, err := fakeSystemAdminOnly(rec).enroll(context.Background(), baseURL)
	require.NoError(t, err)
	require.Equal(t, 1, rec.calls)
	require.Equal(t, adminTestLegacyRoleID, rec.roleID, "the stored ID, not the one derived from the name")
	require.NotEqual(t, qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin), rec.roleID)
	require.Equal(t, adminTestUserID, principal.userID)
	require.Equal(t, qrdbsdk.SystemTenantID, principal.tenantID)
	require.Equal(t, []string{"Bearer " + soTestBearer}, f.bearers)
}

// A system tenant without an Admin role creates no user.
func TestSystemAdminOnlyEnroll_MissingRoleCreatesNoUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, "role-so")}
	f.roles = strings.ReplaceAll(f.roles, qrdbsdk.RoleNameAdmin, "Other")
	baseURL := f.start(t)
	rec := &fakeSOEnrollment{}

	principal, err := fakeSystemAdminOnly(rec).enroll(context.Background(), baseURL)
	var notFound *SystemRoleNotFoundError
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, qrdbsdk.RoleNameAdmin, notFound.Name)
	require.Nil(t, principal)
	require.Zero(t, rec.calls)
}

// Release deletes the enrolled Admin-only user, once.
func TestSystemAdminOnlyRelease_DeletesTheEnrolledUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID)}
	baseURL := f.start(t)
	p := fakeSystemAdminOnly(&fakeSOEnrollment{})
	registry := newPrincipalRegistry(systemAdminOnlyName, p.enroll, nil)
	principal, err := p.enroll(context.Background(), baseURL)
	require.NoError(t, err)
	registry.principals[baseURL] = principal

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled))
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + adminTestUserID}, f.deletes)
	require.Empty(t, registry.principals)

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled))
	require.Len(t, f.deletes, 1, "a second release deletes nothing")
}

// A user created and then not activated is deleted at once, so the next try
// creates the user again under the same name instead of colliding with it.
func TestSystemAdminOnlyEnroll_FailedActivationLeavesTheNameFreeForTheNextTry(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID)}
	baseURL := f.start(t)
	activation := errors.New("activation refused")
	nameTaken := errors.New("user name already exists")
	const firstUserID = "user-sysadmin-not-activated"
	user := qrdbsdk.SystemTenantID + "/" + firstUserID

	p := fakeSystemAdminOnly(&fakeSOEnrollment{})
	enrollUser, calls := p.steps.enrollUser, 0
	p.steps.enrollUser = func(ctx context.Context, clusterURL, tenantID, principal, roleID, bearer string) (string, []byte, []byte, error) {
		calls++
		if calls == 1 {
			return firstUserID, nil, nil, activation
		}
		if !slices.Contains(f.deletes, user) {
			return "", nil, nil, nameTaken
		}
		return enrollUser(ctx, clusterURL, tenantID, principal, roleID, bearer)
	}
	login := func(context.Context, string, []byte, []byte) (string, int, error) {
		return "admin-only-bearer", 300, nil
	}
	registry := newPrincipalRegistry(systemAdminOnlyName, p.enroll, login)

	_, err := registry.bearer(context.Background(), baseURL)
	require.ErrorIs(t, err, activation)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.True(t, strings.HasPrefix(authErr.Step, "enroll PIV user"), "step %q", authErr.Step)

	bearer, err := registry.bearer(context.Background(), baseURL)
	require.NoError(t, err, "the second try creates the user again")
	require.Equal(t, "admin-only-bearer", bearer)
	require.Equal(t, []string{user}, f.deletes, "the user the first try left is deleted once")
	require.Empty(t, registry.leftovers, "a deleted user is not kept for release")
	require.Equal(t, adminTestUserID, registry.principals[baseURL].userID)
}

// A user created and then not activated, whose deletion failed too, is kept
// by the registry, and release deletes it. A failed deletion is returned,
// fails the suite's exit code, and keeps the user for the next release.
func TestSystemAdminOnlyRelease_DeletesTheUserAPartialEnrolmentLeft(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID), failDeletes: 2}
	baseURL := f.start(t)
	activation := errors.New("activation refused")
	p := fakeSystemAdminOnly(&fakeSOEnrollment{userID: adminTestUserID, err: activation})
	registry := newPrincipalRegistry(systemAdminOnlyName, p.enroll, nil)
	user := qrdbsdk.SystemTenantID + "/" + adminTestUserID

	_, err := registry.bearer(context.Background(), baseURL)
	require.ErrorIs(t, err, activation)
	require.ErrorContains(t, err, "roll back user "+adminTestUserID)
	require.Empty(t, registry.principals)
	require.Len(t, registry.leftovers[baseURL], 1, "the partly enrolled user is kept")
	require.Equal(t, adminTestUserID, registry.leftovers[baseURL][0].userID)
	require.Equal(t, []string{user}, f.deletes, "the deletion was tried at once")

	releaseErr := registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, releaseErr, &authErr)
	require.Equal(t, "delete user", authErr.Step)
	require.Equal(t, []string{user, user}, f.deletes)
	require.Equal(t, 1, ExitCodeAfterSecurityOfficerRelease(0, releaseErr), "a failed deletion fails a passing suite")

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled))
	require.Equal(t, []string{user, user, user}, f.deletes, "a failed release keeps the user for the next")
	require.Empty(t, registry.leftovers)
}
