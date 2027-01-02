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
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/cluster"
)

var (
	// nodeOutputFormat is the --output flag of the node commands.
	nodeOutputFormat string

	// Flags and settings of node replace, which works on the CLI's own node
	// table and not on the server's members.
	nodeHealthCheckInterval time.Duration
	nodeHealthCheckTimeout  time.Duration
	nodeEvacuationTimeout   time.Duration
	nodeVerifyData          bool
	nodeAutoReplace         bool
	nodeGracePeriod         time.Duration
	nodeMaxTransfers        int
)

// Flags of node add and node remove that the server does not act on yet. They
// have no variables, so they cannot change the settings of node replace.
const (
	flagHealthCheckInterval = "health-check-interval"
	flagHealthCheckTimeout  = "health-check-timeout"
	flagEvacuationTimeout   = "evacuation-timeout"
	flagVerifyData          = "verify-data"

	// flagNotUsed is what the help and the warning say of these flags.
	flagNotUsed = "not used by the server yet"
)

// currentNodeManager is the node table of node replace.
var currentNodeManager *NodeReplacementManager

// newNodeCommands creates the node management command group.
func newNodeCommands() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "node",
		Short: "Node management operations",
		Long: `Commands for the members of the cluster.

The server holds the membership. The add, remove and list commands ask it for
the members, add a member and remove one. The replace command works on the
CLI's own node table.`,
	}

	// Add subcommands
	cmd.AddCommand(newNodeAddCommand())
	cmd.AddCommand(newNodeRemoveCommand())
	cmd.AddCommand(newNodeReplaceCommand())
	cmd.AddCommand(newNodeListCommand())

	return cmd
}

// warnFlagsNotUsed writes one line to standard error for each of the named
// flags that the caller set. Standard output stays the result alone.
func warnFlagsNotUsed(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if cmd.Flags().Changed(name) {
			cmd.PrintErrf("Warning: --%s is %s\n", name, flagNotUsed)
		}
	}
}

