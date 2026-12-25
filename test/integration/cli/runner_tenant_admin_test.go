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
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// harnessRunners returns two runners acting, through act, as the admin of one
// package tenant already provisioned at a REST endpoint that refuses and
// counts every request, and that count.
func harnessRunners(t *testing.T, act func(r *TestRunner, tenantID string)) ([2]*TestRunner, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)

	tenantID := PackageTenantKey("harness-" + t.Name())
	lookupSharedTenant(tenantID).admin = helpers.NewProvisionedTenantAdminSession(server.URL, &helpers.ProvisionedTenant{
		TenantID: tenantID, AdminCertPEM: []byte("cert"), AdminKeyPEM: []byte("key"),
		AdminBearer: "provisioned", AdminBearerExpiresAt: time.Now().Add(time.Hour),
	})

	var runners [2]*TestRunner
	for i := range runners {
		runners[i] = &TestRunner{t: t}
		act(runners[i], tenantID)
	}
	return runners, &requests
}

// TestPackageTenantKeyIsOneTenantPerPrefix guards #3465: the tests of a file
// act in one provisioned tenant, which outlives the test that minted it.
func TestPackageTenantKeyIsOneTenantPerPrefix(t *testing.T) {
	var first string
	t.Run("minting test", func(t *testing.T) {
		registerTransportParent(t)
		first = PackageTenantKey("harness-a")
	})
	shared := lookupSharedTenant(first)
	require.NotNil(t, shared, "the tenant outlives the test that minted it")

	require.Equal(t, first, PackageTenantKey("harness-a"))
	require.Same(t, shared, lookupSharedTenant(PackageTenantKey("harness-a")))
	require.NotEqual(t, first, PackageTenantKey("harness-b"))
}

// TestActAsTenantAdminSharesTheProvisioningLogin guards #3465: the runners of
// a shared tenant use the bearer provisioning logged in for and send the
// cluster no login of their own.
func TestActAsTenantAdminSharesTheProvisioningLogin(t *testing.T) {
	runners, requests := harnessRunners(t, (*TestRunner).ActAsTenantAdmin)
	for _, r := range runners {
		require.NoError(t, r.tenantAdmin.prepare(t))
		token, err := quicli.LoadToken(r.tenantAdmin.tokenPath)
		require.NoError(t, err)
		require.Contains(t, token.AccessToken, "provisioned")
	}
	require.Same(t, runners[0].tenantAdmin.admin, runners[1].tenantAdmin.admin)
	require.Zero(t, requests.Load(), "requests sent to the cluster")
}

// TestActAsTenantAdminWithOwnLoginLogsIn: a runner that may end its session
// never gets the shared bearer, so it cannot log the others out.
func TestActAsTenantAdminWithOwnLoginLogsIn(t *testing.T) {
	runners, _ := harnessRunners(t, (*TestRunner).ActAsTenantAdminWithOwnLogin)
	for _, r := range runners {
		// The certificate is not a real one, so the login itself fails.
		var modeErr *TenantAdminModeError
		require.ErrorAs(t, r.tenantAdmin.prepare(t), &modeErr)
		require.Equal(t, "tenant admin login", modeErr.Step)
		_, err := quicli.LoadToken(r.tenantAdmin.tokenPath)
		require.True(t, os.IsNotExist(err), "a failed login stored a session: %v", err)
	}
	require.NotSame(t, runners[0].tenantAdmin.admin, runners[1].tenantAdmin.admin)
}
