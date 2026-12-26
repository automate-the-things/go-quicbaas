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
	// soTestBearer is the system admin bearer the fake steps hand out.
	soTestBearer = "so-test-system-bearer"
	// soTestUserID is the user the fake enrollment creates.
	soTestUserID = "user-so-7"
	// soTestLegacyRoleID is the ID an upgraded cluster stored its Security
	// Officer role under, which no derivation from the name produces.
	soTestLegacyRoleID = "role-so-first-stored"
)

// fakeSecurityOfficerCluster answers the routes enrolling and releasing the
// Security Officer call: the system tenant's role list and the user delete.
// It records the deletes and the bearers presented.
type fakeSecurityOfficerCluster struct {
	roles string

	mu      sync.Mutex
	deletes []string
	bearers []string
}

func (f *fakeSecurityOfficerCluster) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/tenants/{tenant}/roles", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if r.PathValue("tenant") != qrdbsdk.SystemTenantID {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(f.roles))
	})
	mux.HandleFunc("DELETE /api/v1/tenants/{tenant}/users/{user}", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		f.mu.Lock()
		f.deletes = append(f.deletes, r.PathValue("tenant")+"/"+r.PathValue("user"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func (f *fakeSecurityOfficerCluster) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bearers = append(f.bearers, r.Header.Get("Authorization"))
}

// start serves f over TLS, trusted by NewHTTPClient for the test.
func (f *fakeSecurityOfficerCluster) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(f.handler())
	t.Cleanup(srv.Close)
	trustOnlyForTest(t, srv.Certificate())
	return srv.URL
}

// soRolesJSON renders a role list holding the Security Officer role under
// soID and the Admin role.
func soRolesJSON(t *testing.T, soID string) string {
	t.Helper()
	roles := []map[string]string{
		{"id": qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, qrdbsdk.RoleNameAdmin), "name": qrdbsdk.RoleNameAdmin},
	}
	if soID != "" {
		roles = append(roles, map[string]string{"id": soID, "name": qrdbsdk.RoleNameSO})
	}
	body, err := json.Marshal(map[string]any{"roles": roles})
	require.NoError(t, err)
	return string(body)
}

// fakeSOEnrollment records the role the fake enrollment created its user with.
type fakeSOEnrollment struct {
	calls  int
	roleID string
	err    error
}

// fakeSecurityOfficerSteps logs in with soTestBearer and creates soTestUserID,
// recording the enrollment in rec.
func fakeSecurityOfficerSteps(rec *fakeSOEnrollment) securityOfficerSteps {
	return securityOfficerSteps{
		systemBearer: func(context.Context, string) (string, error) { return soTestBearer, nil },
		enrollUser: func(_ context.Context, _, tenantID, principal, roleID, bearer string) (string, []byte, []byte, error) {
			rec.calls++
			rec.roleID = roleID
			if rec.err != nil {
				return "", nil, nil, rec.err
			}
			if tenantID != qrdbsdk.SystemTenantID || principal != securityOfficerPrincipal || bearer != soTestBearer {
				return "", nil, nil, errors.New("unexpected enrollment of " + principal + " in " + tenantID)
			}
			return soTestUserID, []byte("cert"), []byte("key"), nil
		},
	}
}

// An upgraded cluster keeps its Security Officer role under the ID it was
// first stored with: enrollment creates the user with that stored ID, found by
// name, and not the ID derived from the name.
func TestSecurityOfficerEnroll_CreatesTheUserWithTheStoredRoleIDFoundByName(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID)}
	baseURL := f.start(t)
	rec := &fakeSOEnrollment{}

	principal, err := fakeSecurityOfficerSteps(rec).enroll(context.Background(), baseURL)
	require.NoError(t, err)

	require.Equal(t, qrdbsdk.SystemTenantID, principal.tenantID)
	require.Equal(t, soTestUserID, principal.userID, "release needs the created user")
	require.Equal(t, 1, rec.calls)
	require.Equal(t, soTestLegacyRoleID, rec.roleID)
	require.Empty(t, f.deletes)
	require.NotEmpty(t, f.bearers)
	for _, bearer := range f.bearers {
		require.Equal(t, "Bearer "+soTestBearer, bearer)
	}
}

