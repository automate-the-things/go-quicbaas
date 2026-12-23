//go:build integration

package multiprotocol

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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

// startClusteredDaemon starts a daemon with `quicbaasd cluster`, one node with
// Raft, on the package daemon's certificates, and points the environment at
// it for the rest of t.
func startClusteredDaemon(t *testing.T) *daemon {
	t.Helper()
	require.NotNil(t, packageDaemon, "the package daemon is not running")
	root, err := os.MkdirTemp("", "qbclu")
	require.NoError(t, err)
	ports, err := freePorts(1)
	require.NoError(t, err)
	d, err := startDaemonAs(root, packageDaemon.certsDir, "", "cluster",
		"--node-id", "1",
		"--raft-address", fmt.Sprintf("127.0.0.1:%d", ports[0]),
	)
	t.Cleanup(func() {
		if d != nil {
			if t.Failed() {
				d.printLogTail()
			}
			assert.NoError(t, d.stop(), "stop the clustered daemon")
		}
		_ = os.RemoveAll(root)
	})
	require.NoError(t, err, "start the clustered daemon")
	// The runner logs in at QUICBAAS_NODE1_URL, so the bearer must come from
	// the daemon the test reads.
	for k, v := range d.environment() {
		t.Setenv(k, v)
	}
	return d
}

// clusterStatusJSON is the JSON `cluster status --output json` prints.
type clusterStatusJSON struct {
	ShardID      uint64 `json:"shard_id"`
	ShardPresent bool   `json:"shard_present"`
	LeaderID     uint64 `json:"leader_id"`
	HasLeader    bool   `json:"has_leader"`
	Members      []struct {
		ReplicaID uint64 `json:"replica_id"`
		Address   string `json:"address"`
		Leader    bool   `json:"leader"`
	} `json:"members"`
}

// readClusterStatus runs `cluster status --output json` as the logged-in
// system admin on transport at address, and returns the decoded view and
// stdout.
func readClusterStatus(t *testing.T, transport cli.Transport, address string) (clusterStatusJSON, string) {
	t.Helper()
	tr := transport
	status := cli.CommandDef{
		Name:          "cluster status output=json",
		Args:          []string{"cluster", "status", "--output", "json"},
		ExpectSuccess: true,
		Timeout:       30 * time.Second,
	}
	runner := cli.NewTestRunner(t, transport, address)
	require.NoError(t, runner.Authenticate(), "[%s] system admin login", tr)
	stdout, stderr, err := runner.Run(status)
	require.NoError(t, err, "[%s] cluster status: stdout=%s stderr=%s", tr, stdout, stderr)
	require.NotContains(t, stdout+stderr, "invalid response type", "[%s] cluster status", tr)
	start := strings.Index(stdout, "{")
	require.GreaterOrEqual(t, start, 0, "[%s] cluster status printed no JSON: %s", tr, stdout)
	var got clusterStatusJSON
	require.NoError(t, json.Unmarshal([]byte(stdout[start:]), &got), "[%s] cluster status JSON: %s", tr, stdout)
	return got, stdout
}

// TestDaemon_ClusterStatusOnEveryTransport checks that `cluster status`, which
// reads Members and Leader from ClusterMgmt().QRDBCluster(), works on every
// transport for the logged-in system admin: over REST, QUIC and MCP it goes
// through the SDK's authenticated cluster client (#3159). The daemon runs
// `quicbaasd cluster`, one node with Raft: shard 1 has an elected leader that
// is one of its members.
func TestDaemon_ClusterStatusOnEveryTransport(t *testing.T) {
	d := startClusteredDaemon(t)
	for _, tr := range everyTransport {
		t.Run(string(tr), func(t *testing.T) {
			got, stdout := readClusterStatus(t, tr, d.address(tr))
			require.Equal(t, uint64(1), got.ShardID, "[%s] cluster status shard: %s", tr, stdout)
			require.True(t, got.ShardPresent, "[%s] cluster status reports the shard absent: %s", tr, stdout)
			require.True(t, got.HasLeader, "[%s] cluster status reports no leader: %s", tr, stdout)
			require.NotEmpty(t, got.Members, "[%s] cluster status lists no members: %s", tr, stdout)
			leaderListed := false
			for _, m := range got.Members {
				require.NotEmpty(t, m.Address, "[%s] member %d has no address: %s", tr, m.ReplicaID, stdout)
				if m.Leader && m.ReplicaID == got.LeaderID {
					leaderListed = true
				}
			}
			require.True(t, leaderListed, "[%s] leader %d is not a listed member marked leader: %s", tr, got.LeaderID, stdout)
		})
	}
}

// TestDaemon_ClusterStatusStandaloneOnEveryTransport checks that the package
// daemon, which runs `quicbaasd start` and so has no Raft shard, answers
// `cluster status` on every transport with the system shard absent: no
// leader and no members.
func TestDaemon_ClusterStatusStandaloneOnEveryTransport(t *testing.T) {
	configs := requireEveryTransportServed(t)
	for _, tr := range everyTransport {
		cfg := configs[tr]
		t.Run(string(tr), func(t *testing.T) {
			got, stdout := readClusterStatus(t, cfg.Transport, cfg.Address)
			require.Equal(t, uint64(1), got.ShardID, "[%s] cluster status shard: %s", tr, stdout)
			require.False(t, got.ShardPresent, "[%s] cluster status reports the shard present: %s", tr, stdout)
			require.False(t, got.HasLeader, "[%s] cluster status reports a leader: %s", tr, stdout)
			require.Equal(t, uint64(0), got.LeaderID, "[%s] cluster status leader: %s", tr, stdout)
			require.Empty(t, got.Members, "[%s] cluster status lists members: %s", tr, stdout)
		})
	}
}
