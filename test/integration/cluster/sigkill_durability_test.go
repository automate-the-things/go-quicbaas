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

package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	// clusterContainersEnv names all admitted voting node containers,
	// space-separated.
	// The Makefile's integration-test-cluster recipe exports it.
	clusterContainersEnv = "QUICBAAS_CLUSTER_CONTAINERS"

	sigkillClusterWrites   = 200
	sigkillDockerTimeout   = 2 * time.Minute
	sigkillRecoveryTimeout = 3 * time.Minute
)

// runDocker runs one docker CLI command, fails the test with its output when
// it does not succeed and returns its output otherwise.
func runDocker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sigkillDockerTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	require.NoError(t, err, "docker %s: %s", strings.Join(args, " "), out)
	return string(out)
}

// containerRESTURLs returns the plain-HTTP REST base URL of each container.
// The compose file publishes container port 8080 on an ephemeral host port,
// which a docker start may change, so the port is read from docker each time.
func containerRESTURLs(t *testing.T, containers []string) []string {
	t.Helper()
	urls := make([]string, len(containers))
	for i, name := range containers {
		lines := strings.Fields(runDocker(t, "port", name, "8080/tcp"))
		require.NotEmpty(t, lines, "container %s publishes no REST port", name)
		// "0.0.0.0:32768" or "[::]:32768": the host port follows the last colon.
		port := lines[0][strings.LastIndex(lines[0], ":")+1:]
		require.NotEmpty(t, port, "container %s REST port mapping %q", name, lines[0])
		urls[i] = "http://localhost:" + port
	}
	return urls
}

// clusterMemberCount returns the number of members the node at url lists in
// its cluster status.
func clusterMemberCount(t *testing.T, url string) int {
	t.Helper()
	client := newTenantOperatorRESTClient(t, 10*time.Second)
	resp, err := client.Get(url + "/api/v1/cluster/status")
	require.NoError(t, err, "GET %s/api/v1/cluster/status", url)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s/api/v1/cluster/status", url)
	var status struct {
		Members []json.RawMessage `json:"members"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&status), "decode cluster status from %s", url)
	return len(status.Members)
}

// sigkillAck is one write the cluster acknowledged.
type sigkillAck struct {
	key   string
	value []byte
}

// TestSIGKILLAllVotersAcknowledgedWritesSurvive writes through the cluster,
// SIGKILLs all admitted voting node containers at once, starts them again and
// checks that every write the cluster acknowledged is readable on each node.
func TestSIGKILLAllVotersAcknowledgedWritesSurvive(t *testing.T) {
	containers := strings.Fields(os.Getenv(clusterContainersEnv))
	if len(containers) == 0 {
		t.Skip(clusterContainersEnv + " not set: the voting node containers to SIGKILL are unknown")
	}
	require.GreaterOrEqual(t, len(containers), 3, "%s must name all admitted voting node containers", clusterContainersEnv)

	urls := containerRESTURLs(t, containers)
	require.True(t, waitReady(t, urls[0], clusterSettleTimeout), "node 1 ready before the writes")
	before := append([]string(nil), urls...)

	// A voter left out of the variable would survive the kill and could supply
	// the entries the others lost, so the cluster must name no other member.
	pollUntil(t, clusterSettleTimeout, "every admitted voter is named in "+clusterContainersEnv,
		func(context.Context) (bool, error) { return clusterMemberCount(t, urls[0]) == len(containers), nil })

	// Writes go to the first container, which serves them through the Raft leader;
	// kvPut fails the test unless the write gets a 2xx, so every write that
	// returns is one the cluster acknowledged.
	base := time.Now().UnixNano()
	acked := make([]sigkillAck, 0, sigkillClusterWrites)
	for i := 0; i < sigkillClusterWrites; i++ {
		w := sigkillAck{
			key:   fmt.Sprintf("sigkill-%d-%03d", base, i),
			value: []byte(fmt.Sprintf("sigkill-cluster-%03d", i)),
		}
		kvPut(t, urls[0], w.key, w.value)
		acked = append(acked, w)
	}
	t.Logf("cluster acknowledged %d writes; SIGKILL %v", len(acked), containers)

	runDocker(t, append([]string{"kill", "-s", "KILL"}, containers...)...)
	runDocker(t, append([]string{"start"}, containers...)...)
	urls = containerRESTURLs(t, containers)
	// Later tests read the node URLs from the environment, so move it to the new ports.
	require.NoError(t, helpers.RebindNodeURLs(before, urls), "point the suite at the restarted nodes")

	for n, url := range urls {
		require.True(t, waitReady(t, url, sigkillRecoveryTimeout), "node %d ready after SIGKILL", n+1)
	}

	for n, url := range urls {
		for _, w := range acked {
			pollUntil(t, clusterSettleTimeout, fmt.Sprintf("node %d reads acknowledged key %s", n+1, w.key),
				func(context.Context) (bool, error) {
					return bytes.Equal(kvGet(t, url, w.key), w.value), nil
				})
		}
	}
}
