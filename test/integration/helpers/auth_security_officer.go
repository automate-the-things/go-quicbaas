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
	"io"
	"net/http"
	"net/url"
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
	// enrollUser creates a PIV user in tenantID holding roleID and activates it.
	enrollUser func(ctx context.Context, baseURL, tenantID, principal, roleID, adminBearer string) (userID string, certPEM, keyPEM []byte, err error)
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
// AuthSecurityOfficer returns a bearer for the Security Officer of the
// cluster at baseURL, enrolling it on first use.
func AuthSecurityOfficer(t *testing.T, baseURL string) string {
	t.Helper()
	return securityOfficerAuth.mustBearer(t, baseURL)
}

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

// enroll has the system admin enrol a PIV user in the system tenant holding
// go-qrdb's built-in SO role. The system admin holds only the Admin role,
// which does not hold the shared-state permission. User create names the
// user's role, so the stored Security Officer role is resolved first: a
// system tenant without one creates no user.
func (st securityOfficerSteps) enroll(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
	tenantID := qrdbsdk.SystemTenantID

	systemBearer, err := st.systemBearer(ctx, baseURL)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "system admin login", TenantID: tenantID, Cause: err}
	}

	// The role is looked up by name rather than derived: a cluster upgraded
	// from an earlier release keeps the role under the ID it was first stored
	// with.
	roleID, err := systemRoleIDByName(ctx, baseURL, systemBearer, qrdbsdk.RoleNameSO)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "resolve SO role", TenantID: tenantID, Cause: err}
	}

	userID, certPEM, keyPEM, err := st.enrollUser(ctx, baseURL, tenantID, securityOfficerPrincipal, roleID, systemBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "enroll PIV user with SO role " + roleID, TenantID: tenantID, Cause: err}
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

// SystemRoleNotFoundError reports that the system tenant stores no role with
// the name asked for.
type SystemRoleNotFoundError struct {
	// Name is the role name looked up.
	Name string
}

func (e *SystemRoleNotFoundError) Error() string {
	return "the system tenant has no role named " + e.Name
}

// systemRoleIDByName returns the stored ID of the system tenant's role called
// name.
func systemRoleIDByName(ctx context.Context, baseURL, bearer, name string) (string, error) {
	rolesURL := baseURL + "/api/v1/tenants/" + url.PathEscape(qrdbsdk.SystemTenantID) + "/roles?limit=1000"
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
	return "", &SystemRoleNotFoundError{Name: name}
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