// newNodeAddCommand creates the node add command.
func newNodeAddCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <node-id> <address>",
		Short: "Add node to cluster",
		Long: `Add a node to every shard of the cluster.

The node ID is the node's number, and the address is its Raft address in the
form host:port. The server adds the node to one shard at a time. If it refuses
a shard, the command stops and names the shards it has added the node to; run
it again to go on with the others.

Examples:
  # Add node 4
  quicbaas node add 4 10.0.0.4:63001`,
		Args: cobra.ExactArgs(2),
		RunE: runNodeAdd,
	}

	cmd.Flags().Duration(flagHealthCheckInterval, 30*time.Second, "Health check interval ("+flagNotUsed+")")
	cmd.Flags().Duration(flagHealthCheckTimeout, 5*time.Second, "Health check timeout ("+flagNotUsed+")")
	cmd.Flags().StringVar(&nodeOutputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// runNodeAdd executes the node add command.
func runNodeAdd(cmd *cobra.Command, args []string) error {
	warnFlagsNotUsed(cmd, flagHealthCheckInterval, flagHealthCheckTimeout)

	nodeID, err := parseNodeID(args[0])
	if err != nil {
		return err
	}
	address := args[1]

	return changeNodeMembership(nodeMembershipChange{
		op:     "add",
		done:   "added to",
		nodeID: nodeID,
		result: nodeChangeResult{NodeID: strconv.FormatUint(nodeID, 10), Address: address},
		shards: func(status *cluster.ClusterStatus) ([]uint64, error) {
			shards := shardsOfNode(status, nodeID, false)
			if len(shards) == 0 {
				return nil, NewNodeAlreadyExistsError("node add", args[0])
			}
			return shards, nil
		},
		call: func(ctx context.Context, client cluster.Client, shardID uint64) error {
			return client.AddNode(ctx, &cluster.AddNodeRequest{ShardID: shardID, NodeID: nodeID, Address: address})
		},
	})
}

// newNodeRemoveCommand creates the node remove command.
func newNodeRemoveCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <node-id>",
		Short: "Remove node from cluster",
		Long: `Remove a node from every shard of the cluster it is a member of.

The node ID is the node's number, as "quicbaas node list" shows it. The server
removes the node from one shard at a time. If it refuses a shard, the command
stops and names the shards it has removed the node from; run it again to go on
with the others.

Examples:
  # Remove node 3
  quicbaas node remove 3`,
		Args: cobra.ExactArgs(1),
		RunE: runNodeRemove,
	}

	cmd.Flags().Duration(flagEvacuationTimeout, 30*time.Minute, "Evacuation timeout ("+flagNotUsed+")")
	cmd.Flags().Bool(flagVerifyData, true, "Verify data after evacuation ("+flagNotUsed+")")
	cmd.Flags().StringVar(&nodeOutputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// runNodeRemove executes the node remove command.
func runNodeRemove(cmd *cobra.Command, args []string) error {
	warnFlagsNotUsed(cmd, flagEvacuationTimeout, flagVerifyData)

	nodeID, err := parseNodeID(args[0])
	if err != nil {
		return err
	}

	return changeNodeMembership(nodeMembershipChange{
		op:     "remove",
		done:   "removed from",
		nodeID: nodeID,
		result: nodeChangeResult{NodeID: strconv.FormatUint(nodeID, 10)},
		shards: func(status *cluster.ClusterStatus) ([]uint64, error) {
			shards := shardsOfNode(status, nodeID, true)
			if len(shards) == 0 {
				return nil, api.NewNotFoundError("node", args[0])
			}
			return shards, nil
		},
		call: func(ctx context.Context, client cluster.Client, shardID uint64) error {
			return client.RemoveNode(ctx, &cluster.RemoveNodeRequest{ShardID: shardID, NodeID: strconv.FormatUint(nodeID, 10)})
		},
	})
}

// newNodeReplaceCommand creates the node replace command.
func newNodeReplaceCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replace <old-id> <new-id> <address>",
		Short: "Replace node",
		Long: `Replace a failed or degraded node with a new node.

This command performs a coordinated node replacement:
  1. Adds the new node to the cluster
  2. Waits for the new node to become healthy
  3. Evacuates data from the old node (if accessible)
  4. Removes the old node from the cluster

This is the recommended way to handle node failures as it ensures
continuous availability and data safety.

Examples:
  # Replace a failed node
  quicbaas node replace node-2 node-5 10.0.0.5:50051

  # Replace node with custom settings
  quicbaas node replace node-2 node-5 10.0.0.5:50051 \
    --verify-data \
    --evacuation-timeout 45m

  # Replace node with auto-replacement enabled
  quicbaas node replace node-2 node-5 10.0.0.5:50051 \
    --auto-replace`,
		Args: cobra.ExactArgs(3),
		RunE: runNodeReplace,
	}

	cmd.Flags().DurationVar(&nodeEvacuationTimeout, "evacuation-timeout", 30*time.Minute, "Evacuation timeout")
	cmd.Flags().BoolVar(&nodeVerifyData, "verify-data", true, "Verify data after evacuation")
	cmd.Flags().BoolVar(&nodeAutoReplace, "auto-replace", false, "Enable automatic replacement on future failures")
	cmd.Flags().StringVar(&nodeOutputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// runNodeReplace executes the node replace command.
func runNodeReplace(cmd *cobra.Command, args []string) error {
	oldNodeID := args[0]
	newNodeID := args[1]
	newAddress := args[2]

	ctx := context.Background()

	// Get or create node manager
	nodeMgr, err := getNodeManager()
	if err != nil {
		return err
	}

	fmt.Printf("Replacing node '%s' with '%s' at address '%s'...\n", oldNodeID, newNodeID, newAddress)
	fmt.Println()

	// Replace the node
	report, err := nodeMgr.ReplaceNode(ctx, oldNodeID, newNodeID, newAddress)
	if err != nil {
		return api.NewOperationFailedError("replace node", err)
	}

	return displayNodeReplacementReport(report)
}

// newNodeListCommand creates the node list command.
func newNodeListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all cluster nodes",
		Long: `List the members of the cluster as the server reports them: the node ID, the
address and the status of each.

Examples:
  # List all nodes
  quicbaas node list

  # List nodes with JSON output
  quicbaas node list --output json`,
		Args: cobra.NoArgs,
		RunE: runNodeList,
	}

	cmd.Flags().StringVar(&nodeOutputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// nodeListEntry is one member in the output of node list.
type nodeListEntry struct {
	NodeID  string `json:"node_id"`
	Address string `json:"address"`
	Status  string `json:"status"`
}

// runNodeList executes the node list command.
func runNodeList(_ *cobra.Command, _ []string) error {
	if err := checkNodeOutputFormat("node list"); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	client, err := sdkClientFactory()
	if err != nil {
		return api.NewOperationFailedError("create client", err)
	}
	defer func() { _ = closeSDKClient() }()

	resp, err := client.Cluster().Nodes(ctx)
	if err != nil {
		return api.NewOperationFailedError("list nodes", err)
	}

	nodes := make([]nodeListEntry, 0, len(resp.Nodes))
	for _, node := range resp.Nodes {
		nodes = append(nodes, nodeListEntry{NodeID: node.ID, Address: node.Address, Status: node.State.String()})
	}

	if nodeOutputFormat == "json" {
		return printNodeJSON(nodes)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "NODE ID\tADDRESS\tSTATUS")
	fmt.Fprintln(w, "-------\t-------\t------")
	for _, node := range nodes {
		fmt.Fprintf(w, "%s\t%s\t%s\n", node.NodeID, node.Address, node.Status)
	}
	return w.Flush()
}

// nodeChangeResult is what the server confirmed of a node add or remove.
type nodeChangeResult struct {
	NodeID  string   `json:"node_id"`
	Address string   `json:"address,omitempty"`
	Shards  []uint64 `json:"shards"`
}

// nodeMembershipChange is one node add or remove.
type nodeMembershipChange struct {
	op     string // "add" or "remove"
	done   string // the words between the node and the shards, once confirmed
	nodeID uint64
	result nodeChangeResult

	// shards picks the shards to change from the server's status.
	shards func(status *cluster.ClusterStatus) ([]uint64, error)
	// call asks the server to change one shard.
	call func(ctx context.Context, client cluster.Client, shardID uint64) error
}

// changeNodeMembership reads the shards from the server and changes them one
// after the other, because the server changes the members of one shard per
// call. It stops at the first refusal, and its error names the shards the
// server had confirmed by then.
func changeNodeMembership(change nodeMembershipChange) error {
	if err := checkNodeOutputFormat("node " + change.op); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	client, err := sdkClientFactory()
	if err != nil {
		return api.NewOperationFailedError("create client", err)
	}
	defer func() { _ = closeSDKClient() }()

	clusterClient := client.Cluster()
	status, err := clusterClient.Status(ctx)
	if err != nil {
		return api.NewOperationFailedError("get cluster status", err)
	}
	if status == nil || len(status.Shards) == 0 {
		return errors.New(errors.ErrNotFound, "node "+change.op, "the server reports no shard")
	}
	shards, err := change.shards(status)
	if err != nil {
		return err
	}

	result := change.result
	for _, shardID := range shards {
		if err := change.call(ctx, clusterClient, shardID); err != nil {
			operation := fmt.Sprintf("%s node %d, shard %d", change.op, change.nodeID, shardID)
			if len(result.Shards) > 0 {
				operation += fmt.Sprintf(" (already %s %s)", change.done, shardNames(result.Shards))
			}
			return api.NewOperationFailedError(operation, err)
		}
		result.Shards = append(result.Shards, shardID)
	}

	if nodeOutputFormat == "json" {
		return printNodeJSON(result)
	}
	fmt.Printf("Node %d %s %s\n", change.nodeID, change.done, shardNames(result.Shards))
	return nil
}

// Helper functions

// parseNodeID reads a node's number. No node has the number 0.
func parseNodeID(arg string) (uint64, error) {
	nodeID, err := strconv.ParseUint(arg, 10, 64)
	if err != nil {
		return 0, api.NewInvalidFormatError("node ID", err)
	}
	if nodeID == 0 {
		return 0, api.NewInvalidInputError("node ID must be greater than 0")
	}
	return nodeID, nil
}

// checkNodeOutputFormat refuses an unknown --output before the server is asked
// for anything.
func checkNodeOutputFormat(op string) error {
	switch nodeOutputFormat {
	case "json", "table":
		return nil
	default:
		return NewUnsupportedOutputFormatError(op, nodeOutputFormat)
	}
}

// shardsOfNode returns, in ascending order, the shards of status that have the
// node as a replica (member true) or that lack it (member false).
func shardsOfNode(status *cluster.ClusterStatus, nodeID uint64, member bool) []uint64 {
	var shards []uint64
	for _, shard := range status.Shards {
		if slices.Contains(shard.Replicas, nodeID) == member {
			shards = append(shards, shard.ShardID)
		}
	}
	slices.Sort(shards)
	return shards
}

// shardNames names shards for a person: "shard 1", "shards 1, 2".
func shardNames(shards []uint64) string {
	names := make([]string, len(shards))
	for i, shardID := range shards {
		names[i] = strconv.FormatUint(shardID, 10)
	}
	if len(names) == 1 {
		return "shard " + names[0]
	}
	return "shards " + strings.Join(names, ", ")
}

// printNodeJSON writes v to standard output as indented JSON.
func printNodeJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return api.NewMarshalError(err)
	}
	fmt.Println(string(data))
	return nil
}

