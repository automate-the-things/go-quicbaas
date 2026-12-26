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
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	// clusterContainersEnv names every joined node container, space-separated;
	// the crash test SIGKILLs all of them. The Makefile's
	// integration-test-cluster recipe exports it.
	clusterContainersEnv = "QUICBAAS_CLUSTER_CONTAINERS"

	sigkillClusterEntityType = "sigkill_cluster_durability"
	sigkillClusterWrites     = 200
	// sigkillClusterVoters is the least number of joined node containers the
	// crash test kills: the three bootstrap voters, plus every node that joined.
	sigkillClusterVoters   = 3
	sigkillDockerTimeout   = 2 * time.Minute
	sigkillRecoveryTimeout = 3 * time.Minute
)

// dialClusterNode opens a lazy gRPC connection to endpoint, so it can be
// created while the node is still down.
func dialClusterNode(t *testing.T, endpoint string) pb.QuicBaaSClient {
	t.Helper()
	// The crash target passes the stack's CA; without it the test fails
	// rather than skipping, since only the crash target names containers.
	cfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "the crash test needs the stack's CA; set %s", helpers.IntegrationCAFileEnv)
	conn, err := grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(cfg)),
		withTenantOperator(t),
	)
	require.NoError(t, err, "dial %s", endpoint)
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewQuicBaaSClient(conn)
}

// dialClusterNodeAt is dialClusterNode with the bearer logged in at loginURL,
// the REST endpoint of the node at endpoint, so the node called is the node
// that issued the bearer.
func dialClusterNodeAt(t *testing.T, endpoint, loginURL string) pb.QuicBaaSClient {
	t.Helper()
	cfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "the crash test needs the stack's CA; set %s", helpers.IntegrationCAFileEnv)
	conn, err := grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(cfg)),
		grpc.WithPerRPCCredentials(helpers.TenantOperatorGRPCCredentialsAt(t, loginURL)),
	)
	require.NoError(t, err, "dial %s", endpoint)
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewQuicBaaSClient(conn)
}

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

// containerGRPCClients dials the gRPC port of each container. The compose
// file publishes container ports 50051 and 8080 on ephemeral host ports,
// which a docker start may change, so the ports are read from docker each
// time. Each client's bearer is logged in at its container's REST port, so
// it is issued by the node the client calls.
func containerGRPCClients(t *testing.T, containers []string) []pb.QuicBaaSClient {
	t.Helper()
	rest, err := url.Parse(helpers.GetRESTEndpoints()[0])
	require.NoError(t, err, "parse the first REST endpoint")
	clients := make([]pb.QuicBaaSClient, len(containers))
	for i, name := range containers {
		port := containerHostPort(t, name, "50051/tcp")
		restPort := containerHostPort(t, name, "8080/tcp")
		loginURL := rest.Scheme + "://localhost:" + restPort
		clients[i] = dialClusterNodeAt(t, "localhost:"+port, loginURL)
	}
	return clients
}

// containerSDKClients opens an SDK client on the gRPC port of each container
// for go-qrdb's membership reads, with each bearer logged in at the
// container's REST port, as containerGRPCClients does. Each client is retried
// until within has passed, so a container that is still starting can be named.
func containerSDKClients(t *testing.T, containers []string, within time.Duration) []quicbaas.Client {
	t.Helper()
	rest, err := url.Parse(helpers.GetRESTEndpoints()[0])
	require.NoError(t, err, "parse the first REST endpoint")
	clients := make([]quicbaas.Client, len(containers))
	for i, name := range containers {
		port := containerHostPort(t, name, "50051/tcp")
		loginURL := rest.Scheme + "://localhost:" + containerHostPort(t, name, "8080/tcp")
		clients[i] = helpers.MembershipClientAtWithin(t, "localhost:"+port, loginURL, within)
	}
	return clients
}

// containerRESTURLs returns each container's REST URL on its current published
// 8080/tcp host port, in the scheme of the suite's first REST endpoint.
func containerRESTURLs(t *testing.T, containers []string) []string {
	t.Helper()
	rest, err := url.Parse(helpers.GetRESTEndpoints()[0])
	require.NoError(t, err, "parse the first REST endpoint")
	urls := make([]string, len(containers))
	for i, name := range containers {
		urls[i] = rest.Scheme + "://localhost:" + containerHostPort(t, name, "8080/tcp")
	}
	return urls
}

// containerGRPCEndpoints returns each container's gRPC endpoint on its
// current published 50051/tcp host port, in the form the Makefile gives
// QUICBAAS_NODE<n>_GRPC ("localhost:<port>").
func containerGRPCEndpoints(t *testing.T, containers []string) []string {
	t.Helper()
	endpoints := make([]string, len(containers))
	for i, name := range containers {
		endpoints[i] = "localhost:" + containerHostPort(t, name, "50051/tcp")
	}
	return endpoints
}

// containerHostPort returns the host port docker published for the
// container's port, such as "50051/tcp".
func containerHostPort(t *testing.T, name, containerPort string) string {
	t.Helper()
	lines := strings.Fields(runDocker(t, "port", name, containerPort))
	require.NotEmpty(t, lines, "container %s publishes no %s port", name, containerPort)
	// "0.0.0.0:32768" or "[::]:32768": the host port follows the last colon.
	port := lines[0][strings.LastIndex(lines[0], ":")+1:]
	require.NotEmpty(t, port, "container %s %s port mapping %q", name, containerPort, lines[0])
	return port
}

