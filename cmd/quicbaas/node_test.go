// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
)

// nodeTestServer is the cluster client of a server that holds members, a Raft
// address per node for each shard. It refuses a change of a shard in refuse.
type nodeTestServer struct {
	mockClusterClientForRebalance
	members map[uint64]map[uint64]string
	refuse  map[uint64]error
	readErr error
	calls   []string
}

func (n *nodeTestServer) Status(context.Context) (*cluster.ClusterStatus, error) {
	if n.readErr != nil {
		return nil, n.readErr
	}
	status := &cluster.ClusterStatus{Healthy: true}
	for shardID, nodes := range n.members {
		status.Shards = append(status.Shards, cluster.ClusterShard{ShardID: shardID, Replicas: slices.Sorted(maps.Keys(nodes))})
	}
	return status, nil
}

func (n *nodeTestServer) Nodes(context.Context) (*cluster.NodesResponse, error) {
	if n.readErr != nil {
		return nil, n.readErr
	}
	all := map[uint64]string{}
	for _, nodes := range n.members {
		maps.Copy(all, nodes)
	}
	resp := &cluster.NodesResponse{}
	for _, nodeID := range slices.Sorted(maps.Keys(all)) {
		resp.Nodes = append(resp.Nodes, cluster.NodeInfo{
			ID: strconv.FormatUint(nodeID, 10), Address: all[nodeID], State: cluster.NodeStateHealthy,
		})
	}
	return resp, nil
}

func (n *nodeTestServer) AddNode(_ context.Context, req *cluster.AddNodeRequest) error {
	n.calls = append(n.calls, fmt.Sprintf("add shard=%d node=%d address=%s", req.ShardID, req.NodeID, req.Address))
	if err := n.refuse[req.ShardID]; err != nil {
		return err
	}
	n.members[req.ShardID][req.NodeID] = req.Address
	return nil
}

func (n *nodeTestServer) RemoveNode(_ context.Context, req *cluster.RemoveNodeRequest) error {
	n.calls = append(n.calls, fmt.Sprintf("remove shard=%d node=%s", req.ShardID, req.NodeID))
	if err := n.refuse[req.ShardID]; err != nil {
		return err
	}
	nodeID, err := strconv.ParseUint(req.NodeID, 10, 64)
	if err != nil {
		return err
	}
	delete(n.members[req.ShardID], nodeID)
	return nil
}

// nodeTestClient is the CLI test client whose cluster client is a
// nodeTestServer.
type nodeTestClient struct {
	mockSDKClient
	server *nodeTestServer
}

func (c *nodeTestClient) Cluster() cluster.Client { return c.server }

// useNodeTestServer points the node commands at a server whose shards 1 and 2
// have the nodes 1 to 3.
func useNodeTestServer(t *testing.T) *nodeTestServer {
	t.Helper()
	server := &nodeTestServer{members: map[uint64]map[uint64]string{}}
	for _, shardID := range []uint64{1, 2} {
		server.members[shardID] = map[uint64]string{1: "10.0.0.1:63001", 2: "10.0.0.2:63001", 3: "10.0.0.3:63001"}
	}

	origFactory, origTimeout, origFormat := sdkClientFactory, globalTimeout, nodeOutputFormat
	t.Cleanup(func() {
		sdkClientFactory, globalTimeout, nodeOutputFormat = origFactory, origTimeout, origFormat
	})
	sdkClientFactory = func() (quicbaas.Client, error) { return &nodeTestClient{server: server}, nil }
	globalTimeout = 5 * time.Second
	return server
}

// runNodeCommand runs "node" with args and returns what it wrote to standard
// output.
func runNodeCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newNodeCommands()
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	var err error
	out := captureStdoutOutput(func() { err = cmd.Execute() })
	return out, err
}

func TestNodeAdd_CallsTheServer(t *testing.T) {
	server := useNodeTestServer(t)

	out, err := runNodeCommand(t, "add", "4", "10.0.0.4:63001")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"add shard=1 node=4 address=10.0.0.4:63001",
		"add shard=2 node=4 address=10.0.0.4:63001",
	}, server.calls)
	assert.Contains(t, out, "Node 4 added to shards 1, 2")
}

