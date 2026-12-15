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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/credentials"
)

// securityOfficerName names the Security Officer in its errors.
const securityOfficerName = "security officer"

// securityOfficerPrincipal is the Security Officer's certificate and user
// name. Suite processes may run against one cluster at once and the user
// lives in the system tenant they share, so each process enrols its own
// Security Officer under a name with a random suffix.
var securityOfficerPrincipal = "security-officer-" + randomFixtureSuffix()

// randomFixtureSuffix returns 8 random hex digits.
func randomFixtureSuffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error.
	return hex.EncodeToString(b)
}

// securityOfficerSteps are the cluster calls enrolling and releasing the
// Security Officer make that are not plain REST requests, so the helper's own
// tests can stand them in.
type securityOfficerSteps struct {
	// systemBearer logs in as the system admin at baseURL.
	systemBearer func(ctx context.Context, baseURL string) (string, error)
	// enrollUser creates and activates a PIV user in tenantID.
	enrollUser func(ctx context.Context, baseURL, tenantID, principal, adminBearer string) (userID string, certPEM, keyPEM []byte, err error)
}

// securityOfficerLive are the steps against a real cluster.
var securityOfficerLive = securityOfficerSteps{
	systemBearer: func(ctx context.Context, baseURL string) (string, error) {
		bearer, _, err := authPIV(ctx, baseURL, pivCertPath(), pivKeyPath(), pivCAFile())
		return bearer, err
	},
	enrollUser: enrollTenantPIVUser,
}

// securityOfficerAuth memoises the Security Officer of each cluster.
var securityOfficerAuth = newPrincipalRegistry(securityOfficerName, securityOfficerLive.enroll, loginWithPIVCA)

// SecurityOfficerGRPCCredentials returns per-RPC credentials that send the
// Security Officer's bearer of the first REST endpoint's cluster on every
// gRPC call. The Security Officer is a system-tenant user bound to go-qrdb's
// built-in SO role, the only role that holds the cross-tenant shared-state
// permission (shared_state:manage, #1656). A suite that flushes the cache,
// which every tenant shares, acts as this principal.
func SecurityOfficerGRPCCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	return securityOfficerAuth.grpcCredentials(t)
}

// NewSecurityOfficerHTTPClient returns NewHTTPClient's client with every
// request carrying the Security Officer's bearer of the first REST
// endpoint's cluster.
func NewSecurityOfficerHTTPClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	return securityOfficerAuth.httpClient(t, timeout)
}

// ReleaseSecurityOfficer deletes the Security Officer user enrolled in each
// cluster and forgets it. Its tenant is the system tenant, which stays.
func ReleaseSecurityOfficer() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	return securityOfficerAuth.releaseEach(ctx, "delete user", securityOfficerLive.deleteEnrolled)
}

// ExitCodeAfterSecurityOfficerRelease returns the exit code of a suite whose
// tests ended with code and whose ReleaseSecurityOfficer returned
// releaseErr. A failed release leaves a system-tenant user bound to the
// Security Officer role on the shared cluster, so it fails a suite whose
// tests passed (#3453); a failing suite keeps its own code.
func ExitCodeAfterSecurityOfficerRelease(code int, releaseErr error) int {
	if releaseErr != nil && code == 0 {
		return 1
	}
	return code
}

// enroll has the system admin enrol a PIV user in the system tenant and bind
// it to go-qrdb's built-in SO role. The system admin holds only the Admin
// role, which does not hold the shared-state permission. A failure after the
// user is created, its activation included, deletes the user again.
func (st securityOfficerSteps) enroll(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
	tenantID := qrdbsdk.SystemTenantID

	systemBearer, err := st.systemBearer(ctx, baseURL)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "system admin login", TenantID: tenantID, Cause: err}
	}

	// rollBack deletes the created user after err and joins a failed
	// deletion to it.
	rollBack := func(userID string, err error) error {
		if derr := deleteSystemUser(ctx, baseURL, systemBearer, userID); derr != nil {
			return errors.Join(err, &PrincipalAuthError{Principal: securityOfficerName, Step: "roll back user " + userID, TenantID: tenantID, Cause: derr})
		}
		return err
	}

	userID, certPEM, keyPEM, err := st.enrollUser(ctx, baseURL, tenantID, securityOfficerPrincipal, systemBearer)
	if err != nil {
		// A user created and then not activated is deleted too: left in
		// place it holds the fixture's name, and no release records it.
		cause := err
		if userID != "" {
			cause = rollBack(userID, err)
		}
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "enroll PIV user", TenantID: tenantID, Cause: cause}
	}

	if step, err := bindSecurityOfficerRole(ctx, baseURL, systemBearer, userID); err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: step, TenantID: tenantID, Cause: rollBack(userID, err)}
	}

	return &enrolledPrincipal{tenantID: tenantID, userID: userID, certPEM: certPEM, keyPEM: keyPEM}, nil
}

