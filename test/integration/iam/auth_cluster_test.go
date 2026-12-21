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
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// asSystemAdmin returns a view of tc whose HTTP helpers send the fixture
// system admin's bearer. It is for system-tenant calls only: creating,
// listing, reading, updating and deleting tenants. The cluster it is called
// on is unchanged and stays unauthenticated. The view shares tc's HTTP
// client and holds no gRPC connection, so closing it is a no-op.
func (tc *testCluster) asSystemAdmin() *testCluster {
	view := *tc
	view.grpcConn = nil
	view.bearer = func(ctx context.Context) (string, error) {
		return helpers.AuthSystemAdminContext(ctx, tc.httpEndpoint)
	}
	return &view
}

// asTenantAdmin returns a view of tc whose HTTP helpers send the bearer of
// tenantID's own admin. A shared tenant (shared_tenant_test.go) uses its
// package-owned admin session and is deleted only after m.Run. For any other
// tenant, the first call has the system admin provision it and deletes it
// when t ends (helpers.TenantAdmin), so the test does not create or delete
// that tenant itself. The bearer is bound to tenantID and is renewed with the
// admin certificate when it nears expiry. The view shares tc's HTTP client
// and holds no gRPC connection, so closing it is a no-op.
func (tc *testCluster) asTenantAdmin(t *testing.T, tenantID string) *testCluster {
	t.Helper()
	session := sharedTenantAdmin(tenantID)
	if session == nil {
		session = helpers.TenantAdmin(t, tc.httpEndpoint, tenantID)
	}
	view := *tc
	view.grpcConn = nil
	view.bearer = session.Bearer
	return &view
}

// asGDPRCaller returns the asTenantAdmin view of tc for tenantID whose POST
// and PUT requests carry the system admin's bearer instead. Reads run as the
// tenant's admin (the system principal is refused a tenant's records); POST
// and PUT run as the system admin (tenants:create is system-tenant only),
// except backup-code generation and export requests, which are the tenant's
// own and run as its admin (isTenantDataOut).
func (tc *testCluster) asGDPRCaller(t *testing.T, tenantID string) *testCluster {
	t.Helper()
	view := tc.asTenantAdmin(t, tenantID)
	view.writeBearer = func(ctx context.Context) (string, error) {
		return helpers.AuthSystemAdminContext(ctx, tc.httpEndpoint)
	}
	return view
}

// tenantAdminAccountID returns the account id of the tenant admin the
// asTenantAdmin view authenticates as: the signed uid claim of its bearer,
// which is the account the server resolves that caller to.
func (tc *testCluster) tenantAdminAccountID(t *testing.T, tenantID string) string {
	t.Helper()
	view := tc.asTenantAdmin(t, tenantID)
	bearer, err := view.bearer(context.Background())
	require.NoError(t, err)
	parts := strings.Split(bearer, ".")
	require.Len(t, parts, 3, "the tenant admin's bearer should be a JWT")
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	require.NoError(t, err)
	var claims struct {
		UID json.RawMessage `json:"uid"`
	}
	require.NoError(t, json.Unmarshal(payload, &claims))
	uid := strings.Trim(string(claims.UID), `"`)
	require.NotEmpty(t, uid, "the tenant admin's bearer should carry its account id")
	return uid
}