func TestNodeAdd_GoesOnWhereTheServerRefused(t *testing.T) {
	server := useNodeTestServer(t)
	server.refuse = map[uint64]error{2: errors.New(errors.ErrUnavailable, "raft", "not the leader")}

	out, err := runNodeCommand(t, "add", "4", "10.0.0.4:63001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not the leader")
	assert.Contains(t, err.Error(), "add node 4, shard 2 (already added to shard 1)")
	assert.NotContains(t, out, "added to")

	server.refuse, server.calls = nil, nil
	_, err = runNodeCommand(t, "add", "4", "10.0.0.4:63001")
	require.NoError(t, err)
	assert.Equal(t, []string{"add shard=2 node=4 address=10.0.0.4:63001"}, server.calls)
}

func TestNodeRemove_CallsTheServer(t *testing.T) {
	server := useNodeTestServer(t)
	delete(server.members[1], 3)

	out, err := runNodeCommand(t, "remove", "3")
	require.NoError(t, err)
	assert.Equal(t, []string{"remove shard=2 node=3"}, server.calls, "only a shard that has the node is asked")
	assert.Contains(t, out, "Node 3 removed from shard 2")
}

func TestNodeRemove_ShowsTheServersError(t *testing.T) {
	server := useNodeTestServer(t)
	server.refuse = map[uint64]error{1: errors.New(errors.ErrForbidden, "authz", "membership refused")}

	out, err := runNodeCommand(t, "remove", "3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "membership refused")
	assert.NotContains(t, out, "removed")
	assert.Equal(t, []string{"remove shard=1 node=3"}, server.calls)
}

func TestNodeList_ShowsTheServersMembers(t *testing.T) {
	server := useNodeTestServer(t)

	out, err := runNodeCommand(t, "list", "--output", "json")
	require.NoError(t, err)
	var nodes []nodeListEntry
	require.NoError(t, json.Unmarshal([]byte(out), &nodes))
	assert.Equal(t, []nodeListEntry{
		{NodeID: "1", Address: "10.0.0.1:63001", Status: "HEALTHY"},
		{NodeID: "2", Address: "10.0.0.2:63001", Status: "HEALTHY"},
		{NodeID: "3", Address: "10.0.0.3:63001", Status: "HEALTHY"},
	}, nodes)

	server.readErr = errors.New(errors.ErrUnavailable, "server", "no answer")
	_, err = runNodeCommand(t, "list")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no answer")
}

func TestNodeCommand_ReplaceFlagsOnlyOnReplace(t *testing.T) {
	for _, c := range newNodeCommands().Commands() {
		if c.Name() == "replace" {
			continue
		}
		for _, flag := range []string{"auto-replace", "health-check-interval", "health-check-timeout", "evacuation-timeout", "verify-data"} {
			assert.Nil(t, c.Flags().Lookup(flag), "node %s has the flag --%s", c.Name(), flag)
		}
	}
}

func TestNodeCommand_AsksForNoChangeOnABadRequest(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"add, node ID not a number", []string{"add", "node-4", "10.0.0.4:63001"}, "node ID"},
		{"add, node ID 0", []string{"add", "0", "10.0.0.4:63001"}, "greater than 0"},
		{"add, a member already", []string{"add", "3", "10.0.0.3:63001"}, "already exists"},
		{"add, unknown output", []string{"add", "4", "10.0.0.4:63001", "--output", "xml"}, "unsupported output format"},
		{"remove, node ID not a number", []string{"remove", "node-3"}, "node ID"},
		{"remove, not a member", []string{"remove", "9"}, "not found"},
		{"remove, unknown output", []string{"remove", "3", "--output", "xml"}, "unsupported output format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := useNodeTestServer(t)
			_, err := runNodeCommand(t, tt.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Empty(t, server.calls)
		})
	}
}

func TestNodeCommand_StatusWithoutAShardOrWithAnError(t *testing.T) {
	for _, args := range [][]string{{"add", "4", "10.0.0.4:63001"}, {"remove", "3"}} {
		server := useNodeTestServer(t)
		server.readErr = errors.New(errors.ErrUnavailable, "server", "no answer")
		_, err := runNodeCommand(t, args...)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no answer")

		server.readErr, server.members = nil, nil
		_, err = runNodeCommand(t, args...)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no shard")
		assert.Empty(t, server.calls)
	}
}

