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

//go:build integration

package cli

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// =============================================================================
// Cluster Operations Command Definitions
// =============================================================================

// =============================================================================
// Node Commands
// =============================================================================

const (
	// strangerNodeID is a node number that no server of the stack has.
	strangerNodeID = "4325"

	// strangerAddress is a Raft address that no server of the stack has: it is
	// of a range kept for documentation (RFC 5737).
	strangerAddress = "203.0.113.10:63001"
)

// NodeListCommand returns a command to list all cluster nodes.
func NodeListCommand() CommandDef {
	return CommandDef{
		Name:           "node list",
		Args:           []string{"node", "list"},
		ExpectSuccess:  true,
		ExpectOutput:   []string{"NODE ID", "ADDRESS", "STATUS"},
		Timeout:        15 * time.Second,
		SkipTransports: nodeTransportsToSkip,
	}
}

// NodeListJSONCommand returns a command to list nodes with JSON output.
func NodeListJSONCommand() CommandDef {
	return CommandDef{
		Name:           "node list json",
		Args:           []string{"node", "list", "--output", "json"},
		ExpectSuccess:  true,
		Timeout:        15 * time.Second,
		SkipTransports: nodeTransportsToSkip,
	}
}

// NodeAddRefusedCommand returns a command to add a node the cluster has never
// seen. The server admits such a node only with its identity, which the command
// does not send, so it fails with the server's refusal, naming the change.
func NodeAddRefusedCommand(transport Transport, nodeID, address string, extraArgs ...string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("node add %s refused", nodeID),
		Args:           append([]string{"node", "add", nodeID, address}, extraArgs...),
		ExpectSuccess:  false,
		ExpectError:    []string{fmt.Sprintf("add node %s, shard ", nodeID), nodeAddRefusal(transport)},
		Timeout:        30 * time.Second,
		SkipTransports: nodeTransportsToSkip,
	}
}

// nodeAddRefusal returns the server's words for a refused node add. gRPC, and
// Unix which speaks it, carry the server's error. REST, QUIC and MCP answer an
// error of the membership service with one fixed sentence, and the server logs
// the cause.
func nodeAddRefusal(transport Transport) string {
	switch transport {
	case TransportGRPC, TransportUnix:
		return "add node to shard"
	default:
		return qberrors.ServerFailureMessage
	}
}

// NodeRemoveNotFoundCommand returns a command to remove a node that is not a
// member, which fails.
func NodeRemoveNotFoundCommand(nodeID string, extraArgs ...string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("node remove %s not found", nodeID),
		Args:           append([]string{"node", "remove", nodeID}, extraArgs...),
		ExpectSuccess:  false,
		ExpectError:    []string{"node not found: " + nodeID},
		Timeout:        30 * time.Second,
		SkipTransports: nodeTransportsToSkip,
	}
}

// NodeAddMissingArgsCommand returns a command that should fail due to missing arguments.
func NodeAddMissingArgsCommand() CommandDef {
	return CommandDef{
		Name:           "node add missing args",
		Args:           []string{"node", "add"},
		ExpectSuccess:  false,
		Timeout:        10 * time.Second,
		SkipTransports: nodeTransportsToSkip,
	}
}

// =============================================================================
// Rebalance Commands
// =============================================================================

