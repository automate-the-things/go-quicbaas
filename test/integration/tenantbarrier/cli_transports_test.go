// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

package tenantbarrier

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// cliTransports is the CLI transport matrix the seal-enabled node serves.
var cliTransports = []cli.Transport{
	cli.TransportREST,
	cli.TransportGRPC,
	cli.TransportQUIC,
	cli.TransportMCP,
	cli.TransportUnix,
}

// TestTenantBarrier_CLIStatusEveryTransport reads a tenant barrier's status
// through the quicbaas CLI on every transport, as the tenant's own admin: the
// status permission is tenant-only, and the node refuses it to the system
// admin (TestTenantBarrier_CLIStatusRefusedEveryTransport, "system admin").
// The transports share one tenant, whose barrier cliTenantBarrier initialises
// once with strategy none.
func TestTenantBarrier_CLIStatusEveryTransport(t *testing.T) {
	enabledCLITransports(t)
	unsealSystemBarrier(t)

	cli.RunForAllTransportsAsTenantAdmin(t, "TenantBarrier_CLIStatus", "tb-cli", func(t *testing.T, runner *cli.TestRunner) {
		tenantID := runner.TenantAdminID()

		// The runner's first command provisions the tenant, which
		// TenantAdminBearer, called by cliTenantBarrier, needs.
		stdout, stderr, err := runBarrierStatusWith(t, runner, tenantID, true)
		require.NoErrorf(t, err, "%s: first iam tenant barrier status failed\nstdout: %s\nstderr: %s", t.Name(), stdout, stderr)

		cliTenantBarrier(t, runner)

		stdout, stderr, err = runBarrierStatusWith(t, runner, tenantID, true)
		require.NoErrorf(t, err, "%s: iam tenant barrier status failed\nstdout: %s\nstderr: %s", t.Name(), stdout, stderr)
		require.Contains(t, stdout, tenantID)
		require.Regexp(t, `Initialized:\s+true`, stdout)
	})
}

// TestTenantBarrier_CLIStatusRefusedEveryTransport is the negative side of
// TestTenantBarrier_CLIStatusEveryTransport. A tenant that was never created
// is refused on every transport: REST answers a 4xx and the CLI fails on
// REST, gRPC, QUIC, MCP and Unix with an error that names the tenant or the
// refusal. A tenant that exists but whose barrier was never initialised is
// read by its own admin: REST answers 200 with Initialized false, and the
// CLI says Initialized false on every transport, never true. The system admin
// is refused the status of a tenant's initialised barrier on every
// transport: the status permission is tenant-only, which the node refuses to
// the system tenant.
func TestTenantBarrier_CLIStatusRefusedEveryTransport(t *testing.T) {
	byTransport := enabledCLITransports(t)
	admin := adminBearer(t)

	t.Run("unknown tenant", func(t *testing.T) {
		tenantID := fmt.Sprintf("tb-cli-unknown-%d", time.Now().UnixNano())

		ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
		defer cancel()
		status, _, body, err := statusTenantBarrier(ctx, tenantID, admin)
		require.NoErrorf(t, err, "status %s: network error", tenantID)
		require.Truef(t, status >= 400 && status < 500,
			"REST status of a tenant that was never created must be refused with a 4xx; got %d body=%s", status, body)

		refusal := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(tenantID) + `|not found|forbidden|permission denied|does not exist`)
		for _, tr := range cliTransports {
			cfg := byTransport[tr]
			t.Run(string(tr), func(t *testing.T) {
				stdout, stderr, err := runBarrierStatus(t, cfg, tenantID, false)
				require.Errorf(t, err, "%s: status of unknown tenant %s must fail\nstdout: %s", tr, tenantID, stdout)
				require.NotRegexp(t, `Initialized:\s+true`, stdout)
				require.Regexpf(t, refusal, stdout+stderr,
					"%s: the refusal must name the tenant or say not found/forbidden\nstdout: %s\nstderr: %s", tr, stdout, stderr)
			})
		}
	})

	t.Run("uninitialised barrier", func(t *testing.T) {
		// The barrier of this tenant is never initialised.
		cli.RunForAllTransportsAsTenantAdmin(t, "TenantBarrier_CLIStatusUninit", "tb-cli-uninit", func(t *testing.T, runner *cli.TestRunner) {
			tenantID := runner.TenantAdminID()

			// The first command provisions the tenant, which
			// TenantAdminBearer needs.
			stdout, stderr, err := runBarrierStatusWith(t, runner, tenantID, true)

			ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
			defer cancel()
			bearer, berr := runner.TenantAdminBearer(ctx)
			require.NoErrorf(t, berr, "%s: tenant-admin bearer of tenant %s", t.Name(), tenantID)
			status, resp, body, rerr := statusTenantBarrier(ctx, tenantID, bearer)
			require.NoErrorf(t, rerr, "status %s: network error", tenantID)
			require.Equalf(t, http.StatusOK, status,
				"REST status of an uninitialised barrier read by its tenant admin must be 200; got %d body=%s", status, body)
			require.NotNilf(t, resp, "REST status 200 with no body for %s", tenantID)
			require.Falsef(t, resp.Initialized, "REST reports the never-initialised barrier of %s as initialized; body=%s", tenantID, body)

			require.NotRegexp(t, `Initialized:\s+true`, stdout)
			require.NoErrorf(t, err, "%s: iam tenant barrier status failed\nstdout: %s\nstderr: %s", t.Name(), stdout, stderr)
			require.Contains(t, stdout, tenantID)
			require.Regexp(t, `Initialized:\s+false`, stdout)
		})
	})

	t.Run("system admin", func(t *testing.T) {
		tenantID := fmt.Sprintf("tb-cli-sysadmin-%d", time.Now().UnixNano())
		bearer := tenantAdminBearer(t, tenantID)
		initNoneBarrier(t, tenantID, bearer)

		refusal := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(tenantID) + `|not found|forbidden|permission denied|does not exist`)
		for _, tr := range cliTransports {
			cfg := byTransport[tr]
			t.Run(string(tr), func(t *testing.T) {
				stdout, stderr, err := runBarrierStatus(t, cfg, tenantID, false)
				require.Errorf(t, err, "%s: the system admin's status read of %s must be refused\nstdout: %s", tr, tenantID, stdout)
				require.NotRegexp(t, `Initialized:\s+(true|false)`, stdout)
				require.Regexpf(t, refusal, stdout+stderr,
					"%s: the refusal must name the tenant or say not found/forbidden\nstdout: %s\nstderr: %s", tr, stdout, stderr)
			})
		}
	})
}