// A refused enrollment is returned typed, naming the step and the role.
func TestSecurityOfficerEnroll_FailedEnrollmentIsTyped(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID)}
	baseURL := f.start(t)
	refused := errors.New("user create refused")
	rec := &fakeSOEnrollment{err: refused}

	principal, err := fakeSecurityOfficerSteps(rec).enroll(context.Background(), baseURL)
	require.Nil(t, principal)
	require.ErrorIs(t, err, refused)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.True(t, strings.HasPrefix(authErr.Step, "enroll PIV user"), "step %q", authErr.Step)
	require.Contains(t, authErr.Step, soTestLegacyRoleID)
}

// A system tenant without a Security Officer role creates no user.
func TestSecurityOfficerEnroll_MissingRoleCreatesNoUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, "")}
	baseURL := f.start(t)
	rec := &fakeSOEnrollment{}

	principal, err := fakeSecurityOfficerSteps(rec).enroll(context.Background(), baseURL)
	require.Nil(t, principal)
	var notFound *SystemRoleNotFoundError
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, qrdbsdk.RoleNameSO, notFound.Name)

	require.Zero(t, rec.calls, "no user is created without the role")
	require.Empty(t, f.deletes)
}

// Releasing the fixture deletes the user it created, once.
func TestSecurityOfficerRelease_DeletesTheEnrolledUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID)}
	baseURL := f.start(t)
	steps := fakeSecurityOfficerSteps(&fakeSOEnrollment{})

	registry := newPrincipalRegistry(securityOfficerName, steps.enroll, nil)
	principal, err := steps.enroll(context.Background(), baseURL)
	require.NoError(t, err)
	registry.principals[baseURL] = principal

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", steps.deleteEnrolled))
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID}, f.deletes)
	require.Empty(t, registry.principals)

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", steps.deleteEnrolled))
	require.Len(t, f.deletes, 1, "a second release deletes nothing")
}

// The Admin-only principal holds the system tenant's stored Admin role, found
// by name, and releasing it deletes the user it enrolled, once.
func TestSystemAdminOnlyRelease_DeletesTheEnrolledUser(t *testing.T) {
	const storedAdminID, userID = "role-admin-first-stored", "user-admin-9"
	f := &fakeSecurityOfficerCluster{roles: `{"roles":[{"id":"` + storedAdminID + `","name":"` + qrdbsdk.RoleNameAdmin + `"}]}`}
	baseURL := f.start(t)
	var enrolledRoleID string
	steps := securityOfficerSteps{
		systemBearer: func(context.Context, string) (string, error) { return soTestBearer, nil },
		enrollUser: func(_ context.Context, _, _, _, roleID, _ string) (string, []byte, []byte, error) {
			enrolledRoleID = roleID
			return userID, []byte("cert"), []byte("key"), nil
		},
	}

	enroll := steps.enrollRole(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin)
	registry := newPrincipalRegistry(systemAdminOnlyName, enroll, nil)
	principal, err := enroll(context.Background(), baseURL)
	require.NoError(t, err)
	require.Equal(t, storedAdminID, enrolledRoleID)
	registry.principals[baseURL] = principal

	require.NoError(t, registry.releaseEach(context.Background(), "delete user", steps.deleteEnrolled))
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + userID}, f.deletes)
	require.Empty(t, registry.principals)
}

// Suite processes sharing a cluster enrol Security Officers under distinct
// names.
func TestSecurityOfficerPrincipal_IsDistinctPerProcess(t *testing.T) {
	const prefix = "security-officer-"
	require.True(t, strings.HasPrefix(securityOfficerPrincipal, prefix))
	suffix := strings.TrimPrefix(securityOfficerPrincipal, prefix)
	require.Len(t, suffix, 8)

	seen := map[string]bool{}
	for range 64 {
		seen[randomFixtureSuffix()] = true
	}
	require.Len(t, seen, 64, "suffixes repeat")
}
