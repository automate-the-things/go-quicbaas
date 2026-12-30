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

// ActAsSecurityOfficer makes the runner act as the system tenant's Security
// Officer, the one principal holding the cross-tenant shared-state
// permission (shared_state:manage) that clearing the embedding cache needs.
// The Security Officer is the one test/integration/helpers enrols for the
// whole process (helpers.SecurityOfficerCredential); TestMain releases it.
//
// The runner presents it the way ActAsTenantAdmin presents a tenant admin:
// every command but a system-admin control-plane command runs under its
// certificate and bearer, in the system tenant, on whichever transport this
// runner drives. It calls t.Fatal on any failure.
func (r *TestRunner) ActAsSecurityOfficer() {
	r.t.Helper()
	rest := helpers.GetRESTEndpoints()
	if len(rest) == 0 {
		r.t.Fatalf("[%s] %v", r.transport, &SecurityOfficerModeError{Step: "find REST endpoint", Cause: &MissingRESTEndpointError{}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), tenantAdminLoginTimeout)
	defer cancel()
	officer, err := helpers.SecurityOfficerCredential(ctx, rest[0])
	if err != nil {
		r.t.Fatalf("[%s] %v", r.transport, &SecurityOfficerModeError{Step: "security officer credential", Cause: err})
	}

	session := newTenantAdminSession(r.t.TempDir(), officer.TenantID)
	if err := os.WriteFile(session.certPath, officer.AdminCertPEM, 0o600); err != nil {
		r.t.Fatalf("[%s] %v", r.transport, &SecurityOfficerModeError{Step: "write security officer certificate", Cause: err})
	}
	if err := os.WriteFile(session.keyPath, officer.AdminKeyPEM, 0o600); err != nil {
		r.t.Fatalf("[%s] %v", r.transport, &SecurityOfficerModeError{Step: "write security officer key", Cause: err})
	}
	session.admin = helpers.NewProvisionedTenantAdminSession(rest[0], officer)
	r.tenantAdmin = session
}

// AsSecurityOfficer runs fn with the runner acting as the Security Officer
// (ActAsSecurityOfficer), and then acts as it did before again.
func (r *TestRunner) AsSecurityOfficer(fn func()) {
	r.t.Helper()
	previous := r.tenantAdmin
	defer func() { r.tenantAdmin = previous }()
	r.ActAsSecurityOfficer()
	fn()
}

// SecurityOfficerModeError reports a step of ActAsSecurityOfficer that failed.
type SecurityOfficerModeError struct {
	Step  string
	Cause error
}

func (e *SecurityOfficerModeError) Error() string {
	return "security-officer mode: " + e.Step + ": " + e.Cause.Error()
}

func (e *SecurityOfficerModeError) Unwrap() error { return e.Cause }
