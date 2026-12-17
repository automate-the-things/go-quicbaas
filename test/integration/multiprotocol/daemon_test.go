//go:build integration

package multiprotocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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
// gRPC, QUIC, MCP and the Unix socket: each answers a write and a read back
// by the system admin.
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
			// secrets on MCP. cluster status has its own test below.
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

// TestDaemon_ClusterStatusOnEveryTransport checks the SDK cluster client's
// Status, which `cluster status` calls, decodes the single-node daemon's
// reply on every transport (#3159: REST, QUIC and MCP rejected it as
// "invalid response type"), and the CLI prints it as JSON.
func TestDaemon_ClusterStatusOnEveryTransport(t *testing.T) {
	configs := requireEveryTransportServed(t)
	status := cli.CommandDef{
		Name:          "cluster status output=json",
		Args:          []string{"cluster", "status", "--output", "json"},
		ExpectSuccess: true,
		Timeout:       30 * time.Second,
	}
	for _, tr := range everyTransport {
		cfg := configs[tr]
		t.Run(string(tr), func(t *testing.T) {
			runner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
			require.NoError(t, runner.Authenticate(), "[%s] system admin login", tr)
			stdout, stderr, err := runner.Run(status)
			require.NoError(t, err, "[%s] cluster status: stdout=%s stderr=%s", tr, stdout, stderr)
			require.NotContains(t, stdout+stderr, "invalid response type", "[%s] cluster status", tr)
			start := strings.Index(stdout, "{")
			require.GreaterOrEqual(t, start, 0, "[%s] cluster status printed no JSON: %s", tr, stdout)
			var got struct {
				Healthy   *bool `json:"healthy"`
				NodeCount *int  `json:"node_count"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout[start:]), &got), "[%s] cluster status JSON: %s", tr, stdout)
			require.NotNil(t, got.Healthy, "[%s] cluster status JSON has no healthy: %s", tr, stdout)
			require.NotNil(t, got.NodeCount, "[%s] cluster status JSON has no node_count: %s", tr, stdout)
			// The CLI prints these even for a zero-value status, so assert
			// the single-node daemon's topology: one healthy member.
			require.True(t, *got.Healthy, "[%s] single-node daemon is not healthy: %s", tr, stdout)
			require.Equal(t, 1, *got.NodeCount, "[%s] single-node daemon's node_count: %s", tr, stdout)
		})
	}
}
