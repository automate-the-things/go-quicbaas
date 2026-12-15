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

// TestTenantBarrier_CLIStatusEveryTransport initialises a tenant barrier
// (strategy none) over REST, then reads its status through the quicbaas CLI
// on every transport. The CLI runs as the tenant's admin: the tenant barrier
// verbs are tenant-only, so the system tenant is refused them.
func TestTenantBarrier_CLIStatusEveryTransport(t *testing.T) {
	tenantID := fmt.Sprintf("tb-cli-%d", time.Now().UnixNano())
	bearer := tenantAdminBearer(t, tenantID)

	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()
	status, _, body, err := initTenantBarrier(ctx, tenantID, bearer, tenantBarrierInitReq{Strategy: "none"})
	require.NoErrorf(t, err, "init %s: network error", tenantID)
	require.Equalf(t, http.StatusNoContent, status, "init %s: expected 204 got %d body=%s", tenantID, status, body)

	byTransport := enabledCLITransports(t)

	for _, tr := range cliTransports {
		cfg := byTransport[tr]
		t.Run(string(tr), func(t *testing.T) {
			stdout, stderr, err := runBarrierStatus(t, cfg, tenantID, true, true)
			require.NoErrorf(t, err, "%s: iam tenant barrier status failed\nstdout: %s\nstderr: %s", tr, stdout, stderr)
			require.Contains(t, stdout, tenantID)
			require.Regexp(t, `Initialized:\s+true`, stdout)
		})
	}
}

// TestTenantBarrier_CLIStatusRefusedEveryTransport is the negative side of
// TestTenantBarrier_CLIStatusEveryTransport. A tenant that was never created
// is refused on every transport: REST answers a 4xx and the CLI fails on
// REST, gRPC, QUIC, MCP and Unix with an error that names the tenant or the
// refusal. A tenant that exists but whose barrier was never initialised gets,
// on every transport, the answer the REST status handler gives the same
// principal (the system admin, as the CLI runner authenticates): a refusal
// there is a CLI failure on all five, and a 200 must say Initialized false,
// never true.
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
				stdout, stderr, err := runBarrierStatus(t, cfg, tenantID, false, false)
				require.Errorf(t, err, "%s: status of unknown tenant %s must fail\nstdout: %s", tr, tenantID, stdout)
				require.NotRegexp(t, `Initialized:\s+true`, stdout)
				require.Regexpf(t, refusal, stdout+stderr,
					"%s: the refusal must name the tenant or say not found/forbidden\nstdout: %s\nstderr: %s", tr, stdout, stderr)
			})
		}
	})

	t.Run("uninitialised barrier", func(t *testing.T) {
		tenantID := fmt.Sprintf("tb-cli-uninit-%d", time.Now().UnixNano())
		tenantAdminBearer(t, tenantID)

		ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
		defer cancel()
		status, resp, body, err := statusTenantBarrier(ctx, tenantID, admin)
		require.NoErrorf(t, err, "status %s: network error", tenantID)
		refused := status != http.StatusOK
		if refused {
			require.Truef(t, status >= 400 && status < 500,
				"REST status of an uninitialised barrier must be 200 or a 4xx refusal; got %d body=%s", status, body)
		} else {
			require.NotNilf(t, resp, "REST status 200 with no body for %s", tenantID)
			require.Falsef(t, resp.Initialized, "REST reports the never-initialised barrier of %s as initialized; body=%s", tenantID, body)
		}

		for _, tr := range cliTransports {
			cfg := byTransport[tr]
			t.Run(string(tr), func(t *testing.T) {
				stdout, stderr, err := runBarrierStatus(t, cfg, tenantID, false, !refused)
				require.NotRegexp(t, `Initialized:\s+true`, stdout)
				if refused {
					require.Errorf(t, err, "%s: REST refused (%d) but the CLI succeeded\nstdout: %s", tr, status, stdout)
					return
				}
				require.NoErrorf(t, err, "%s: REST answered 200 but the CLI failed\nstdout: %s\nstderr: %s", tr, stdout, stderr)
				require.Contains(t, stdout, tenantID)
				require.Regexp(t, `Initialized:\s+false`, stdout)
			})
		}
	})
}

// enabledCLITransports returns the CLI suite's transport configurations by
// transport, after requiring each of cliTransports to be present and enabled.
func enabledCLITransports(t *testing.T) map[cli.Transport]cli.TransportConfig {
	t.Helper()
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
// table` over cfg's transport, as the admin of tenantID when asTenantAdmin
// is set and as the system admin otherwise. The tenant barrier verbs are
// tenant-only: the system tenant is refused them on every transport.
func runBarrierStatus(t *testing.T, cfg cli.TransportConfig, tenantID string, asTenantAdmin, expectSuccess bool) (string, string, error) {
	t.Helper()
	runner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
	require.NoError(t, runner.Authenticate())
	if asTenantAdmin {
		runner.ActAsTenantAdmin(tenantID)
	}
	return runner.Run(cli.CommandDef{
		Name:          "iam tenant barrier status",
		Args:          []string{"iam", "tenant", "barrier", "status", "--tenant", tenantID, "--output", "table"},
		ExpectSuccess: expectSuccess,
		Timeout:       60 * time.Second,
	})
}