func TestNewNodeCommands(t *testing.T) {
	cmd := newNodeCommands()

	require.NotNil(t, cmd)
	assert.Equal(t, "node", cmd.Use)
	assert.Contains(t, cmd.Short, "Node management")

	// Verify subcommands are registered
	subcommands := cmd.Commands()
	commandNames := make([]string, len(subcommands))
	for i, subcmd := range subcommands {
		commandNames[i] = subcmd.Name()
	}

	assert.Contains(t, commandNames, "add", "add command should be registered")
	assert.Contains(t, commandNames, "remove", "remove command should be registered")
	assert.Contains(t, commandNames, "replace", "replace command should be registered")
	assert.Contains(t, commandNames, "list", "list command should be registered")
}

func TestNodeAddCommand(t *testing.T) {
	cmd := newNodeAddCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "add <node-id> <address>", cmd.Use)
	assert.Contains(t, cmd.Short, "Add node")

	// Verify flags exist
	outputFlag := cmd.Flags().Lookup("output")
	require.NotNil(t, outputFlag)
	assert.Equal(t, "table", outputFlag.DefValue)
}

func TestNodeAddCommandHelp(t *testing.T) {
	cmd := newNodeAddCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "add")
	assert.Contains(t, output, "Add")
	assert.Contains(t, output, "--output")
	assert.NotContains(t, output, "--health-check")
}

func TestNodeAddCommandInvalidArgs(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		expectError bool
	}{
		{
			name:        "no arguments",
			args:        []string{},
			expectError: true,
		},
		{
			name:        "one argument",
			args:        []string{"node-1"},
			expectError: true,
		},
		{
			name:        "too many arguments",
			args:        []string{"node-1", "addr1", "extra"},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newNodeAddCommand()
			cmd.SetArgs(tt.args)

			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)

			err := cmd.Execute()
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestNodeRemoveCommand(t *testing.T) {
	cmd := newNodeRemoveCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "remove <node-id>", cmd.Use)
	assert.Contains(t, cmd.Short, "Remove")

	// Verify flags exist
	outputFlag := cmd.Flags().Lookup("output")
	require.NotNil(t, outputFlag)
	assert.Equal(t, "table", outputFlag.DefValue)
}

func TestNodeRemoveCommandHelp(t *testing.T) {
	cmd := newNodeRemoveCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "remove")
	assert.Contains(t, output, "Remove")
	assert.Contains(t, output, "--output")
	assert.NotContains(t, output, "--evacuation-timeout")
	assert.NotContains(t, output, "--verify-data")
}

func TestNodeReplaceCommand(t *testing.T) {
	cmd := newNodeReplaceCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "replace <old-id> <new-id> <address>", cmd.Use)
	assert.Contains(t, cmd.Short, "Replace")

	// Verify flags exist
	evacuationTimeoutFlag := cmd.Flags().Lookup("evacuation-timeout")
	require.NotNil(t, evacuationTimeoutFlag)
	assert.Equal(t, "30m0s", evacuationTimeoutFlag.DefValue)

	verifyDataFlag := cmd.Flags().Lookup("verify-data")
	require.NotNil(t, verifyDataFlag)
	assert.Equal(t, "true", verifyDataFlag.DefValue)

	autoReplaceFlag := cmd.Flags().Lookup("auto-replace")
	require.NotNil(t, autoReplaceFlag)
	assert.Equal(t, "false", autoReplaceFlag.DefValue)

	outputFlag := cmd.Flags().Lookup("output")
	require.NotNil(t, outputFlag)
	assert.Equal(t, "table", outputFlag.DefValue)
}

func TestNodeReplaceCommandHelp(t *testing.T) {
	cmd := newNodeReplaceCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "replace")
	assert.Contains(t, output, "Replace")
	assert.Contains(t, output, "--evacuation-timeout")
	assert.Contains(t, output, "--auto-replace")
	assert.Contains(t, output, "--verify-data")
}

func TestNodeListCommand(t *testing.T) {
	cmd := newNodeListCommand()

	require.NotNil(t, cmd)
	assert.Equal(t, "list", cmd.Use)
	assert.Contains(t, cmd.Short, "List all")

	// Verify flags exist
	outputFlag := cmd.Flags().Lookup("output")
	require.NotNil(t, outputFlag)
	assert.Equal(t, "table", outputFlag.DefValue)
}

func TestNodeListCommandHelp(t *testing.T) {
	cmd := newNodeListCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "list")
	assert.Contains(t, output, "List")
}

func TestNodeListCommandInvalidArgs(t *testing.T) {
	cmd := newNodeListCommand()
	cmd.SetArgs([]string{"extra-arg"})

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	err := cmd.Execute()
	// List command should accept 0 args, so extra args should error
	assert.Error(t, err)
}