// TestSIGKILLAllVotersAcknowledgedWritesSurvive writes through the cluster,
// checks that every cluster member is one of the named containers, SIGKILLs
// every joined node container at once, starts them again and checks that every write the cluster acknowledged is readable on each node.
func TestSIGKILLAllVotersAcknowledgedWritesSurvive(t *testing.T) {
	containers := strings.Fields(os.Getenv(clusterContainersEnv))
	if len(containers) == 0 {
		t.Skip(clusterContainersEnv + " not set: the voting node containers to SIGKILL are unknown")
	}
	require.GreaterOrEqual(t, len(containers), sigkillClusterVoters, "%s must name every joined node container", clusterContainersEnv)

	clients := containerGRPCClients(t, containers)
	members := containerSDKClients(t, containers, clusterSettleTimeout)

	// Writes go to the first container, which serves them through the Raft leader; a Put
	// that returns nil is a write the cluster acknowledged.
	pollUntil(t, clusterSettleTimeout, "cluster has a leader before the writes",
		func(ctx context.Context) (bool, error) { return shardHasLeader(members[0])(ctx) == nil, nil })
	// Every cluster member must be a container this test crashes: a member it
	// leaves running keeps a live copy and would mask lost writes on the others.
	pollUntil(t, clusterSettleTimeout, "every cluster member is a named container",
		func(ctx context.Context) (bool, error) {
			view, err := helpers.ShardView(ctx, members[0], 1)
			if err != nil {
				return false, err
			}
			return len(view.Members) == len(containers), nil
		})

	// The containers to SIGKILL must be exactly the voting replicas: each
	// container names its own replica ID (Health reports the local node),
	// and that set must equal the cluster's member set.
	pollUntil(t, clusterSettleTimeout, "the named containers are exactly the voting replicas",
		func(ctx context.Context) (bool, error) {
			view, err := helpers.ShardView(ctx, members[0], 1)
			if err != nil {
				return false, err
			}
			voters := make(map[string]bool, len(view.Members))
			for _, member := range view.Members {
				voters[member.ID] = true
			}
			named := make(map[uint64]string, len(clients))
			for i, client := range clients {
				health, err := client.Health(ctx, &pb.HealthRequest{})
				if err != nil {
					return false, err
				}
				id := health.GetNodeId()
				if prev, dup := named[id]; dup {
					return false, fmt.Errorf("containers %s and %s both report replica %d", prev, containers[i], id)
				}
				named[id] = containers[i]
				if !voters[strconv.FormatUint(id, 10)] {
					t.Logf("container %s reports replica %d, not a voting member %v", containers[i], id, view.Members)
					return false, nil
				}
			}
			return len(named) == len(voters), nil
		})

	base := uint64(time.Now().UnixNano())
	acked := make([]*pb.PutRequest, 0, sigkillClusterWrites)
	for i := 0; i < sigkillClusterWrites; i++ {
		put := &pb.PutRequest{
			EntityType: sigkillClusterEntityType,
			Id:         base + uint64(i),
			Data:       []byte(fmt.Sprintf("sigkill-cluster-%03d", i)),
		}
		ctx, cancel := context.WithTimeout(t.Context(), pollRequestTimeout)
		_, err := clients[0].Put(ctx, put)
		cancel()
		require.NoError(t, err, "put %d", i)
		acked = append(acked, put)
	}
	t.Logf("cluster acknowledged %d writes; SIGKILL %v", len(acked), containers)

	// A node reads no seal credential (docs/SPEC.md, node-package): a node
	// with no TPM restarts sealed over its kept data, and the suite, acting as
	// the operator, unseals it over the API with this passphrase.
	passphrase, err := helpers.SealPassphrase()
	require.NoError(t, err, "the passphrase the restarted nodes are unsealed with")

	urlsBefore := containerRESTURLs(t, containers)
	grpcBefore := containerGRPCEndpoints(t, containers)
	runDocker(t, append([]string{"kill", "-s", "KILL"}, containers...)...)
	runDocker(t, append([]string{"start"}, containers...)...)
	clients = containerGRPCClients(t, containers)
	// docker start can publish new host ports: point the suite's node URLs
	// and gRPC endpoints at the restarted containers so later tests do not
	// dial the old ports.
	urlsAfter := containerRESTURLs(t, containers)
	require.NoError(t, helpers.RebindNodeURLs(urlsBefore, urlsAfter),
		"rebind the suite's node URLs to the restarted containers")
	grpcAfter := containerGRPCEndpoints(t, containers)
	require.NoError(t, helpers.RebindNodeGRPCEndpoints(grpcBefore, grpcAfter),
		"rebind the suite's node gRPC endpoints to the restarted containers")

	for _, u := range urlsAfter {
		ctx, cancel := context.WithTimeout(t.Context(), sigkillRecoveryTimeout)
		err := helpers.UnsealSystemBarrier(ctx, helpers.NewHTTPClient(pollRequestTimeout), u, passphrase)
		cancel()
		require.NoError(t, err, "unseal %s over the API after the restart", u)
	}

	// A sealed node refuses the login, so the membership clients are opened
	// once every node is unsealed.
	members = containerSDKClients(t, containers, sigkillRecoveryTimeout)
	for n, member := range members {
		pollUntil(t, sigkillRecoveryTimeout, fmt.Sprintf("node %d sees a leader after SIGKILL", n+1),
			func(ctx context.Context) (bool, error) { return shardHasLeader(member)(ctx) == nil, nil })
	}

	for n, client := range clients {
		for _, put := range acked {
			pollUntil(t, clusterSettleTimeout, fmt.Sprintf("node %d reads acknowledged entity %d", n+1, put.Id),
				func(ctx context.Context) (bool, error) {
					err := entityReadable(client, put)(ctx)
					return err == nil, err
				})
		}
	}
}
