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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// fakeQRDBClusterSDKClient is an SDK client whose ClusterMgmt().QRDBCluster()
// returns the fake go-qrdb cluster clients. Any other method panics.
type fakeQRDBClusterSDKClient struct {
	quicbaas.Client
	mgmt *fakeQRDBClusterMgmt
}

func (c *fakeQRDBClusterSDKClient) ClusterMgmt() quicbaas.ClusterManagementService { return c.mgmt }
func (c *fakeQRDBClusterSDKClient) Close() error                                   { return nil }

type fakeQRDBClusterMgmt struct {
	quicbaas.ClusterManagementService
	clients *qrdbcluster.Clients
	err     error
}

func (m *fakeQRDBClusterMgmt) QRDBCluster() (*qrdbcluster.Clients, error) { return m.clients, m.err }

// fakeQRDBMembership answers Members and Leader with fixed values.
type fakeQRDBMembership struct {
	qrdbcluster.Membership
	members     []qrdbcluster.Member
	leaderID    uint64
	hasLeader   bool
	membersErr  error
	leaderErr   error
	shards      []uint64
	leaderCalls int
}

func (m *fakeQRDBMembership) Members(_ context.Context, shardID uint64) ([]qrdbcluster.Member, error) {
	m.shards = append(m.shards, shardID)
	return m.members, m.membersErr
}

func (m *fakeQRDBMembership) Leader(_ context.Context, shardID uint64) (uint64, bool, error) {
	m.leaderCalls++
	return m.leaderID, m.hasLeader, m.leaderErr
}

// useFakeQRDBCluster installs an SDK client serving clients for the
// duration of the test.
func useFakeQRDBCluster(t *testing.T, clients *qrdbcluster.Clients, err error) {
	t.Helper()
	origTimeout := globalTimeout
	globalTimeout = 5 * time.Second
	resetSDKClient()
	var client quicbaas.Client = &fakeQRDBClusterSDKClient{mgmt: &fakeQRDBClusterMgmt{clients: clients, err: err}}
	sdkClientHolder.Store(&client)
	t.Cleanup(func() {
		resetSDKClient()
		globalTimeout = origTimeout
	})
}

func threeReplicaMembership() *fakeQRDBMembership {
	return &fakeQRDBMembership{
		members: []qrdbcluster.Member{
			{ReplicaID: 1, Address: "node-1:7000"},
			{ReplicaID: 2, Address: "node-2:7000"},
			{ReplicaID: 3, Address: "node-3:7000"},
		},
		leaderID:  2,
		hasLeader: true,
	}
}

func runClusterStatus(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newClusterStatusCommand()
	cmd.SetArgs(args)
	return captureRoleStdout(t, cmd.Execute)
}

// TestNewClusterCommands tests the cluster commands creation.
func TestNewClusterCommands(t *testing.T) {
	log = createTestLoggerForCluster(t)

	cmd := newClusterCommands()
	require.NotNil(t, cmd)
	assert.Equal(t, "cluster", cmd.Use)
	assert.Contains(t, cmd.Long, "go-qrdb")

	var foundStatus bool
	for _, c := range cmd.Commands() {
		if c.Use == "status" {
			foundStatus = true
		}
	}
	assert.True(t, foundStatus, "cluster status command should exist")
}

// TestClusterStatusFlags checks the status command's flags and help text.
func TestClusterStatusFlags(t *testing.T) {
	cmd := newClusterStatusCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "status", cmd.Use)

	output := cmd.Flags().Lookup("output")
	require.NotNil(t, output)
	assert.Equal(t, "table", output.DefValue)

	shard := cmd.Flags().Lookup("shard")
	require.NotNil(t, shard)
	assert.Equal(t, "1", shard.DefValue)

	assert.Contains(t, cmd.Long, "Members")
	assert.Contains(t, cmd.Long, "Leader")
	assert.NotContains(t, cmd.Long, "heartbeat")
	assert.NotContains(t, cmd.Long, "Health")
}

// TestNewClusterStatusCommand tests the cluster status command creation.
func TestNewClusterStatusCommand(t *testing.T) {
	log = createTestLoggerForCluster(t)

	t.Run("StatusCommandCreated", func(t *testing.T) {
		cmd := newClusterStatusCommand()
		require.NotNil(t, cmd)
		assert.Equal(t, "status", cmd.Use)
		assert.NotEmpty(t, cmd.Short)
		assert.NotEmpty(t, cmd.Long)
		assert.NotNil(t, cmd.Flags().Lookup("output"))
	})

	t.Run("InvalidOutputFormat", func(t *testing.T) {
		cmd := newClusterStatusCommand()
		cmd.SetArgs([]string{"--output", "invalid"})
		assert.Error(t, cmd.Execute())
	})
}