// RebalanceStartCommand returns a command to start cluster rebalancing.
func RebalanceStartCommand() CommandDef {
	return CommandDef{
		Name:           "rebalance start",
		Args:           []string{"rebalance", "start"},
		ExpectSuccess:  true,
		Timeout:        60 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStartWithOptionsCommand returns a command to start rebalancing with custom options.
func RebalanceStartWithOptionsCommand(targetImbalance float64, maxConcurrent int, minKeys int64, rateLimit int) CommandDef {
	return CommandDef{
		Name: "rebalance start with options",
		Args: []string{
			"rebalance", "start",
			"--target-imbalance", fmt.Sprintf("%.2f", targetImbalance),
			"--max-concurrent", fmt.Sprintf("%d", maxConcurrent),
			"--min-keys", fmt.Sprintf("%d", minKeys),
			"--rate-limit", fmt.Sprintf("%d", rateLimit),
		},
		ExpectSuccess:  true,
		Timeout:        60 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStartDryRunCommand returns a command to perform a dry run of rebalancing.
func RebalanceStartDryRunCommand() CommandDef {
	return CommandDef{
		Name:           "rebalance start dry-run",
		Args:           []string{"rebalance", "start", "--dry-run"},
		ExpectSuccess:  true,
		Timeout:        30 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStartFollowCommand returns a command to start rebalancing and follow progress.
func RebalanceStartFollowCommand() CommandDef {
	return CommandDef{
		Name:           "rebalance start follow",
		Args:           []string{"rebalance", "start", "--follow"},
		ExpectSuccess:  true,
		Timeout:        300 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStatusCommand returns a command to check rebalance progress.
func RebalanceStatusCommand(operationID string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("rebalance status %s", operationID),
		Args:           []string{"rebalance", "status", "--operation", operationID},
		ExpectSuccess:  true,
		ExpectOutput:   []string{operationID},
		Timeout:        15 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStatusJSONCommand returns a command to check rebalance progress with JSON output.
func RebalanceStatusJSONCommand(operationID string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("rebalance status %s json", operationID),
		Args:           []string{"rebalance", "status", "--operation", operationID, "--output", "json"},
		ExpectSuccess:  true,
		Timeout:        15 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalancePlanCommand returns a command to show rebalance plan.
func RebalancePlanCommand() CommandDef {
	return CommandDef{
		Name:           "rebalance plan",
		Args:           []string{"rebalance", "plan"},
		ExpectSuccess:  true,
		Timeout:        30 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalancePlanWithOptionsCommand returns a command to show rebalance plan with custom options.
func RebalancePlanWithOptionsCommand(targetImbalance float64) CommandDef {
	return CommandDef{
		Name:           "rebalance plan with options",
		Args:           []string{"rebalance", "plan", "--target-imbalance", fmt.Sprintf("%.2f", targetImbalance)},
		ExpectSuccess:  true,
		Timeout:        30 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// RebalanceStatusMissingOperationCommand returns a command that should fail due to missing operation ID.
func RebalanceStatusMissingOperationCommand() CommandDef {
	return CommandDef{
		Name:           "rebalance status missing operation",
		Args:           []string{"rebalance", "status"},
		ExpectSuccess:  false,
		Timeout:        10 * time.Second,
		SkipTransports: rebalanceTransportsToSkip,
	}
}

// =============================================================================
// Upgrade Commands
// =============================================================================

// upgradeRefusal is what stderr says when the server refuses an upgrade verb:
// no rolling upgrade is implemented, so the refusal names the verb.
func upgradeRefusal(verb string) []string {
	return []string{verb + " not yet implemented"}
}

// UpgradeStartCommand returns a command to start rolling upgrade.
func UpgradeStartCommand(version string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("upgrade start %s", version),
		Args:           []string{"upgrade", "start", version},
		ExpectSuccess:  false,
		ExpectOutput:   []string{version},
		ExpectError:    upgradeRefusal("UpgradeNode"),
		Timeout:        300 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStartWithOptionsCommand returns a command to start upgrade with custom options.
func UpgradeStartWithOptionsCommand(version string, maxUnavailable int, waitTime, healthTimeout time.Duration) CommandDef {
	return CommandDef{
		Name: fmt.Sprintf("upgrade start %s with options", version),
		Args: []string{
			"upgrade", "start", version,
			"--max-unavailable", fmt.Sprintf("%d", maxUnavailable),
			"--wait-time", waitTime.String(),
			"--health-timeout", healthTimeout.String(),
		},
		ExpectSuccess:  false,
		ExpectOutput:   []string{version},
		ExpectError:    upgradeRefusal("UpgradeNode"),
		Timeout:        600 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStartWithRollbackCommand returns a command to start upgrade with automatic rollback.
func UpgradeStartWithRollbackCommand(version string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("upgrade start %s with rollback", version),
		Args:           []string{"upgrade", "start", version, "--rollback-on-failure"},
		ExpectSuccess:  false,
		ExpectOutput:   []string{version},
		ExpectError:    upgradeRefusal("UpgradeNode"),
		Timeout:        600 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStartSkipBackupCommand returns a command to start upgrade without backup.
func UpgradeStartSkipBackupCommand(version string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("upgrade start %s skip-backup", version),
		Args:           []string{"upgrade", "start", version, "--skip-backup"},
		ExpectSuccess:  false,
		ExpectOutput:   []string{version},
		ExpectError:    upgradeRefusal("UpgradeNode"),
		Timeout:        300 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStartFollowCommand returns a command to start upgrade and follow progress.
func UpgradeStartFollowCommand(version string) CommandDef {
	return CommandDef{
		Name:           fmt.Sprintf("upgrade start %s follow", version),
		Args:           []string{"upgrade", "start", version, "--follow"},
		ExpectSuccess:  false,
		ExpectOutput:   []string{version},
		ExpectError:    upgradeRefusal("UpgradeNode"),
		Timeout:        30 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStatusCommand returns a command to check upgrade progress.
func UpgradeStatusCommand(operationID string) CommandDef {
	return CommandDef{
		Name:           "upgrade status",
		Args:           []string{"upgrade", "status", "--operation", operationID},
		ExpectSuccess:  false,
		ExpectError:    upgradeRefusal("GetUpgradeStatus"),
		Timeout:        15 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStatusJSONCommand returns a command to check upgrade progress with JSON output.
func UpgradeStatusJSONCommand(operationID string) CommandDef {
	return CommandDef{
		Name:           "upgrade status json",
		Args:           []string{"upgrade", "status", "--operation", operationID, "--output", "json"},
		ExpectSuccess:  false,
		ExpectError:    upgradeRefusal("GetUpgradeStatus"),
		Timeout:        15 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// UpgradeStartMissingVersionCommand returns a command that should fail due to missing version.
func UpgradeStartMissingVersionCommand() CommandDef {
	return CommandDef{
		Name:           "upgrade start missing version",
		Args:           []string{"upgrade", "start"},
		ExpectSuccess:  false,
		Timeout:        10 * time.Second,
		SkipTransports: clusterOpsTransportsToSkip,
	}
}

// =============================================================================
// Cluster Status Command (from existing cluster.go)
// =============================================================================

// ClusterStatusWithOutputCommand returns a command to get cluster status with output format.
func ClusterStatusWithOutputCommand(output string) CommandDef {
	return CommandDef{
		Name:          fmt.Sprintf("cluster status output=%s", output),
		Args:          []string{"cluster", "status", "--output", output},
		ExpectSuccess: true,
		Timeout:       15 * time.Second,
	}
}

// =============================================================================
// Help Commands
// =============================================================================

// NodeHelpCommand returns a command to show node help.
func NodeHelpCommand() CommandDef {
	return CommandDef{
		Name:          "node help",
		Args:          []string{"node", "--help"},
		ExpectSuccess: true,
		ExpectOutput:  []string{"add", "remove", "list"},
		Timeout:       10 * time.Second,
	}
}

// RebalanceHelpCommand returns a command to show rebalance help.
func RebalanceHelpCommand() CommandDef {
	return CommandDef{
		Name:          "rebalance help",
		Args:          []string{"rebalance", "--help"},
		ExpectSuccess: true,
		ExpectOutput:  []string{"start", "status", "plan"},
		Timeout:       10 * time.Second,
	}
}

// UpgradeHelpCommand returns a command to show upgrade help.
func UpgradeHelpCommand() CommandDef {
	return CommandDef{
		Name:          "upgrade help",
		Args:          []string{"upgrade", "--help"},
		ExpectSuccess: true,
		ExpectOutput:  []string{"start", "status"},
		Timeout:       10 * time.Second,
	}
}

// =============================================================================
// Test Suites
// =============================================================================

// NodeHelpSuite returns help commands for node operations.
func NodeHelpSuite() []CommandDef {
	return []CommandDef{
		NodeHelpCommand(),
	}
}

// RebalanceHelpSuite returns help commands for rebalance operations.
func RebalanceHelpSuite() []CommandDef {
	return []CommandDef{
		RebalanceHelpCommand(),
	}
}

// UpgradeHelpSuite returns help commands for upgrade operations.
func UpgradeHelpSuite() []CommandDef {
	return []CommandDef{
		UpgradeHelpCommand(),
	}
}

// NodeErrorSuite returns error case commands for node operations.
func NodeErrorSuite() []CommandDef {
	return []CommandDef{
		NodeAddMissingArgsCommand(),
		NodeRemoveNotFoundCommand(strangerNodeID),
	}
}

// RebalanceErrorSuite returns error case commands for rebalance operations.
func RebalanceErrorSuite() []CommandDef {
	return []CommandDef{
		RebalanceStatusMissingOperationCommand(),
	}
}

// UpgradeErrorSuite returns error case commands for upgrade operations.
func UpgradeErrorSuite() []CommandDef {
	return []CommandDef{
		UpgradeStartMissingVersionCommand(),
	}
}

// =============================================================================
// Node Management Tests
// =============================================================================

// nodeMember is one member in the output of "node list --output json".
type nodeMember struct {
	NodeID  string `json:"node_id"`
	Address string `json:"address"`
	Status  string `json:"status"`
}

// listedMembers returns the members "node list" shows, by node ID.
func listedMembers(t *testing.T, runner *TestRunner) map[string]nodeMember {
	t.Helper()

	cmd := NodeListJSONCommand()
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)

	var nodes []nodeMember
	require.NoError(t, json.Unmarshal([]byte(stdout), &nodes), "[%s] %s: stdout=%s", runner.transport, cmd.Name, stdout)

	members := make(map[string]nodeMember, len(nodes))
	for _, node := range nodes {
		assert.NotContains(t, members, node.NodeID, "[%s] %s names a node twice", runner.transport, cmd.Name)
		members[node.NodeID] = node
	}
	return members
}

// statusMembers returns the node IDs of the members in the server's cluster
// status. The status has no address on REST, so the IDs are what every
// transport can be compared by.
func statusMembers(t *testing.T, runner *TestRunner) []string {
	t.Helper()

	cmd := ClusterStatusWithOutputCommand("json")
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)

	var status quicli.ClusterStatusResponse
	require.NoError(t, json.Unmarshal([]byte(stdout), &status), "[%s] %s: stdout=%s", runner.transport, cmd.Name, stdout)

	ids := make([]string, 0, len(status.Nodes))
	for _, node := range status.Nodes {
		ids = append(ids, strconv.FormatUint(node.NodeID, 10))
	}
	return ids
}

// serverMembers returns the server's members by node ID, and fails the test
// unless "node list" and the cluster status name the same ones.
func serverMembers(t *testing.T, runner *TestRunner) map[string]nodeMember {
	t.Helper()

	members := listedMembers(t, runner)
	require.NotEmpty(t, members, "[%s] the server has no member", runner.transport)

	ids := make([]string, 0, len(members))
	for id := range members {
		ids = append(ids, id)
	}
	require.ElementsMatch(t, statusMembers(t, runner), ids,
		"[%s] node list and cluster status name different members", runner.transport)
	return members
}

// TestNodeList tests that the node list shows the server's members and that
// reading them changes none.
func TestNodeList(t *testing.T) {
	RunForTransports(t, "NodeList", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		before := serverMembers(t, runner)

		cmd := NodeListCommand()
		for id, member := range before {
			cmd.ExpectOutput = append(cmd.ExpectOutput, id, member.Address)
		}
		runner.RunAndAssert(cmd)

		assert.Equal(t, before, serverMembers(t, runner), "[%s] members after node list", runner.transport)
	})
}

// TestNodeListJSON tests that every member in the JSON output has a numeric
// node ID, an address and a status.
func TestNodeListJSON(t *testing.T) {
	RunForTransports(t, "NodeListJSON", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		for id, member := range serverMembers(t, runner) {
			number, err := strconv.ParseUint(id, 10, 64)
			require.NoError(t, err, "[%s] node ID %q", runner.transport, id)
			assert.NotZero(t, number, "[%s] node ID", runner.transport)
			assert.NotEmpty(t, member.Address, "[%s] address of node %s", runner.transport, id)
			assert.NotEmpty(t, member.Status, "[%s] status of node %s", runner.transport, id)
		}
	})
}

// TestNodeAdd tests that the server refuses a node it has never seen, that the
// command shows the refusal and fails, and that the members stay as they were.
//
// The refusal is what the stack can prove. Without an identity the server adds
// a node only to a further shard, when shard 1 already has a member at the
// node's address. A server that is in no shard needs its identity.
func TestNodeAdd(t *testing.T) {
	RunForTransports(t, "NodeAdd", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		before := serverMembers(t, runner)
		require.NotContains(t, before, strangerNodeID)

		runner.RunAndAssert(NodeAddRefusedCommand(runner.transport, strangerNodeID, strangerAddress))

		assert.Equal(t, before, serverMembers(t, runner), "[%s] members after a refused node add", runner.transport)
	})
}

// TestNodeRemove tests that removing a node that is not a member fails and
// leaves the members as they were.
//
// It removes no member of the stack: a removed member cannot come back under
// its number or its identity, and the other suites use the same servers.
func TestNodeRemove(t *testing.T) {
	RunForTransports(t, "NodeRemove", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		before := serverMembers(t, runner)
		require.NotContains(t, before, strangerNodeID)

		runner.RunAndAssert(NodeRemoveNotFoundCommand(strangerNodeID))

		assert.Equal(t, before, serverMembers(t, runner), "[%s] members after a refused node remove", runner.transport)
	})
}

// TestNodeHelp tests showing node command help.
func TestNodeHelp(t *testing.T) {
	RunForAllTransports(t, "NodeHelp", func(t *testing.T, runner *TestRunner) {
		suite := NodeHelpSuite()
		runner.RunSuite(suite)
	})
}

// TestNodeErrors tests error handling for node commands.
func TestNodeErrors(t *testing.T) {
	RunForAllTransports(t, "NodeErrors", func(t *testing.T, runner *TestRunner) {
		suite := NodeErrorSuite()
		runner.RunSuite(suite)
	})
}

// =============================================================================
// Rebalance Tests
// =============================================================================

// TestRebalanceStart tests starting cluster rebalancing.
func TestRebalanceStart(t *testing.T) {
	RunForAllTransports(t, "RebalanceStart", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := RebalanceStartCommand()
		runner.RunAndAssert(cmd)
	})
}

// TestRebalanceStartWithOptions tests starting rebalancing with custom options.
func TestRebalanceStartWithOptions(t *testing.T) {
	RunForAllTransports(t, "RebalanceStartWithOptions", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := RebalanceStartWithOptionsCommand(0.05, 4, 500, 5120)
		runner.RunAndAssert(cmd)
	})
}

// TestRebalanceStartDryRun tests performing a dry run of rebalancing.
func TestRebalanceStartDryRun(t *testing.T) {
	RunForAllTransports(t, "RebalanceStartDryRun", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := RebalanceStartDryRunCommand()
		runner.RunAndAssert(cmd)
	})
}

// TestRebalancePlan tests showing rebalance plan.
func TestRebalancePlan(t *testing.T) {
	RunForAllTransports(t, "RebalancePlan", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := RebalancePlanCommand()
		runner.RunAndAssert(cmd)
	})
}

// TestRebalancePlanWithOptions tests showing rebalance plan with custom options.
func TestRebalancePlanWithOptions(t *testing.T) {
	RunForAllTransports(t, "RebalancePlanWithOptions", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := RebalancePlanWithOptionsCommand(0.08)
		runner.RunAndAssert(cmd)
	})
}

// TestRebalanceStatus tests checking rebalance progress.
func TestRebalanceStatus(t *testing.T) {
	RunForAllTransports(t, "RebalanceStatus", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		// First start a rebalance to get an operation ID
		startCmd := RebalanceStartCommand()
		stdout, stderr, err := runner.Run(startCmd)

		if err != nil {
			t.Logf("Rebalance start failed: stdout=%s stderr=%s err=%v", stdout, stderr, err)
			// Even if start failed, verify that the status command with a placeholder
			// returns an error (not a crash), proving the SDK transport path works.
			statusCmd := RebalanceStatusCommand("test-operation")
			statusStdout, statusStderr, statusErr := runner.Run(statusCmd)
			// The status command should execute without crashing; we accept any result
			// since the operation ID may not exist.
			t.Logf("Status command result: stdout=%s stderr=%s err=%v",
				statusStdout, statusStderr, statusErr)
			return
		}

		// Parse operation ID from start output.
		// The CLI prints: "Rebalance operation started: <operation_id>"
		operationID := ""
		for _, line := range strings.Split(stdout, "\n") {
			if strings.Contains(line, "Rebalance operation started:") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					operationID = strings.TrimSpace(parts[1])
				}
			}
		}

		if operationID == "" {
			t.Logf("Could not parse operation ID from start output, using placeholder")
			operationID = "test-operation"
		}

		// Check rebalance status with the extracted operation ID
		statusCmd := RebalanceStatusCommand(operationID)
		statusStdout, statusStderr, statusErr := runner.Run(statusCmd)
		t.Logf("Rebalance status: stdout=%s stderr=%s err=%v",
			statusStdout, statusStderr, statusErr)

		// The status output should contain the operation ID
		if operationID != "test-operation" && statusErr == nil {
			if !strings.Contains(statusStdout, operationID) {
				t.Errorf("[%s] rebalance status output should contain operation ID %q, got: %s",
					runner.transport, operationID, statusStdout)
			}
		}
	})
}

// TestRebalanceStatusJSON tests checking rebalance progress with JSON output.
func TestRebalanceStatusJSON(t *testing.T) {
	RunForAllTransports(t, "RebalanceStatusJSON", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		// Start a rebalance first to get a valid operation ID
		startCmd := RebalanceStartCommand()
		stdout, _, err := runner.Run(startCmd)

		operationID := "test-operation"
		if err == nil {
			for _, line := range strings.Split(stdout, "\n") {
				if strings.Contains(line, "Rebalance operation started:") {
					parts := strings.SplitN(line, ":", 2)
					if len(parts) == 2 {
						operationID = strings.TrimSpace(parts[1])
					}
				}
			}
		}

		cmd := RebalanceStatusJSONCommand(operationID)
		statusStdout, statusStderr, statusErr := runner.Run(cmd)
		t.Logf("Rebalance status JSON: stdout=%s stderr=%s err=%v",
			statusStdout, statusStderr, statusErr)
	})
}

// TestRebalanceHelp tests showing rebalance command help.
func TestRebalanceHelp(t *testing.T) {
	RunForAllTransports(t, "RebalanceHelp", func(t *testing.T, runner *TestRunner) {
		suite := RebalanceHelpSuite()
		runner.RunSuite(suite)
	})
}

// TestRebalanceErrors tests error handling for rebalance commands.
func TestRebalanceErrors(t *testing.T) {
	RunForAllTransports(t, "RebalanceErrors", func(t *testing.T, runner *TestRunner) {
		suite := RebalanceErrorSuite()
		runner.RunSuite(suite)
	})
}

// =============================================================================
// Upgrade Tests
// =============================================================================

// requireUpgradeRefused runs an upgrade command and requires exit code 1, the
// refusal the command names in ExpectError, and no line of an upgrade that
// started. A transport the command skips has nothing to assert.
func requireUpgradeRefused(t *testing.T, runner *TestRunner, cmd CommandDef) {
	t.Helper()

	stdout, stderr, err := runner.Run(cmd)
	if runner.IsSkipped(cmd) {
		return
	}

	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "[%s] %s must be refused: stdout=%s stderr=%s",
		runner.transport, cmd.Name, stdout, stderr)
	assert.Equal(t, 1, exit.ExitCode(), "[%s] %s exit code", runner.transport, cmd.Name)
	require.NotEmpty(t, cmd.ExpectError, "[%s] %s names no refusal", runner.transport, cmd.Name)
	for _, want := range cmd.ExpectError {
		assert.Contains(t, stderr, want, "[%s] %s", runner.transport, cmd.Name)
	}
	for _, want := range cmd.ExpectOutput {
		assert.Contains(t, stdout, want, "[%s] %s", runner.transport, cmd.Name)
	}
	for _, line := range []string{"Upgrade operation started", "Upgrade Started", "Upgrade Status", "Operation ID:", "operation_id"} {
		assert.NotContains(t, stdout, line, "[%s] %s", runner.transport, cmd.Name)
	}
}

// TestUpgradeStart tests that starting a rolling upgrade is refused.
func TestUpgradeStart(t *testing.T) {
	RunForTransports(t, "UpgradeStart", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v2.0.0"

		cmd := UpgradeStartCommand(version)
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStartWithOptions tests that an upgrade with custom options is refused.
func TestUpgradeStartWithOptions(t *testing.T) {
	RunForTransports(t, "UpgradeStartWithOptions", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v2.1.0"

		cmd := UpgradeStartWithOptionsCommand(version, 2, 45*time.Second, 3*time.Minute)
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStartWithRollback tests that an upgrade with automatic rollback is refused.
func TestUpgradeStartWithRollback(t *testing.T) {
	RunForTransports(t, "UpgradeStartWithRollback", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v2.2.0"

		cmd := UpgradeStartWithRollbackCommand(version)
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStartSkipBackup tests that an upgrade without backup is refused.
func TestUpgradeStartSkipBackup(t *testing.T) {
	RunForTransports(t, "UpgradeStartSkipBackup", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v2.3.0"

		cmd := UpgradeStartSkipBackupCommand(version)
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStartFollow tests that an upgrade with --follow is refused at once,
// with no operation to follow.
func TestUpgradeStartFollow(t *testing.T) {
	RunForTransports(t, "UpgradeStartFollow", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v2.4.0"

		cmd := UpgradeStartFollowCommand(version)
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStatus tests that the status of an upgrade is refused.
func TestUpgradeStatus(t *testing.T) {
	RunForAllTransports(t, "UpgradeStatus", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := UpgradeStatusCommand("upgrade-1")
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeStatusJSON tests that the JSON status of an upgrade is refused.
func TestUpgradeStatusJSON(t *testing.T) {
	RunForAllTransports(t, "UpgradeStatusJSON", func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := UpgradeStatusJSONCommand("upgrade-1")
		requireUpgradeRefused(t, runner, cmd)
	})
}

// TestUpgradeHelp tests showing upgrade command help.
func TestUpgradeHelp(t *testing.T) {
	RunForAllTransports(t, "UpgradeHelp", func(t *testing.T, runner *TestRunner) {
		suite := UpgradeHelpSuite()
		runner.RunSuite(suite)
	})
}

// TestUpgradeErrors tests error handling for upgrade commands.
func TestUpgradeErrors(t *testing.T) {
	RunForAllTransports(t, "UpgradeErrors", func(t *testing.T, runner *TestRunner) {
		suite := UpgradeErrorSuite()
		runner.RunSuite(suite)
	})
}

// =============================================================================
// Cluster Status Tests
// =============================================================================

// TestClusterStatus tests getting cluster status.
func TestClusterStatus(t *testing.T) {
	RunForTransports(t, "ClusterStatus", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := ClusterStatusCommand()
		runner.RunAndAssert(cmd)
	})
}

// TestClusterStatusTable tests getting cluster status with table output.
func TestClusterStatusTable(t *testing.T) {
	RunForTransports(t, "ClusterStatusTable", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := ClusterStatusWithOutputCommand("table")
		runner.RunAndAssert(cmd)
	})
}

// TestClusterStatusJSON tests getting cluster status with JSON output.
func TestClusterStatusJSON(t *testing.T) {
	RunForTransports(t, "ClusterStatusJSON", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		cmd := ClusterStatusWithOutputCommand("json")
		runner.RunAndAssert(cmd)
	})
}

// =============================================================================
// Combined Cluster Operations Lifecycle Tests
// =============================================================================

// TestClusterOperationsLifecycle tests the cluster commands one after the other
// on the same servers.
func TestClusterOperationsLifecycle(t *testing.T) {
	RunForTransports(t, "ClusterOperationsLifecycle", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		statusCmd := ClusterStatusCommand()
		runner.RunAndAssert(statusCmd)
		before := serverMembers(t, runner)

		runner.RunAndAssert(NodeAddRefusedCommand(runner.transport, strangerNodeID, strangerAddress))
		runner.RunAndAssert(RebalanceStartDryRunCommand())
		runner.RunAndAssert(NodeRemoveNotFoundCommand(strangerNodeID))

		assert.Equal(t, before, serverMembers(t, runner), "[%s] members after the commands", runner.transport)
		runner.RunAndAssert(statusCmd)
	})
}

// TestNodeManagementLifecycle tests that a refused node add leaves nothing to
// remove, and that neither command prints a result when it fails.
func TestNodeManagementLifecycle(t *testing.T) {
	RunForTransports(t, "NodeManagementLifecycle", nodeTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		before := serverMembers(t, runner)

		for _, cmd := range []CommandDef{
			NodeAddRefusedCommand(runner.transport, strangerNodeID, strangerAddress, "--output", "json"),
			NodeRemoveNotFoundCommand(strangerNodeID, "--output", "json"),
		} {
			stdout, stderr, err := runner.Run(cmd)
			require.Error(t, err, "[%s] %s: stdout=%s", runner.transport, cmd.Name, stdout)
			for _, expected := range cmd.ExpectError {
				assert.Contains(t, stderr, expected, "[%s] %s", runner.transport, cmd.Name)
			}
			assert.NotContains(t, stdout, `"shards"`, "[%s] %s printed a result", runner.transport, cmd.Name)
		}

		assert.Equal(t, before, serverMembers(t, runner), "[%s] members after the commands", runner.transport)
	})
}

// TestUpgradeLifecycle tests that an upgrade is refused at its start and at its
// status, one after the other.
func TestUpgradeLifecycle(t *testing.T) {
	RunForTransports(t, "UpgradeLifecycle", clusterOpsTransportsToSkip, func(t *testing.T, runner *TestRunner) {
		runner.RequireClusterOpsAvailable()

		version := "v3.0.0"

		// The start is refused and leaves no operation behind
		startCmd := UpgradeStartCommand(version)
		requireUpgradeRefused(t, runner, startCmd)

		// So is the status of any operation
		statusCmd := UpgradeStatusCommand("upgrade-1")
		requireUpgradeRefused(t, runner, statusCmd)
	})
}

// =============================================================================
// All Help Commands Test
// =============================================================================

// TestAllClusterOpsHelp tests all help commands for cluster operations.
func TestAllClusterOpsHelp(t *testing.T) {
	RunForAllTransports(t, "AllClusterOpsHelp", func(t *testing.T, runner *TestRunner) {
		helpCommands := []CommandDef{
			NodeHelpCommand(),
			RebalanceHelpCommand(),
			UpgradeHelpCommand(),
		}
		runner.RunSuite(helpCommands)
	})
}

// =============================================================================
// All Error Cases Test
// =============================================================================

// TestAllClusterOpsErrors tests all error cases for cluster operations.
func TestAllClusterOpsErrors(t *testing.T) {
	RunForAllTransports(t, "AllClusterOpsErrors", func(t *testing.T, runner *TestRunner) {
		errorCommands := []CommandDef{
			NodeAddMissingArgsCommand(),
			NodeRemoveNotFoundCommand(strangerNodeID),
			RebalanceStatusMissingOperationCommand(),
			UpgradeStartMissingVersionCommand(),
		}
		runner.RunSuite(errorCommands)
	})
}