// getNodeManager gets or creates the node table of node replace.
func getNodeManager() (*NodeReplacementManager, error) {
	if currentNodeManager != nil {
		return currentNodeManager, nil
	}

	// Get default configuration values
	defaults := DefaultNodeReplacementConfig()

	// Apply defaults for unset values (zero values)
	healthCheckInterval := nodeHealthCheckInterval
	if healthCheckInterval <= 0 {
		healthCheckInterval = defaults.HealthCheckInterval
	}

	healthCheckTimeout := nodeHealthCheckTimeout
	if healthCheckTimeout <= 0 {
		healthCheckTimeout = defaults.HealthCheckTimeout
	}

	evacuationTimeout := nodeEvacuationTimeout
	if evacuationTimeout <= 0 {
		evacuationTimeout = defaults.EvacuationTimeout
	}

	gracePeriod := nodeGracePeriod
	if gracePeriod <= 0 {
		gracePeriod = defaults.GracePeriod
	}

	maxConcurrentTransfers := nodeMaxTransfers
	if maxConcurrentTransfers <= 0 {
		maxConcurrentTransfers = defaults.MaxConcurrentTransfers
	}

	// Create node replacement configuration with defaults applied
	config := &NodeReplacementConfig{
		HealthCheckInterval:    healthCheckInterval,
		HealthCheckTimeout:     healthCheckTimeout,
		EvacuationTimeout:      evacuationTimeout,
		VerifyData:             nodeVerifyData,
		AutoReplace:            nodeAutoReplace,
		GracePeriod:            gracePeriod,
		MaxConcurrentTransfers: maxConcurrentTransfers,
	}

	// Create node manager
	nodeMgr, err := NewNodeReplacementManager(config, asInterfaceLogger(log))
	if err != nil {
		return nil, api.NewOperationFailedError("create node manager", err)
	}

	currentNodeManager = nodeMgr
	return nodeMgr, nil
}