// TestClusterStatusTable prints the shard's replicas with the leader marked.
func TestClusterStatusTable(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	out, err := runClusterStatus(t)
	require.NoError(t, err)
	assert.Equal(t, []uint64{1}, m.shards, "the system shard is the default")
	assert.Contains(t, out, "REPLICA")
	assert.Contains(t, out, "ADDRESS")
	assert.Contains(t, out, "ROLE")
	assert.Regexp(t, `2\s+node-2:7000\s+leader`, out)
	assert.Regexp(t, `1\s+node-1:7000\s+follower`, out)
	assert.Regexp(t, `Leader:\s+2`, out)
	assert.NotContains(t, out, "reports no Raft shard")
}

// TestClusterStatusJSON prints the shard view as JSON for the --shard given.
func TestClusterStatusJSON(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	out, err := runClusterStatus(t, "--output", "json", "--shard", "7")
	require.NoError(t, err)
	assert.Equal(t, []uint64{7}, m.shards)

	var view struct {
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
	require.NoError(t, json.Unmarshal([]byte(out), &view))
	assert.Equal(t, uint64(7), view.ShardID)
	assert.True(t, view.ShardPresent)
	assert.Equal(t, uint64(2), view.LeaderID)
	assert.True(t, view.HasLeader)
	require.Len(t, view.Members, 3)
	assert.Equal(t, "node-3:7000", view.Members[2].Address)
	assert.False(t, view.Members[0].Leader)
	assert.True(t, view.Members[1].Leader)
}

// TestClusterStatusNoLeader marks no replica as leader.
func TestClusterStatusNoLeader(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.leaderID, m.hasLeader = 2, false
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	out, err := runClusterStatus(t)
	require.NoError(t, err)
	assert.Regexp(t, `Leader:\s+none`, out)
	assert.NotContains(t, out, "leader\n")
}

// TestClusterStatusMembersError returns the Members error.
func TestClusterStatusMembersError(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.membersErr = errors.New("shard 1 not found")
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	_, err := runClusterStatus(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shard 1 not found")
}

// TestClusterStatusNoSystemShardJSON answers a node without the system
// shard, as a node without Raft is, with an absent shard and no error.
func TestClusterStatusNoSystemShardJSON(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.membersErr = fmt.Errorf("members: %w", &qrdbcluster.ShardNotFoundError{ShardID: 1})
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	out, err := runClusterStatus(t, "--output", "json")
	require.NoError(t, err)

	var view map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &view))
	assert.Equal(t, float64(1), view["shard_id"])
	assert.Equal(t, false, view["shard_present"])
	assert.Equal(t, false, view["has_leader"])
	assert.Equal(t, float64(0), view["leader_id"])
	members, ok := view["members"].([]any)
	require.True(t, ok, "members is a list, not null: %v", view["members"])
	assert.Empty(t, members)
	assert.Equal(t, 0, m.leaderCalls, "Leader is not called when the shard is absent")
}

// TestClusterStatusNoSystemShardTable says in the table that the system
// shard is absent, with no leader and no replica.
func TestClusterStatusNoSystemShardTable(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.membersErr = &qrdbcluster.ShardNotFoundError{ShardID: 1}
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	out, err := runClusterStatus(t)
	require.NoError(t, err)
	assert.Contains(t, out, "This node reports no Raft shard 1")
	assert.Regexp(t, `Leader:\s+none`, out)
	assert.Contains(t, out, "REPLICA")
	assert.NotContains(t, out, "ealthy")
}

// TestClusterStatusOtherShardNotFound keeps a missing shard other than the
// system shard an error.
func TestClusterStatusOtherShardNotFound(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.membersErr = &qrdbcluster.ShardNotFoundError{ShardID: 7}
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	_, err := runClusterStatus(t, "--shard", "7")
	require.Error(t, err)
	var absent *qrdbcluster.ShardNotFoundError
	require.ErrorAs(t, err, &absent)
	assert.Equal(t, uint64(7), absent.ShardID)
}

// TestClusterStatusLeaderError returns the Leader error.
func TestClusterStatusLeaderError(t *testing.T) {
	log = createTestLoggerForCluster(t)
	m := threeReplicaMembership()
	m.leaderErr = errors.New("leader lookup failed")
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: m}, nil)

	_, err := runClusterStatus(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "leader lookup failed")
}

// TestClusterStatusClientsError returns the QRDBCluster error.
func TestClusterStatusClientsError(t *testing.T) {
	log = createTestLoggerForCluster(t)
	useFakeQRDBCluster(t, nil, errors.New("cluster clients unavailable"))

	_, err := runClusterStatus(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cluster clients unavailable")
}

// TestClusterStatusInvalidOutput refuses an unknown output format before
// it dials.
func TestClusterStatusInvalidOutput(t *testing.T) {
	log = createTestLoggerForCluster(t)
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: threeReplicaMembership()}, nil)

	_, err := runClusterStatus(t, "--output", "xml")
	require.Error(t, err)
}

// createTestLoggerForCluster creates a logger for cluster tests.
func createTestLoggerForCluster(t *testing.T) *logger.Logger {
	logConfig := logger.LogConfig{
		Level:     "error",
		Format:    "json",
		Output:    "stderr",
		Component: "test",
	}
	testLog, err := logger.New(logConfig)
	if err != nil {
		t.Fatalf("Failed to create test logger: %v", err)
	}
	return testLog
}
