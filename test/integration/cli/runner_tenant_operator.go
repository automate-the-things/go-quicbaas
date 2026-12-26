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
	"os"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// NewTenantOperatorSession enrols a tenant operator (go-qrdb's Operator role,
// nothing more) in the tenant the runner's tenant admin acts in, and returns
// its session for AsTenantOperator. The runner must act as a tenant admin
// (ActAsTenantAdmin); the tenant is provisioned first if it is not yet. It
// calls t.Fatal on any failure.
func (r *TestRunner) NewTenantOperatorSession() *tenantAdminSession {
	r.t.Helper()
	if r.tenantAdmin == nil {
		r.t.Fatal("NewTenantOperatorSession: the runner does not act as a tenant admin")
	}
	if err := r.tenantAdmin.prepare(r.t); err != nil {
		r.t.Fatalf("[%s] %v", r.transport, err)
	}
	tenantID := r.tenantAdmin.tenantID

	rest := helpers.GetRESTEndpoints()
	if len(rest) == 0 {
		r.t.Fatalf("[%s] %v", r.transport, &TenantAdminModeError{Step: "find REST endpoint", TenantID: tenantID, Cause: &MissingRESTEndpointError{}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), tenantAdminLoginTimeout)
	defer cancel()
	adminBearer, err := r.TenantAdminBearer(ctx)
	if err != nil {
		r.t.Fatalf("[%s] %v", r.transport, err)
	}
	enrolled, err := helpers.EnrollTenantOperatorIn(ctx, rest[0], tenantID, adminBearer)
	if err != nil {
		r.t.Fatalf("[%s] %v", r.transport, err)
	}

	op := newTenantAdminSession(r.t.TempDir(), tenantID)
	if err := os.WriteFile(op.certPath, enrolled.AdminCertPEM, 0o600); err != nil {
		r.t.Fatalf("[%s] %v", r.transport, &TenantAdminModeError{Step: "write operator certificate", TenantID: tenantID, Cause: err})
	}
	if err := os.WriteFile(op.keyPath, enrolled.AdminKeyPEM, 0o600); err != nil {
		r.t.Fatalf("[%s] %v", r.transport, &TenantAdminModeError{Step: "write operator key", TenantID: tenantID, Cause: err})
	}
	op.admin = helpers.NewTenantAdminSession(rest[0], enrolled)
	return op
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
