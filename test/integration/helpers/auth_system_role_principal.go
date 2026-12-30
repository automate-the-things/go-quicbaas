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

// systemAdminOnlyName names the system-tenant Admin-only principal in its
// errors.
const systemAdminOnlyName = "system admin-only"

// systemAdminOnlyAuth memoises, per cluster, a user of the system tenant
// bound to the built-in Admin role alone. It holds neither Owner nor
// Security Officer, whatever the cluster's first-boot posture gave the
// bootstrap admin.
var systemAdminOnlyAuth = newPrincipalRegistry(systemAdminOnlyName,
	enrollSystemRolePrincipal(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin), loginWithPIVCA)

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

// ReleaseSystemAdminOnly forgets the system Admin-only principal. The system
// tenant is never deleted; the user stays in it, under a name unique to its
// process.
func ReleaseSystemAdminOnly() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	return systemAdminOnlyAuth.release(ctx, forgetTenant)
}

// enrollSystemRolePrincipal returns the enroller of a system-tenant PIV user,
// named prefix plus a per-process suffix, created holding the system
// tenant's built-in roleName role and no other. The bootstrap system admin enrols it.
func enrollSystemRolePrincipal(name, prefix, roleName string) principalEnroller {
	return enrollSystemRolePrincipalWith(name, prefix, roleName, AuthSystemAdminContext, enrollTenantPIVUser)
}

// systemAdminLogin logs the bootstrap system admin in at baseURL and returns
// its bearer.
type systemAdminLogin func(ctx context.Context, baseURL string) (string, error)

// tenantPIVEnroller has enrollTenantPIVUser's signature: adminBearer creates
// principal in tenantID holding roleIDs.
type tenantPIVEnroller func(ctx context.Context, baseURL, tenantID, principal, adminBearer string, roleIDs ...string) (userID string, certPEM, keyPEM []byte, err error)

// enrollSystemRolePrincipalWith is enrollSystemRolePrincipal with the system
// admin login and the PIV enrolment it calls given, so a test can see the
// bearer and the roles the user is created with.
func enrollSystemRolePrincipalWith(name, prefix, roleName string, login systemAdminLogin, enroll tenantPIVEnroller) principalEnroller {
	return func(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
		systemBearer, err := login(ctx, baseURL)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "system admin login", TenantID: qrdbsdk.SystemTenantID, Cause: err}
		}

		principal := prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		roleID := qrdbsdk.SystemRoleID(qrdbsdk.SystemTenantID, roleName)
		_, certPEM, keyPEM, err := enroll(ctx, baseURL, qrdbsdk.SystemTenantID, principal, systemBearer, roleID)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "enroll PIV user", TenantID: qrdbsdk.SystemTenantID, Cause: err}
		}

		return &enrolledPrincipal{tenantID: qrdbsdk.SystemTenantID, certPEM: certPEM, keyPEM: keyPEM}, nil
	}
}
