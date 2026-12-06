//go:build integration

package multiprotocol

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// everyTransport is the set of transports the package daemon serves.
var everyTransport = []cli.Transport{
	cli.TransportREST,
	cli.TransportGRPC,
	cli.TransportQUIC,
	cli.TransportMCP,
	cli.TransportUnix,
}

// requireEveryTransportServed fails t unless cli.GetTransportConfigs returns
// each of everyTransport enabled, and returns the configs by transport.
func requireEveryTransportServed(t *testing.T) map[cli.Transport]cli.TransportConfig {
	t.Helper()
	require.NotNil(t, packageDaemon, "the package daemon is not running")
	byTransport := map[cli.Transport]cli.TransportConfig{}
	for _, cfg := range cli.GetTransportConfigs() {
		byTransport[cfg.Transport] = cfg
	}
	for _, tr := range everyTransport {
		cfg, ok := byTransport[tr]
		require.True(t, ok, "GetTransportConfigs has no %s", tr)
		require.True(t, cfg.Enabled, "GetTransportConfigs has %s disabled", tr)
	}
	return byTransport
}

// TestDaemon_ServesEveryTransport checks the package daemon serves REST,
// gRPC, QUIC, MCP and the Unix socket: each answers the system admin's
// `cluster status`.
func TestDaemon_ServesEveryTransport(t *testing.T) {
	configs := requireEveryTransportServed(t)
	for _, tr := range everyTransport {
		cfg := configs[tr]
		t.Run(string(tr), func(t *testing.T) {
			runner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
			require.NoError(t, runner.Authenticate(), "[%s] system admin login", tr)
			stdout, stderr, err := runner.Run(cli.ClusterStatusCommand())
			require.NoError(t, err, "[%s] cluster status: stdout=%s stderr=%s", tr, stdout, stderr)
			require.NotEmpty(t, stdout+stderr, "[%s] cluster status printed nothing", tr)
		})
	}
}
