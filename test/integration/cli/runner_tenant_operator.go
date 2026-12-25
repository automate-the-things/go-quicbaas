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

package cli

import (
	"context"
	"fmt"
	"os"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// NewTenantOperatorSession enrols a tenant operator (go-qrdb's Operator role,
// nothing more) in the tenant the runner's tenant admin acts in, and returns
// its session for AsTenantOperator. The runner must act as a tenant admin
// (ActAsTenantAdmin); the tenant is provisioned first if it is not yet. It
// calls t.Fatal on any failure.
func (r *TestRunner) NewTenantOperatorSession() *tenantAdminSession {
	r.t.Helper()
	op, _ := r.newEnrolledSession("NewTenantOperatorSession",
		func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error) {
			enrolled, err := helpers.EnrollTenantOperatorIn(ctx, baseURL, tenantID, adminBearer)
			return enrolled, "", err
		})
	return op
}

// NewTenantAdminRoleUserSession enrols a fresh PIV user, named from prefix,
// bound to go-qrdb's built-in Admin role (nothing more) in the tenant the
// runner's tenant admin acts in, and returns its session for
// AsTenantOperator and its user ID. A test uses it for a verb a user runs
// on itself, such as MFA enrolment. The runner must act as a tenant admin
// (ActAsTenantAdmin). It calls t.Fatal on any failure.
func (r *TestRunner) NewTenantAdminRoleUserSession(prefix string) (*tenantAdminSession, string) {
	r.t.Helper()
	principal := UniqueKey(prefix)
	return r.newEnrolledSession("NewTenantAdminRoleUserSession",
		func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error) {
			return helpers.EnrollTenantUserIn(ctx, baseURL, tenantID, principal, adminBearer, qrdbsdk.RoleNameAdmin)
		})
}

// NewTenantSecurityOfficerSession enrols a fresh PIV user, named from prefix,
// bound to go-qrdb's built-in security officer role in the tenant the
// runner's tenant admin acts in, and returns its session for
// AsTenantOperator. Role writes (role create, update and delete) belong to
// that role, not to the tenant's Admin role. The runner must act as a tenant
// admin (ActAsTenantAdmin). It calls t.Fatal on any failure.
func (r *TestRunner) NewTenantSecurityOfficerSession(prefix string) *tenantAdminSession {
	r.t.Helper()
	principal := UniqueKey(prefix)
	so, _ := r.newEnrolledSession("NewTenantSecurityOfficerSession",
		func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error) {
			return helpers.EnrollTenantUserIn(ctx, baseURL, tenantID, principal, adminBearer, qrdbsdk.RoleNameSO)
		})
	return so
}

// startTenantSecurityOfficerSession is NewTenantSecurityOfficerSession for a
// test that has no runner: admin, a session from startTenantAdminSession,
// enrols the officer in its tenant. The new session is prepared here, since
// runCommandAs does not prepare a session and an unprepared one has no token
// file. It calls t.Fatal on any failure.
func startTenantSecurityOfficerSession(t *testing.T, admin *tenantAdminSession, prefix string) *tenantAdminSession {
	t.Helper()
	principal := UniqueKey(prefix)
	so, _ := enrollTenantSession(t, "startTenantSecurityOfficerSession", admin,
		func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error) {
			return helpers.EnrollTenantUserIn(ctx, baseURL, tenantID, principal, adminBearer, qrdbsdk.RoleNameSO)
		})
	if err := so.prepare(t); err != nil {
		t.Fatalf("[startTenantSecurityOfficerSession] %v", err)
	}
	return so
}

// newEnrolledSession enrols a user of the runner's tenant through enroll,
// with the tenant admin's bearer, and returns the user's session and the ID
// enroll reports. caller names the runner method in a failure.
func (r *TestRunner) newEnrolledSession(caller string,
	enroll func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error),
) (*tenantAdminSession, string) {
	r.t.Helper()
	if r.tenantAdmin == nil {
		r.t.Fatal(caller + ": the runner does not act as a tenant admin")
	}
	return enrollTenantSession(r.t, fmt.Sprint(r.transport), r.tenantAdmin, enroll)
}

// enrollTenantSession enrols a user of admin's tenant through enroll, with
// admin's bearer, and returns the user's session and the ID enroll reports.
// label prefixes each failure, which calls t.Fatal.
func enrollTenantSession(t *testing.T, label string, admin *tenantAdminSession,
	enroll func(ctx context.Context, baseURL, tenantID, adminBearer string) (*helpers.ProvisionedTenant, string, error),
) (*tenantAdminSession, string) {
	t.Helper()
	if err := admin.prepare(t); err != nil {
		t.Fatalf("[%s] %v", label, err)
	}
	tenantID := admin.tenantID

	rest := helpers.GetRESTEndpoints()
	if len(rest) == 0 {
		t.Fatalf("[%s] %v", label, &TenantAdminModeError{Step: "find REST endpoint", TenantID: tenantID, Cause: &MissingRESTEndpointError{}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), tenantAdminLoginTimeout)
	defer cancel()
	adminBearer, err := admin.admin.Bearer(ctx)
	if err != nil {
		t.Fatalf("[%s] %v", label, &TenantAdminModeError{Step: "tenant admin login", TenantID: tenantID, Cause: err})
	}
	enrolled, userID, err := enroll(ctx, rest[0], tenantID, adminBearer)
	if err != nil {
		t.Fatalf("[%s] %v", label, err)
	}

	op := newTenantAdminSession(t.TempDir(), tenantID)
	if err := os.WriteFile(op.certPath, enrolled.AdminCertPEM, 0o600); err != nil {
		t.Fatalf("[%s] %v", label, &TenantAdminModeError{Step: "write operator certificate", TenantID: tenantID, Cause: err})
	}
	if err := os.WriteFile(op.keyPath, enrolled.AdminKeyPEM, 0o600); err != nil {
		t.Fatalf("[%s] %v", label, &TenantAdminModeError{Step: "write operator key", TenantID: tenantID, Cause: err})
	}
	op.admin = helpers.NewTenantAdminSession(rest[0], enrolled)
	return op, userID
}

// AsTenantOperator runs fn with the runner acting as op, a session from
// NewTenantOperatorSession, and then acts as the tenant admin again.
func (r *TestRunner) AsTenantOperator(op *tenantAdminSession, fn func()) {
	r.t.Helper()
	admin := r.tenantAdmin
	r.tenantAdmin = op
	defer func() { r.tenantAdmin = admin }()
	fn()
}

// AsSystemAdmin runs fn with every command sent with the system admin's
// credentials, even a tenant-data command, and then acts as the tenant admin
// again. A test selects the system caller with it explicitly, rather than
// through the command routing tables.
func (r *TestRunner) AsSystemAdmin(fn func()) {
	r.t.Helper()
	admin := r.tenantAdmin
	r.tenantAdmin = nil
	defer func() { r.tenantAdmin = admin }()
	fn()
}

// AsTenantAdminOnly runs fn with every command sent with the tenant admin's
// credentials, even a system-admin command. The runner must act as a tenant
// admin (ActAsTenantAdmin).
func (r *TestRunner) AsTenantAdminOnly(fn func()) {
	r.t.Helper()
	if r.tenantAdmin == nil {
		r.t.Fatal("AsTenantAdminOnly: the runner does not act as a tenant admin")
	}
	r.tenantAdminForAll = true
	defer func() { r.tenantAdminForAll = false }()
	fn()
}
