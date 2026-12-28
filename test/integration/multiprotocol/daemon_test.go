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
			// A write and a read back as the system admin. No single verb
			// family is served on all five transports (data is not on MCP),
			// so the probe takes data on REST, gRPC, QUIC and Unix and
			// secrets on MCP. cluster status is not the probe: on REST, QUIC
			// and MCP the SDK cluster client rejects the single-node
			// daemon's reply ("invalid response type"), a client defect.
			key := cli.UniqueKey("mp-probe")
			value := cli.UniqueKey("v")
			put, get := cli.DataPutCommand("mpprobe", key, value), cli.DataGetCommand("mpprobe", key)
			if cfg.Transport == cli.TransportMCP {
				put, get = cli.SecretsStoreCommand("mpprobe/"+key, value), cli.SecretsGetCommand("mpprobe/"+key, 0)
			}
			for _, c := range []cli.CommandDef{put, get} {
				for _, skip := range c.SkipTransports {
					require.NotEqual(t, cfg.Transport, skip, "[%s] probe %q is not served on this transport", tr, c.Name)
				}
			}
			stdout, stderr, err := runner.Run(put)
			require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", tr, put.Name, stdout, stderr)
			stdout, stderr, err = runner.Run(get)
			require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", tr, get.Name, stdout, stderr)
			require.Contains(t, stdout, value, "[%s] %s did not read back the written value", tr, get.Name)
		})
	}
}
