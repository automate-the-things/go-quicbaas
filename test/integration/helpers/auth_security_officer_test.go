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
// Security Officer call: the system tenant's role list, the role binding
// (with bindStatus) and the user delete. It records the bindings and deletes.
type fakeSecurityOfficerCluster struct {
	roles      string
	bindStatus int
	// pages, when set, replaces roles: the role list served at each offset.
	pages map[string]string

	offsets []string

	mu       sync.Mutex
	bindings []string
	deletes  []string
	bearers  []string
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
		if f.pages != nil {
			offset := r.URL.Query().Get("offset")
			f.mu.Lock()
			f.offsets = append(f.offsets, offset)
			f.mu.Unlock()
			page, ok := f.pages[offset]
			if !ok {
				page = `{"roles":[]}`
			}
			_, _ = w.Write([]byte(page))
			return
		}
		_, _ = w.Write([]byte(f.roles))
	})
	mux.HandleFunc("POST /api/v1/tenants/{tenant}/users/{user}/roles", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		var body struct {
			RoleID string `json:"role_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bindings = append(f.bindings, r.PathValue("tenant")+"/"+r.PathValue("user")+"="+body.RoleID)
		f.mu.Unlock()
		w.WriteHeader(f.bindStatus)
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

// fakeSecurityOfficerSteps logs in with soTestBearer and creates soTestUserID.
func fakeSecurityOfficerSteps() securityOfficerSteps {
	return securityOfficerSteps{
		systemBearer: func(context.Context, string) (string, error) { return soTestBearer, nil },
		enrollUser: func(_ context.Context, _, tenantID, principal, bearer string) (string, []byte, []byte, error) {
			if tenantID != qrdbsdk.SystemTenantID || principal != securityOfficerPrincipal || bearer != soTestBearer {
				return "", nil, nil, errors.New("unexpected enrollment of " + principal + " in " + tenantID)
			}
			return soTestUserID, []byte("cert"), []byte("key"), nil
		},
	}
}

// An upgraded cluster keeps its Security Officer role under the ID it was
// first stored with: enrollment binds that stored ID, found by name, and not
// the ID derived from the name.
func TestSecurityOfficerEnroll_BindsTheStoredRoleIDFoundByName(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID), bindStatus: http.StatusOK}
	baseURL := f.start(t)

	principal, err := fakeSecurityOfficerSteps().enroll(context.Background(), baseURL)
	require.NoError(t, err)

	require.Equal(t, qrdbsdk.SystemTenantID, principal.tenantID)
	require.Equal(t, soTestUserID, principal.userID, "release needs the created user")
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID + "=" + soTestLegacyRoleID}, f.bindings)
	require.Empty(t, f.deletes)
	for _, bearer := range f.bearers {
		require.Equal(t, "Bearer "+soTestBearer, bearer)
	}
}

// A binding the cluster refuses rolls the created user back.
func TestSecurityOfficerEnroll_FailedBindDeletesTheUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID), bindStatus: http.StatusInternalServerError}
	baseURL := f.start(t)

	principal, err := fakeSecurityOfficerSteps().enroll(context.Background(), baseURL)
	require.Nil(t, principal)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.True(t, strings.HasPrefix(authErr.Step, "bind SO role"), "step %q", authErr.Step)
	var status *AuthBadStatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, http.StatusInternalServerError, status.Status)

	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID}, f.deletes)
}

// A user the cluster created but did not activate is rolled back: left in
// place it would hold the fixture's name, and no release would record it.
func TestSecurityOfficerEnroll_FailedActivationDeletesTheUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID), bindStatus: http.StatusOK}
	baseURL := f.start(t)
	activation := errors.New("activation refused")
	steps := fakeSecurityOfficerSteps()
	steps.enrollUser = func(context.Context, string, string, string, string) (string, []byte, []byte, error) {
		return soTestUserID, nil, nil, activation
	}

	principal, err := steps.enroll(context.Background(), baseURL)
	require.Nil(t, principal)
	require.ErrorIs(t, err, activation)
	var authErr *PrincipalAuthError
	require.ErrorAs(t, err, &authErr)
	require.Equal(t, "enroll PIV user", authErr.Step)

	require.Empty(t, f.bindings)
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID}, f.deletes)
}

// An enrollment that failed before creating a user deletes nothing.
func TestSecurityOfficerEnroll_FailedCreateDeletesNothing(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID), bindStatus: http.StatusOK}
	baseURL := f.start(t)
	steps := fakeSecurityOfficerSteps()
	steps.enrollUser = func(context.Context, string, string, string, string) (string, []byte, []byte, error) {
		return "", nil, nil, errors.New("create refused")
	}

	_, err := steps.enroll(context.Background(), baseURL)
	require.Error(t, err)
	require.Empty(t, f.deletes)
}

// A system tenant without a Security Officer role binds nothing and rolls the
// created user back.
func TestSecurityOfficerEnroll_MissingRoleDeletesTheUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, ""), bindStatus: http.StatusOK}
	baseURL := f.start(t)

	principal, err := fakeSecurityOfficerSteps().enroll(context.Background(), baseURL)
	require.Nil(t, principal)
	var notFound *SystemRoleNotFoundError
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, qrdbsdk.RoleNameSO, notFound.Name)

	require.Empty(t, f.bindings)
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID}, f.deletes)
}

// The Security Officer role stored past the first page of the system
// tenant's roles is found on a later page, not reported missing.
func TestSecurityOfficerEnroll_FindsTheRoleOnALaterPage(t *testing.T) {
	old := systemRolesPageSize
	systemRolesPageSize = 2
	t.Cleanup(func() { systemRolesPageSize = old })

	page := func(roles ...map[string]string) string {
		body, err := json.Marshal(map[string]any{"roles": roles})
		require.NoError(t, err)
		return string(body)
	}
	other := func(n string) map[string]string { return map[string]string{"id": "role-" + n, "name": n} }
	f := &fakeSecurityOfficerCluster{bindStatus: http.StatusOK, pages: map[string]string{
		"0": page(other("a"), other("b")),
		"2": page(other("c"), other("d")),
		"4": page(map[string]string{"id": soTestLegacyRoleID, "name": qrdbsdk.RoleNameSO}),
	}}
	baseURL := f.start(t)

	_, err := fakeSecurityOfficerSteps().enroll(context.Background(), baseURL)
	require.NoError(t, err)
	require.Equal(t, []string{"0", "2", "4"}, f.offsets)
	require.Equal(t, []string{qrdbsdk.SystemTenantID + "/" + soTestUserID + "=" + soTestLegacyRoleID}, f.bindings)
}

// The search ends at the first short page and reports the role missing.
func TestSecurityOfficerEnroll_StopsAtTheLastPage(t *testing.T) {
	old := systemRolesPageSize
	systemRolesPageSize = 2
	t.Cleanup(func() { systemRolesPageSize = old })

	f := &fakeSecurityOfficerCluster{bindStatus: http.StatusOK, pages: map[string]string{
		"0": `{"roles":[{"id":"role-a","name":"a"},{"id":"role-b","name":"b"}]}`,
		"2": `{"roles":[{"id":"role-c","name":"c"}]}`,
	}}
	baseURL := f.start(t)

	_, err := fakeSecurityOfficerSteps().enroll(context.Background(), baseURL)
	var notFound *SystemRoleNotFoundError
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, []string{"0", "2"}, f.offsets)
}

// A failed Security Officer release fails a passing suite and leaves a
// failing suite's code alone.
func TestExitCodeAfterSecurityOfficerRelease(t *testing.T) {
	released := errors.New("delete user: 500")
	require.Equal(t, 0, ExitCodeAfterSecurityOfficerRelease(0, nil))
	require.Equal(t, 1, ExitCodeAfterSecurityOfficerRelease(0, released))
	require.Equal(t, 3, ExitCodeAfterSecurityOfficerRelease(3, released))
	require.Equal(t, 3, ExitCodeAfterSecurityOfficerRelease(3, nil))
}

// Releasing the fixture deletes the user it created, once.
func TestSecurityOfficerRelease_DeletesTheEnrolledUser(t *testing.T) {
	f := &fakeSecurityOfficerCluster{roles: soRolesJSON(t, soTestLegacyRoleID), bindStatus: http.StatusOK}
	baseURL := f.start(t)
	steps := fakeSecurityOfficerSteps()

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
