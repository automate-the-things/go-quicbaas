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
// on every transport. The CLI runs as the system admin, who may READ any
// tenant's barrier status.
func TestTenantBarrier_CLIStatusEveryTransport(t *testing.T) {
	tenantID := fmt.Sprintf("tb-cli-%d", time.Now().UnixNano())
	bearer := tenantAdminBearer(t, tenantID)

	ctx, cancel := context.WithTimeout(context.Background(), restTimeout)
	defer cancel()
	status, _, body, err := initTenantBarrier(ctx, tenantID, bearer, tenantBarrierInitReq{Strategy: "none"})
	require.NoErrorf(t, err, "init %s: network error", tenantID)
	require.Equalf(t, http.StatusNoContent, status, "init %s: expected 204 got %d body=%s", tenantID, status, body)

	byTransport := map[cli.Transport]cli.TransportConfig{}
	for _, cfg := range cli.GetTransportConfigs() {
		byTransport[cfg.Transport] = cfg
	}
	for _, tr := range cliTransports {
		cfg, ok := byTransport[tr]
		require.True(t, ok, "GetTransportConfigs has no %s", tr)
		require.True(t, cfg.Enabled, "GetTransportConfigs has %s disabled", tr)
	}

	for _, tr := range cliTransports {
		cfg := byTransport[tr]
		t.Run(string(tr), func(t *testing.T) {
			runner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
			require.NoError(t, runner.Authenticate())
			stdout, stderr, err := runner.Run(cli.CommandDef{
				Name:          "iam tenant barrier status",
				Args:          []string{"iam", "tenant", "barrier", "status", "--tenant", tenantID, "--output", "table"},
				ExpectSuccess: true,
				Timeout:       60 * time.Second,
			})
			require.NoErrorf(t, err, "%s: iam tenant barrier status failed\nstdout: %s\nstderr: %s", tr, stdout, stderr)
			require.Contains(t, stdout, tenantID)
			require.Regexp(t, `Initialized:\s+true`, stdout)
		})
	}
}