// displayNodeReplacementReport displays node replacement report.
func displayNodeReplacementReport(report *NodeReplacementReport) error {
	switch nodeOutputFormat {
	case "json":
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return api.NewMarshalError(err)
		}
		fmt.Println(string(data))

	case "table":
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		defer w.Flush()

		if report.NewNodeID != "" {
			fmt.Fprintln(w, "\n=== Node Replacement Report ===")
			fmt.Fprintf(w, "Old Node:\t%s\n", report.OldNodeID)
			fmt.Fprintf(w, "New Node:\t%s\n", report.NewNodeID)
		} else {
			fmt.Fprintln(w, "\n=== Node Removal Report ===")
			fmt.Fprintf(w, "Node ID:\t%s\n", report.OldNodeID)
		}

		fmt.Fprintf(w, "Start Time:\t%s\n", report.StartTime.Format(time.RFC3339))
		fmt.Fprintf(w, "End Time:\t%s\n", report.EndTime.Format(time.RFC3339))
		fmt.Fprintf(w, "Duration:\t%s\n", report.Duration.Round(time.Second))
		fmt.Fprintln(w)

		fmt.Fprintf(w, "Keys Evacuated:\t%d\n", report.KeysEvacuated)
		fmt.Fprintf(w, "Bytes Evacuated:\t%s\n", formatBytes(uint64(report.BytesEvacuated)))
		fmt.Fprintf(w, "Evacuation Time:\t%s\n", report.EvacuationTime.Round(time.Second))

		if report.VerificationTime > 0 {
			fmt.Fprintf(w, "Verification Time:\t%s\n", report.VerificationTime.Round(time.Second))
		}

		fmt.Fprintf(w, "Success:\t%v\n", report.Success)

		if len(report.Errors) > 0 {
			fmt.Fprintf(w, "\nErrors:\t%d\n", len(report.Errors))
			for i, err := range report.Errors {
				if i < 5 { // Show first 5 errors
					fmt.Fprintf(w, "  %d.\t%v\n", i+1, err)
				}
			}
			if len(report.Errors) > 5 {
				fmt.Fprintf(w, "  ...\t(%d more errors)\n", len(report.Errors)-5)
			}
		}

		fmt.Fprintln(w)

		if report.Success {
			if report.NewNodeID != "" {
				fmt.Fprintln(w, "Node replacement completed successfully!")
			} else {
				fmt.Fprintln(w, "Node removal completed successfully!")
			}
		} else {
			fmt.Fprintln(w, "Operation completed with errors")
		}

		fmt.Fprintln(w)

	default:
		return NewUnsupportedOutputFormatError("displayNodeReplacementReport", nodeOutputFormat)
	}

	return nil
}
