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
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/credentials"
)

const (
	// securityOfficerName names the Security Officer in its errors.
	securityOfficerName = "security officer"
	// securityOfficerPrincipal is the Security Officer's certificate and
	// user name.
	securityOfficerPrincipal = "security-officer"
)

// securityOfficerAuth memoises the Security Officer of each cluster.
var securityOfficerAuth = newPrincipalRegistry(securityOfficerName, enrollSecurityOfficer, loginWithPIVCA)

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

// ReleaseSecurityOfficer forgets the Security Officer enrolled for each
// cluster. Its user lives in the system tenant, which is never deleted.
func ReleaseSecurityOfficer() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	return securityOfficerAuth.release(ctx, forgetTenant)
}

// enrollSecurityOfficer has the system admin enrol a PIV user in the system
// tenant and bind it to go-qrdb's built-in SO role. The system admin holds
// only the Admin role, which does not hold the shared-state permission.
func enrollSecurityOfficer(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
	tenantID := qrdbsdk.SystemTenantID

	systemBearer, _, err := authPIV(ctx, baseURL, pivCertPath(), pivKeyPath(), pivCAFile())
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "system admin login", TenantID: tenantID, Cause: err}
	}

	userID, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, securityOfficerPrincipal, systemBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}

	binding := map[string]interface{}{"role_id": qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameSO)}
	if _, err := postJSON(ctx, baseURL+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/roles", systemBearer, binding); err != nil {
		return nil, &PrincipalAuthError{Principal: securityOfficerName, Step: "bind SO role to user " + userID, TenantID: tenantID, Cause: err}
	}

	return &enrolledPrincipal{tenantID: tenantID, certPEM: certPEM, keyPEM: keyPEM}, nil
}
