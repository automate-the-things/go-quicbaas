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
	securityOfficerLive.enrollRole(systemAdminOnlyName, "sysadmin", qrdbsdk.RoleNameAdmin), loginWithPIVCA)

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

// ReleaseSystemAdminOnly deletes the system Admin-only user enrolled in each
// cluster and forgets it. Its tenant is the system tenant, which stays.
func ReleaseSystemAdminOnly() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	return systemAdminOnlyAuth.releaseEach(ctx, "delete user", securityOfficerLive.deleteEnrolled)
}

// enrollRole returns the enroller of a system-tenant PIV user,
// named prefix plus a per-process suffix, created holding the system
// tenant's built-in roleName role and no other. The bootstrap system admin enrols it.
func (st securityOfficerSteps) enrollRole(name, prefix, roleName string) principalEnroller {
	return func(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
		tenantID := qrdbsdk.SystemTenantID
		systemBearer, err := st.systemBearer(ctx, baseURL)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "system admin login", TenantID: tenantID, Cause: err}
		}

		// Looked up by name, as the Security Officer's role is: an upgraded
		// cluster keeps the role under the ID it was first stored with.
		roleID, err := systemRoleIDByName(ctx, baseURL, systemBearer, roleName)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "resolve role " + roleName, TenantID: tenantID, Cause: err}
		}

		principal := prefix + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		userID, certPEM, keyPEM, err := st.enrollUser(ctx, baseURL, tenantID, principal, roleID, systemBearer)
		if err != nil {
			return nil, &PrincipalAuthError{Principal: name, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
		}

		return &enrolledPrincipal{tenantID: tenantID, userID: userID, certPEM: certPEM, keyPEM: keyPEM}, nil
	}
}