// deleteEnrolled deletes the Security Officer user principal names, as the
// system admin of the cluster at baseURL.
func (st securityOfficerSteps) deleteEnrolled(ctx context.Context, baseURL string, principal *enrolledPrincipal) error {
	if principal.userID == "" {
		return nil
	}
	systemBearer, err := st.systemBearer(ctx, baseURL)
	if err != nil {
		return err
	}
	return deleteSystemUser(ctx, baseURL, systemBearer, principal.userID)
}

// bindSecurityOfficerRole binds the system tenant's stored Security Officer
// role to userID and, on failure, names the step that failed. The role is
// looked up by name rather than derived: a cluster upgraded from an earlier
// release keeps the role under the ID it was first stored with.
func bindSecurityOfficerRole(ctx context.Context, baseURL, systemBearer, userID string) (string, error) {
	tenantID := qrdbsdk.SystemTenantID
	roleID, err := systemRoleIDByName(ctx, baseURL, systemBearer, qrdbsdk.RoleNameSO)
	if err != nil {
		return "resolve SO role", err
	}
	binding := map[string]interface{}{"role_id": roleID}
	bindURL := baseURL + "/api/v1/tenants/" + url.PathEscape(tenantID) + "/users/" + url.PathEscape(userID) + "/roles"
	if _, err := postJSON(ctx, bindURL, systemBearer, binding); err != nil {
		return "bind SO role " + roleID + " to user " + userID, err
	}
	return "", nil
}

// SystemRoleNotFoundError reports that the system tenant stores no role with
// the name asked for.
type SystemRoleNotFoundError struct {
	// Name is the role name looked up.
	Name string
}

func (e *SystemRoleNotFoundError) Error() string {
	return "the system tenant has no role named " + e.Name
}

// systemRolesPageSize is the page size systemRoleIDByName lists the system
// tenant's roles in.
var systemRolesPageSize = 1000

// systemRoleIDByName returns the stored ID of the system tenant's role called
// name, reading every page of the tenant's roles until it is found.
func systemRoleIDByName(ctx context.Context, baseURL, bearer, name string) (string, error) {
	for offset := 0; ; {
		rolesURL := baseURL + "/api/v1/tenants/" + url.PathEscape(qrdbsdk.SystemTenantID) + "/roles?limit=" +
			strconv.Itoa(systemRolesPageSize) + "&offset=" + strconv.Itoa(offset)
		body, err := getJSON(ctx, rolesURL, bearer)
		if err != nil {
			return "", err
		}
		var list struct {
			Roles []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"roles"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return "", &AuthError{Op: "decode roles", URL: rolesURL, Cause: err}
		}
		for _, role := range list.Roles {
			if role.Name == name && role.ID != "" {
				return role.ID, nil
			}
		}
		// A short page is the last one.
		if len(list.Roles) < systemRolesPageSize {
			return "", &SystemRoleNotFoundError{Name: name}
		}
		offset += len(list.Roles)
	}
}

// deleteSystemUser deletes userID from the system tenant. A user that no
// longer exists is not an error.
func deleteSystemUser(ctx context.Context, baseURL, systemBearer, userID string) error {
	endpoint := strings.TrimRight(baseURL, "/") + "/api/v1/tenants/" + url.PathEscape(qrdbsdk.SystemTenantID) + "/users/" + url.PathEscape(userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return &AuthError{Op: "build request", URL: endpoint, Cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+systemBearer)

	resp, err := NewHTTPClient(tenantSetupTimeout).Do(req)
	if err != nil {
		return &AuthError{Op: "DELETE", URL: endpoint, Cause: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode <= 299) {
		return nil
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return &AuthError{Op: "read response", URL: endpoint, Cause: err}
	}
	return &AuthBadStatusError{URL: endpoint, Status: resp.StatusCode, Body: string(respBody)}
}
