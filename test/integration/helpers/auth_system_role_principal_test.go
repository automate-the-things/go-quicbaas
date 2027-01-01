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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// A user created and then not activated is kept by the registry, and release
// deletes it. A failed deletion is returned, fails the suite's exit code, and
// keeps the user for the next release.
func TestSystemAdminOnlyRelease_DeletesTheUserAPartialEnrolmentLeft(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID), failDeletes: 1}
	baseURL := f.start(t)
	activation := errors.New("activation refused")
	p := fakeSystemAdminOnly(&fakeSOEnrollment{userID: adminTestUserID, err: activation})
	registry := newPrincipalRegistry(systemAdminOnlyName, p.enroll, nil)
	user := qrdbsdk.SystemTenantID + "/" + adminTestUserID

	_, err := registry.bearer(context.Background(), baseURL)
	require.ErrorIs(t, err, activation)
	require.Empty(t, registry.principals)
	require.Len(t, registry.leftovers[baseURL], 1, "the partly enrolled user is kept")
	require.Equal(t, adminTestUserID, registry.leftovers[baseURL][0].userID)
	require.Empty(t, f.deletes)

	releaseErr := registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, releaseErr, &authErr)
	require.Equal(t, "delete user", authErr.Step)
	require.Equal(t, []string{user}, f.deletes)
	require.Equal(t, 1, ExitCodeAfterSecurityOfficerRelease(0, releaseErr), "a failed deletion fails a passing suite")

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", p.deleteEnrolled))
	require.Equal(t, []string{user, user}, f.deletes, "a failed release keeps the user for the next")
	require.Empty(t, registry.leftovers)
}

// A failed system admin login is reported as that step, and nobody is
// enrolled.
func TestSystemAdminOnlyEnroll_LoginFailureEnrolsNobody(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: adminRolesJSON(t, adminTestLegacyRoleID)}
	baseURL := f.start(t)
	rec := &fakeSOEnrollment{}
	p := fakeSystemAdminOnly(rec)
	p.steps.systemBearer = func(context.Context, string) (string, error) { return "", errLoginRefused }

	principal, err := p.enroll(context.Background(), baseURL)

	require.Nil(t, principal)
	require.ErrorIs(t, err, errLoginRefused)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.Equal(t, "system admin login", authErr.Step)
	require.Equal(t, systemAdminOnlyName, authErr.Principal)
	require.Equal(t, qrdbsdk.SystemTenantID, authErr.TenantID)
	require.Zero(t, rec.calls, "no user is enrolled without the system bearer")
	require.Empty(t, f.bearers, "no request follows a failed login")
}

// useTemporaryFixtureAuthority makes FixtureAuthority open a new authority in
// a temporary directory for the test. Afterwards the next caller opens the
// suite's own authority again.
func useTemporaryFixtureAuthority(t *testing.T) {
	t.Helper()
	reset := func() {
		fixtureAuthorityOnce = sync.Once{}
		fixtureAuthority, fixtureAuthorityErr = nil, nil
	}
	t.Setenv("QUICBAAS_TEST_CERTS_DIR", t.TempDir())
	reset()
	t.Cleanup(reset)
}

// enrollPIVUserWithRole creates the user with the system admin's bearer as the
// bearer and the role ID as the only role. Swapped, the role ID goes out as
// the bearer and the server answers 401.
func TestEnrollPIVUserWithRole_SendsTheBearerAndTheOneRole(t *testing.T) {
	const inviteToken = "invite-1"
	var (
		mu          sync.Mutex
		creates     int
		activations int
		gotBearer   string
		gotRoles    []string
		decodeErr   error
	)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/tenants/"+qrdbsdk.SystemTenantID+"/users", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Roles []string `json:"roles"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		creates++
		gotBearer, gotRoles, decodeErr = r.Header.Get("Authorization"), body.Roles, err
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + adminTestUserID + `","invite_token":"` + inviteToken + `"}`))
	})
	mux.HandleFunc("POST /api/v1/iam/"+qrdbsdk.SystemTenantID+"/invites/"+inviteToken+"/activate/piv", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		activations++
		_, _ = w.Write([]byte(`{}`))
	})
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	trustOnlyForTest(t, server.Certificate())
	useTemporaryFixtureAuthority(t)

	userID, certPEM, keyPEM, err := enrollPIVUserWithRole(context.Background(), server.URL, qrdbsdk.SystemTenantID,
		systemAdminOnlyPrincipal.user, adminTestLegacyRoleID, soTestBearer)

	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.NoError(t, decodeErr)
	require.Equal(t, 1, creates)
	require.Equal(t, "Bearer "+soTestBearer, gotBearer, "the create-user request carries the system admin's bearer")
	require.Equal(t, []string{adminTestLegacyRoleID}, gotRoles, "the create-user request carries the role ID, and only it")
	require.Equal(t, 1, activations)
	require.Equal(t, adminTestUserID, userID)
	require.NotEmpty(t, certPEM)
	require.NotEmpty(t, keyPEM)
}
