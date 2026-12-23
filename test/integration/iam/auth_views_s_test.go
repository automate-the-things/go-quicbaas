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
// +build integration

package iam_test

import (
	"testing"
)

// setupSessionSelf is setupUserForSessionTests for tests that call the
// caller-scoped session routes (/api/v1/iam/sessions...). It creates a tenant
// and a PIV user in it, the user created by the tenant's owner, binds a
// fixture-CA client certificate to the user through the invite flow and logs
// the user in once. It returns the tenant, the user and a view of tc whose
// HTTP helpers send that user's own bearer. The user holds the fixture role,
// since user create refuses a user without a role; the session routes act on
// the caller's own sessions whatever its role. The caller deletes the tenant
// with cleanupSessionTests. The view holds no gRPC connection, so closing it is a
// no-op.
func setupSessionSelf(t *testing.T, tc *testCluster) (tenantID, userID string, self *testCluster) {
	t.Helper()
	return sessionSelfIn(t, tc, createSessionTenant(t, tc), "session")
}

// sharedSessionSelf is setupSessionSelf on the package's shared session
// tenant (shared_tenant_test.go): the PIV user and its session are the
// test's own, so a test that asserts only on its user's sessions shares the
// tenant.
func sharedSessionSelf(t *testing.T, tc *testCluster) (tenantID, userID string, self *testCluster) {
	t.Helper()
	// The label names the user's email, so on the shared tenant it is unique.
	return sessionSelfIn(t, tc, sharedSessionTenantID(t, tc), "session-"+generateUniqueUsername())
}

func sessionSelfIn(t *testing.T, tc *testCluster, tenantID, label string) (string, string, *testCluster) {
	t.Helper()
	// One login, one session: every self-call reuses this bearer so the
	// test's own calls add no sessions of their own.
	// The tenant's owner creates the user: the system tenant has no reach
	// into a tenant's users.
	user := enrollPIVUser(t, tc.asResolver(t, tenantID), tenantID, label, fixtureRoleID(tenantID))
	return tenantID, user.id, pivUserView(t, tc, user)
}
