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
	"errors"
	"net/http"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/credentials"
)

// systemAdminOnlyName names the system-tenant Admin-only principal in its
// errors.
const systemAdminOnlyName = "system admin-only"

// systemAdminOnlyPrincipal is a user of the system tenant bound to the
// built-in Admin role alone. It holds neither Owner nor Security Officer,
// whatever the cluster's first-boot posture gave the bootstrap admin.
var systemAdminOnlyPrincipal = systemRolePrincipal{
	name:     systemAdminOnlyName,
	user:     "sysadmin-" + randomFixtureSuffix(),
	roleName: qrdbsdk.RoleNameAdmin,
	steps:    securityOfficerSteps{systemBearer: AuthSystemAdminContext, enrollUser: enrollTenantPIVUser},
}

// systemAdminOnlyAuth memoises the system Admin-only principal of each
// cluster.
var systemAdminOnlyAuth = newPrincipalRegistry(systemAdminOnlyName, systemAdminOnlyPrincipal.enroll, loginWithPIVCA)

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
// cluster, and any user a failed enrolment left, and forgets them. Its
// tenant is the system tenant, which stays. A user that could not be
// deleted is kept for the next release and its error is returned.
func ReleaseSystemAdminOnly() error {
	ctx, cancel := context.WithTimeout(context.Background(), tenantSetupTimeout)
	defer cancel()
	return systemAdminOnlyAuth.releaseEach(ctx, "delete user", systemAdminOnlyPrincipal.deleteEnrolled)
}

// systemRolePrincipal is a system-tenant PIV user a suite acts as, created
// holding the system tenant's role named roleName and no other, and deleted
// again when the suite releases it.
type systemRolePrincipal struct {
	// name names the principal in its errors.
	name string
	// user is the user name, unique to the process: suite processes may
	// share a cluster and its system tenant.
	user string
	// roleName is the name of the one role the user holds.
	roleName string
	steps    securityOfficerSteps
}

// enroll has the bootstrap system admin enrol the user. The role is looked
// up by name rather than derived: a cluster upgraded from an earlier release
// keeps a system role under the ID it was first stored with. A user created
// and then not activated is deleted again; when that delete fails too, the
// user is returned with the error, so the registry keeps it for release to
// delete.
func (p systemRolePrincipal) enroll(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
	tenantID := qrdbsdk.SystemTenantID
	failed := func(step string, cause error) error {
		return &PrincipalAuthError{Principal: p.name, Step: step, TenantID: tenantID, Cause: cause}
	}
	bearer, err := p.steps.systemBearer(ctx, baseURL)
	if err != nil {
		return nil, failed("system admin login", err)
	}
	roleID, err := systemRoleIDByName(ctx, baseURL, bearer, p.roleName)
	if err != nil {
		return nil, failed("resolve "+p.roleName+" role", err)
	}
	userID, certPEM, keyPEM, err := p.steps.enrollUser(ctx, baseURL, tenantID, p.user, roleID, bearer)
	if err != nil {
		// A user created and then not activated is deleted at once: left in
		// place it holds the fixture's name and every new try collides.
		cause := err
		var leftover *enrolledPrincipal
		if userID != "" {
			if derr := deleteSystemUser(ctx, baseURL, bearer, userID); derr != nil {
				cause = errors.Join(err, failed("roll back user "+userID, derr))
				leftover = &enrolledPrincipal{tenantID: tenantID, userID: userID}
			}
		}
		return leftover, failed("enroll PIV user with "+p.roleName+" role "+roleID, cause)
	}
	return &enrolledPrincipal{tenantID: tenantID, userID: userID, certPEM: certPEM, keyPEM: keyPEM}, nil
}

// deleteEnrolled deletes the user principal names, as the system admin of
// the cluster at baseURL.
func (p systemRolePrincipal) deleteEnrolled(ctx context.Context, baseURL string, principal *enrolledPrincipal) error {
	return p.steps.deleteEnrolled(ctx, baseURL, principal)
}
