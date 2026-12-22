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
	"net/http"
	"strconv"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/credentials"
)

// systemSecurityOfficerName and systemAdminOnlyName name the system-tenant
// role principals in their errors.
const (
	systemSecurityOfficerName = "system security officer"
	systemAdminOnlyName       = "system admin-only"
)

// systemSecurityOfficerAuth and systemAdminOnlyAuth memoise, per cluster, a
// user of the system tenant bound to exactly one built-in role: the Security
// Officer, or the Admin. Neither holds Owner, whatever the cluster's
// first-boot posture gave the bootstrap admin.
var (
	systemSecurityOfficerAuth = newPrincipalRegistry(systemSecurityOfficerName,
		enrollSystemRolePrincipal(systemSecurityOfficerName, "so", qrdbsdk.RoleNameSO), loginWithPIVCA)
	systemAdminOnlyAuth = newPrincipalRegistry(systemAdminOnlyName,
		enrollSystemRolePrincipal(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin), loginWithPIVCA)
)

// SystemSecurityOfficerGRPCCredentials returns per-RPC credentials that send
// the bearer of a system-tenant user bound to the Security Officer role alone.
// A suite that changes state every tenant shares (shared_state:write, #3156)
// acts as this principal.
func SystemSecurityOfficerGRPCCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	return systemSecurityOfficerAuth.grpcCredentials(t)
}

// NewSystemSecurityOfficerHTTPClient returns NewHTTPClient's client with every
// request carrying the system Security Officer principal's bearer.
func NewSystemSecurityOfficerHTTPClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	return systemSecurityOfficerAuth.httpClient(t, timeout)
}

// SystemAdminOnlyGRPCCredentials returns per-RPC credentials that send the
// bearer of a system-tenant user bound to the Admin role alone: no Owner and
// no Security Officer. A test proving a Security Officer-only call is refused
// to the system Admin acts as this principal.
func SystemAdminOnlyGRPCCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	return systemAdminOnlyAuth.grpcCredentials(t)
}

// NewSystemAdminOnlyHTTPClient returns NewHTTPClient's client with every
// request carrying the system Admin-only principal's bearer.
func NewSystemAdminOnlyHTTPClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	return systemAdminOnlyAuth.httpClient(t, timeout)
}

// ReleaseSystemRolePrincipals forgets the system-tenant role principals. The
// system tenant is never deleted; the users stay in it, each under a name
// unique to its process.
func ReleaseSystemRolePrincipals() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	if err := systemSecurityOfficerAuth.release(ctx, forgetTenant); err != nil {
		return err
	}
	return systemAdminOnlyAuth.release(ctx, forgetTenant)
}

// enrollSystemRolePrincipal returns the enroller of a system-tenant PIV user,
// named prefix plus a per-process suffix, bound to the system tenant's
// built-in roleName and nothing more. The bootstrap system admin enrols it.
func enrollSystemRolePrincipal(name, prefix, roleName string) principalEnroller {
	return func(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
		systemBearer, err := AuthSystemAdminContext(ctx, baseURL)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "system admin login", TenantID: qrdbsdk.SystemTenantID, Cause: err}
		}

		principal := prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		userID, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, qrdbsdk.SystemTenantID, principal, qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, roleName), systemBearer)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "enroll PIV user", TenantID: qrdbsdk.SystemTenantID, Cause: err}
		}

		binding := map[string]interface{}{"role_id": qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, roleName)}
		if _, err := postJSON(ctx, baseURL+"/api/v1/tenants/"+qrdbsdk.SystemTenantID+"/users/"+userID+"/roles", systemBearer, binding); err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "bind " + roleName + " role to user " + userID, TenantID: qrdbsdk.SystemTenantID, Cause: err}
		}

		return &enrolledPrincipal{tenantID: qrdbsdk.SystemTenantID, certPEM: certPEM, keyPEM: keyPEM}, nil
	}
}