// enabledCLITransports returns the CLI suite's transport configurations by
// transport, after unsealing the node (once per run) and requiring each of
// cliTransports to be present and enabled.
func enabledCLITransports(t *testing.T) map[cli.Transport]cli.TransportConfig {
	t.Helper()
	// The CLI runner logs in at once: the node must have left its sealed
	// window first, whichever test runs first.
	unsealSystemBarrier(t)
	byTransport := map[cli.Transport]cli.TransportConfig{}
	for _, cfg := range cli.GetTransportConfigs() {
		byTransport[cfg.Transport] = cfg
	}
	for _, tr := range cliTransports {
		cfg, ok := byTransport[tr]
		require.True(t, ok, "GetTransportConfigs has no %s", tr)
		require.True(t, cfg.Enabled, "GetTransportConfigs has %s disabled", tr)
	}
	return byTransport
}

// runBarrierStatus runs `iam tenant barrier status --tenant <id> --output
// table` as the system admin over cfg's transport.
func runBarrierStatus(t *testing.T, cfg cli.TransportConfig, tenantID string, expectSuccess bool) (string, string, error) {
	t.Helper()
	runner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
	require.NoError(t, runner.Authenticate())
	return runBarrierStatusWith(t, runner, tenantID, expectSuccess)
}

// runBarrierStatusWith runs `iam tenant barrier status --tenant <id> --output
// table` on runner, as whichever admin the runner acts as: the tenant admin
// after ActAsTenantAdmin, the system admin otherwise. It does not
// authenticate the runner.
func runBarrierStatusWith(t *testing.T, runner *cli.TestRunner, tenantID string, expectSuccess bool) (string, string, error) {
	t.Helper()
	return runner.Run(cli.CommandDef{
		Name:          "iam tenant barrier status",
		Args:          []string{"iam", "tenant", "barrier", "status", "--tenant", tenantID, "--output", "table"},
		ExpectSuccess: expectSuccess,
		Timeout:       60 * time.Second,
	})
}
