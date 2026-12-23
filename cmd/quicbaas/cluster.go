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

// Package main provides the QuicBaaS command-line interface.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// systemShardID is the shard the cluster commands read by default.
const systemShardID uint64 = 1

// newClusterCommands creates the cluster management command group.
func newClusterCommands() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "Cluster management commands (status)",
		Long: `Cluster management commands for monitoring QuicBaaS cluster nodes.

These commands read go-qrdb's cluster membership service through the
QuicBaaS SDK.

Note: Use the global --address flag to specify the server address.`,
	}

	cmd.AddCommand(newClusterStatusCommand())

	return cmd
}

// clusterMemberView is one replica of a shard as cluster status prints it.
type clusterMemberView struct {
	ReplicaID uint64 `json:"replica_id"`
	Address   string `json:"address"`
	Leader    bool   `json:"leader"`
}

// clusterStatusView is a shard's membership and leader as cluster status
// prints it.
type clusterStatusView struct {
	ShardID uint64 `json:"shard_id"`
	// ShardPresent is false when the node reports no such shard, as a node
	// that runs without Raft does.
	ShardPresent bool                `json:"shard_present"`
	LeaderID     uint64              `json:"leader_id"`
	HasLeader    bool                `json:"has_leader"`
	Members      []clusterMemberView `json:"members"`
}

// qrdbClusterClients returns go-qrdb's cluster clients from the SDK client.
func qrdbClusterClients(client quicbaas.Client) (*qrdbcluster.Clients, error) {
	mgmt := client.ClusterMgmt()
	if mgmt == nil {
		return nil, api.NewOperationFailedError("get cluster clients", fmt.Errorf("the client has no cluster management service"))
	}
	clients, err := mgmt.QRDBCluster()
	if err != nil {
		return nil, api.NewOperationFailedError("get cluster clients", err)
	}
	if clients == nil || clients.Membership == nil {
		return nil, api.NewOperationFailedError("get cluster clients", fmt.Errorf("the transport has no cluster membership service"))
	}
	return clients, nil
}

// readClusterStatus reads the shard's members and leader from go-qrdb's
// membership client. A node without the system shard, as a node that runs
// without Raft is, gets a view with ShardPresent false and no error; any
// other missing shard is an error.
func readClusterStatus(ctx context.Context, m qrdbcluster.Membership, shardID uint64) (*clusterStatusView, error) {
	members, err := m.Members(ctx, shardID)
	if err != nil {
		var absent *qrdbcluster.ShardNotFoundError
		if shardID == systemShardID && errors.As(err, &absent) {
			return &clusterStatusView{ShardID: shardID, Members: []clusterMemberView{}}, nil
		}
		return nil, api.NewOperationFailedError("get cluster members", err)
	}
	leaderID, hasLeader, err := m.Leader(ctx, shardID)
	if err != nil {
		return nil, api.NewOperationFailedError("get cluster leader", err)
	}
	view := &clusterStatusView{
		ShardID:      shardID,
		ShardPresent: true,
		HasLeader:    hasLeader,
		Members:      make([]clusterMemberView, 0, len(members)),
	}
	if hasLeader {
		view.LeaderID = leaderID
	}
	for _, member := range members {
		view.Members = append(view.Members, clusterMemberView{
			ReplicaID: member.ReplicaID,
			Address:   member.Address,
			Leader:    hasLeader && member.ReplicaID == leaderID,
		})
	}
	return view, nil
}

// newClusterStatusCommand creates the cluster status command.
func newClusterStatusCommand() *cobra.Command {
	var (
		outputFormat string
		shardID      uint64
	)

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show cluster status and node information",
		Long: `Display the replicas of a shard and its leader.

Calls go-qrdb's membership service: Members and Leader for the shard
(--shard, default 1, the system shard). For each replica it shows:
  - Replica ID
  - Address
  - Role (leader/follower)

A node that runs without Raft (quicbaasd start) has no system shard. The
command then succeeds, says that the shard is absent, and lists no leader and
no replicas; in JSON, shard_present is false.

Note: Use the global --address flag to specify the server address.

Example:
  quicbaas cluster status --address localhost:50051
  quicbaas cluster status --shard 2 --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if outputFormat != "json" && outputFormat != "table" {
				return api.NewInvalidFormatMessageError("output format", outputFormat)
			}

			ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
			defer cancel()

			client, err := createSDKClient()
			if err != nil {
				return api.NewOperationFailedError("create client", err)
			}
			defer func() { _ = closeSDKClient() }()

			clients, err := qrdbClusterClients(client)
			if err != nil {
				return err
			}
			view, err := readClusterStatus(ctx, clients.Membership, shardID)
			if err != nil {
				return err
			}

			if outputFormat == "json" {
				return printClusterStatusJSON(os.Stdout, view)
			}
			return printClusterStatusTable(os.Stdout, view)
		},
	}

	// --address and --timeout are global flags defined in main.go.
	cmd.Flags().StringVar(&outputFormat, "output", "table", "Output format (json, table)")
	cmd.Flags().Uint64Var(&shardID, "shard", systemShardID, "Shard to show (1 is the system shard)")

	return cmd
}

// printClusterStatusJSON prints the shard view as JSON.
func printClusterStatusJSON(w io.Writer, view *clusterStatusView) error {
	data, err := json.MarshalIndent(view, "", "  ")
	if err != nil {
		return api.NewMarshalError(err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

// printClusterStatusTable prints the shard view as a table.
func printClusterStatusTable(out io.Writer, view *clusterStatusView) error {
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)

	fmt.Fprintf(w, "Shard:\t%d\n", view.ShardID)
	if view.HasLeader {
		fmt.Fprintf(w, "Leader:\t%d\n", view.LeaderID)
	} else {
		fmt.Fprintln(w, "Leader:\tnone")
	}
	if !view.ShardPresent {
		fmt.Fprintf(w, "This node reports no Raft shard %d: it runs without Raft (quicbaasd start), or the shard is not loaded.\n", view.ShardID)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "REPLICA\tADDRESS\tROLE")
	for _, m := range view.Members {
		role := "follower"
		if m.Leader {
			role = "leader"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\n", m.ReplicaID, m.Address, role)
	}
	return w.Flush()
}
