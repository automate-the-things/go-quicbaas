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
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// fakeQRDBRebalance records the plan requests and executed plans and answers
// with fixed values.
type fakeQRDBRebalance struct {
	qrdbcluster.RebalanceClient
	plan       *qrdbcluster.RebalancePlan
	result     *qrdbcluster.RebalanceResult
	report     *qrdbcluster.ImbalanceReport
	planErr    error
	executeErr error
	requests   []*qrdbcluster.RebalancePlanRequest
	executed   []*qrdbcluster.RebalancePlan
}

func (f *fakeQRDBRebalance) CreateRebalancePlan(_ context.Context, req *qrdbcluster.RebalancePlanRequest) (*qrdbcluster.RebalancePlan, error) {
	f.requests = append(f.requests, req)
	return f.plan, f.planErr
}

func (f *fakeQRDBRebalance) ExecuteRebalance(_ context.Context, plan *qrdbcluster.RebalancePlan) (*qrdbcluster.RebalanceResult, error) {
	f.executed = append(f.executed, plan)
	return f.result, f.executeErr
}

func (f *fakeQRDBRebalance) GetImbalanceReport(context.Context) (*qrdbcluster.ImbalanceReport, error) {
	return f.report, nil
}

func newFakeQRDBRebalance() *fakeQRDBRebalance {
	return &fakeQRDBRebalance{
		plan: &qrdbcluster.RebalancePlan{
			Moves: []qrdbcluster.RebalanceMove{
				{ShardID: 4, FromNode: "node-1:7000", ToNode: "node-3:7000", EstimatedBytes: 2048},
			},
			EstimatedDuration: 3 * time.Second,
			CurrentImbalance:  0.42,
		},
		result: &qrdbcluster.RebalanceResult{
			MovesCompleted: 1,
			MovesFailed:    0,
			Duration:       2 * time.Second,
			FinalImbalance: 0.05,
		},
		report: &qrdbcluster.ImbalanceReport{
			Nodes: []qrdbcluster.NodeLoad{
				{NodeID: "n1", Address: "node-1:7000", ShardCount: 5, TotalKeys: 900, TotalBytes: 4096, LeaderCount: 3},
				{NodeID: "n2", Address: "node-2:7000", ShardCount: 1, TotalKeys: 100, TotalBytes: 1024, LeaderCount: 0},
			},
			ImbalanceScore: 0.66,
			Hotspots:       []string{"n1"},
		},
	}
}

func useFakeQRDBRebalance(t *testing.T) *fakeQRDBRebalance {
	t.Helper()
	log = createTestLoggerForCluster(t)
	f := newFakeQRDBRebalance()
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: threeReplicaMembership(), Rebalance: f}, nil)
	return f
}

func runRebalance(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newRebalanceCommands()
	cmd.SetArgs(args)
	return captureRoleStdout(t, cmd.Execute)
}

func TestNewRebalanceCommands(t *testing.T) {
	cmd := newRebalanceCommands()
	require.NotNil(t, cmd)
	assert.Equal(t, "rebalance", cmd.Use)
	assert.Contains(t, cmd.Short, "Cluster rebalancing")

	var names []string
	for _, sub := range cmd.Commands() {
		names = append(names, sub.Name())
	}
	assert.ElementsMatch(t, []string{"start", "status", "plan"}, names)
}

// TestRebalanceFlags checks each command's flags: the go-qrdb surface has
// no operation id, progress stream, concurrency, key floor or rate limit.
func TestRebalanceFlags(t *testing.T) {
	start := newRebalanceStartCommand()
	plan := newRebalancePlanCommand()
	status := newRebalanceStatusCommand()

	for name, def := range map[string]string{"target-imbalance": "0.1", "max-moves": "0", "dry-run": "false", "output": "table"} {
		f := start.Flags().Lookup(name)
		require.NotNil(t, f, "start --%s", name)
		assert.Equal(t, def, f.DefValue, "start --%s", name)
	}
	for name, def := range map[string]string{"target-imbalance": "0.1", "max-moves": "0", "output": "table"} {
		f := plan.Flags().Lookup(name)
		require.NotNil(t, f, "plan --%s", name)
		assert.Equal(t, def, f.DefValue, "plan --%s", name)
	}
	require.NotNil(t, status.Flags().Lookup("output"))

	for _, gone := range []string{"max-concurrent", "min-keys", "rate-limit", "follow", "operation"} {
		assert.Nil(t, start.Flags().Lookup(gone), "start --%s", gone)
		assert.Nil(t, plan.Flags().Lookup(gone), "plan --%s", gone)
		assert.Nil(t, status.Flags().Lookup(gone), "status --%s", gone)
	}

	assert.Contains(t, start.Long, "CreateRebalancePlan")
	assert.Contains(t, start.Long, "ExecuteRebalance")
	assert.Contains(t, plan.Long, "CreateRebalancePlan")
	assert.Contains(t, status.Long, "GetImbalanceReport")
}

// TestRebalancePlanCommand checks the plan command and its flag defaults.
func TestRebalancePlanCommand(t *testing.T) {
	cmd := newRebalancePlanCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "plan", cmd.Use)
	assert.Contains(t, cmd.Short, "plan")

	assertRebalanceFlagDefaults(t, cmd, map[string]string{"target-imbalance": "0.1", "max-moves": "0", "output": "table"})
}

// TestRebalancePlanCommandHelp prints the plan command's help.
func TestRebalancePlanCommandHelp(t *testing.T) {
	out := rebalanceHelp(t, newRebalancePlanCommand())
	for _, want := range []string{"plan", "--target-imbalance", "--max-moves", "--output", "global --address flag"} {
		assert.Contains(t, out, want)
	}
}

// TestRebalanceStartCommand checks the start command and its flag defaults.
func TestRebalanceStartCommand(t *testing.T) {
	cmd := newRebalanceStartCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "start", cmd.Use)
	assert.Contains(t, cmd.Short, "Start")

	assertRebalanceFlagDefaults(t, cmd, map[string]string{"target-imbalance": "0.1", "max-moves": "0", "dry-run": "false", "output": "table"})
}

// TestRebalanceStartCommandHelp prints the start command's help.
func TestRebalanceStartCommandHelp(t *testing.T) {
	out := rebalanceHelp(t, newRebalanceStartCommand())
	for _, want := range []string{"start", "--target-imbalance", "--max-moves", "--dry-run", "--output", "global --address flag"} {
		assert.Contains(t, out, want)
	}
}

// TestRebalanceStartCommandWithExtraArgs runs the start command with an
// argument it does not use.
func TestRebalanceStartCommandWithExtraArgs(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	_, err := runRebalance(t, "start", "extra-arg")
	require.NoError(t, err)
	assert.Len(t, f.executed, 1)
}

// TestRebalanceStatusCommand checks the status command and its flag default.
func TestRebalanceStatusCommand(t *testing.T) {
	cmd := newRebalanceStatusCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "status", cmd.Use)
	assert.Contains(t, cmd.Short, "Check")

	assertRebalanceFlagDefaults(t, cmd, map[string]string{"output": "table"})
}

// TestRebalanceStatusCommandHelp prints the status command's help.
func TestRebalanceStatusCommandHelp(t *testing.T) {
	out := rebalanceHelp(t, newRebalanceStatusCommand())
	for _, want := range []string{"status", "Check", "--output", "global --address flag"} {
		assert.Contains(t, out, want)
	}
}

// TestRebalanceStatusCommandWithExtraArgs runs the status command with an
// argument it does not use.
func TestRebalanceStatusCommandWithExtraArgs(t *testing.T) {
	useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "status", "extra-arg")
	require.NoError(t, err)
	assert.Contains(t, out, "Imbalance score")
}

func assertRebalanceFlagDefaults(t *testing.T, cmd *cobra.Command, want map[string]string) {
	t.Helper()
	for name, def := range want {
		f := cmd.Flags().Lookup(name)
		require.NotNil(t, f, "%s --%s", cmd.Name(), name)
		assert.Equal(t, def, f.DefValue, "%s --%s", cmd.Name(), name)
	}
}

func rebalanceHelp(t *testing.T, cmd *cobra.Command) string {
	t.Helper()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	return buf.String()
}

// TestRebalanceStartTable plans, executes the plan and prints both.
func TestRebalanceStartTable(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "start", "--target-imbalance", "0.05", "--max-moves", "4")
	require.NoError(t, err)

	require.Len(t, f.requests, 1)
	assert.Equal(t, 4, f.requests[0].MaxMoves)
	assert.False(t, f.requests[0].DryRun)
	assert.InDelta(t, 5.0, f.requests[0].TargetBalance, 1e-9, "the fraction is passed as a percent")
	require.Len(t, f.executed, 1)
	assert.Same(t, f.plan, f.executed[0], "the returned plan is executed")

	assert.Regexp(t, `4\s+node-1:7000\s+node-3:7000`, out)
	assert.Regexp(t, `Moves completed:\s+1`, out)
	assert.Regexp(t, `Moves failed:\s+0`, out)
	assert.Regexp(t, `Duration:\s+2s`, out)
	assert.Regexp(t, `Final imbalance:\s+0\.0500`, out)
}

// TestRebalanceStartDryRun plans and does not execute.
func TestRebalanceStartDryRun(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "start", "--dry-run")
	require.NoError(t, err)
	require.Len(t, f.requests, 1)
	assert.True(t, f.requests[0].DryRun)
	assert.InDelta(t, 10.0, f.requests[0].TargetBalance, 1e-9)
	assert.Empty(t, f.executed)
	assert.Contains(t, out, "not executed")
}

// TestRebalanceStartJSON prints the plan and the result as JSON.
func TestRebalanceStartJSON(t *testing.T) {
	useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "start", "--output", "json")
	require.NoError(t, err)

	var got struct {
		Plan   qrdbcluster.RebalancePlan    `json:"plan"`
		Result *qrdbcluster.RebalanceResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Plan.Moves, 1)
	assert.Equal(t, uint64(4), got.Plan.Moves[0].ShardID)
	require.NotNil(t, got.Result)
	assert.Equal(t, 1, got.Result.MovesCompleted)
}

// TestRebalanceStartExecuteError returns the ExecuteRebalance error.
func TestRebalanceStartExecuteError(t *testing.T) {
	f := useFakeQRDBRebalance(t)
	f.executeErr = errors.New("move failed")

	_, err := runRebalance(t, "start")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "move failed")
}

// TestRebalanceStartNilPlan fails, without executing, when the rebalance
// service answers CreateRebalancePlan with neither a plan nor an error.
func TestRebalanceStartNilPlan(t *testing.T) {
	f := useFakeQRDBRebalance(t)
	f.plan = nil

	_, err := runRebalance(t, "start")
	require.ErrorIs(t, err, errNoRebalancePlan)
	assert.Empty(t, f.executed)
}

// TestRebalanceStartNilResult fails when the rebalance service answers
// ExecuteRebalance with neither a result nor an error.
func TestRebalanceStartNilResult(t *testing.T) {
	f := useFakeQRDBRebalance(t)
	f.result = nil

	_, err := runRebalance(t, "start")
	require.ErrorIs(t, err, errNoRebalanceResult)
	assert.Len(t, f.executed, 1)
}

// TestDisplayRebalanceResultNil prints zero values for a nil result.
func TestDisplayRebalanceResultNil(t *testing.T) {
	var out strings.Builder
	require.NoError(t, displayRebalanceResult(&out, nil))
	assert.Contains(t, out.String(), "Moves completed:")
}

// TestRebalanceStartRefusesTargetOutOfRange refuses a fraction above 1.
func TestRebalanceStartRefusesTargetOutOfRange(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	_, err := runRebalance(t, "start", "--target-imbalance", "5")
	require.Error(t, err)
	assert.Empty(t, f.requests)
}

// TestRebalanceRefusesTargetNaN refuses a target that is not a number, on
// both commands that send one.
func TestRebalanceRefusesTargetNaN(t *testing.T) {
	for _, verb := range []string{"start", "plan"} {
		t.Run(verb, func(t *testing.T) {
			f := useFakeQRDBRebalance(t)

			_, err := runRebalance(t, verb, "--target-imbalance", "NaN")
			require.Error(t, err)
			assert.Empty(t, f.requests)
		})
	}
}

// TestRebalancePlanNilPlan fails when the rebalance service answers with
// neither a plan nor an error; no plan is not a balanced cluster.
func TestRebalancePlanNilPlan(t *testing.T) {
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			f := useFakeQRDBRebalance(t)
			f.plan = nil

			out, err := runRebalance(t, "plan", "--output", format)
			require.ErrorIs(t, err, errNoRebalancePlan)
			assert.NotContains(t, out, "already balanced")
		})
	}
}

// TestRebalanceStatusNilReport fails when the rebalance service answers with
// neither a report nor an error.
func TestRebalanceStatusNilReport(t *testing.T) {
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			f := useFakeQRDBRebalance(t)
			f.report = nil

			out, err := runRebalance(t, "status", "--output", format)
			require.ErrorIs(t, err, errNoImbalanceReport)
			assert.NotContains(t, out, "Imbalance score")
		})
	}
}

// TestRebalancePlanTable asks for a dry-run plan and prints its moves.
func TestRebalancePlanTable(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "plan", "--max-moves", "2")
	require.NoError(t, err)
	require.Len(t, f.requests, 1)
	assert.True(t, f.requests[0].DryRun)
	assert.Equal(t, 2, f.requests[0].MaxMoves)
	assert.Empty(t, f.executed)
	assert.Contains(t, out, "SHARD")
	assert.Regexp(t, `4\s+node-1:7000\s+node-3:7000\s+2\.0 KB`, out)
	assert.Regexp(t, `Current imbalance:\s+0\.4200`, out)
}

// TestRebalancePlanNoMoves prints that the cluster is balanced when the plan
// has no move.
func TestRebalancePlanNoMoves(t *testing.T) {
	f := useFakeQRDBRebalance(t)
	f.plan = &qrdbcluster.RebalancePlan{}

	out, err := runRebalance(t, "plan")
	require.NoError(t, err)
	assert.Contains(t, out, "already balanced")
	assert.NotContains(t, out, "SHARD")
}

// TestRebalancePlanJSON prints the plan as JSON.
func TestRebalancePlanJSON(t *testing.T) {
	useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "plan", "--output", "json")
	require.NoError(t, err)
	var plan qrdbcluster.RebalancePlan
	require.NoError(t, json.Unmarshal([]byte(out), &plan))
	require.Len(t, plan.Moves, 1)
	assert.Equal(t, "node-3:7000", plan.Moves[0].ToNode)
	assert.InDelta(t, 0.42, plan.CurrentImbalance, 1e-9)
}

// TestRebalancePlanError returns the CreateRebalancePlan error.
func TestRebalancePlanError(t *testing.T) {
	f := useFakeQRDBRebalance(t)
	f.planErr = errors.New("no shard stats")

	_, err := runRebalance(t, "plan")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no shard stats")
}

// TestRebalanceStatusTable prints the per-node load, score and hotspots.
func TestRebalanceStatusTable(t *testing.T) {
	useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "status")
	require.NoError(t, err)
	assert.Contains(t, out, "SHARDS")
	assert.Contains(t, out, "LEADERS")
	assert.Regexp(t, `n1\s+node-1:7000\s+5\s+3\s+900\s+4\.0 KB`, out)
	assert.Regexp(t, `Imbalance score:\s+0\.6600`, out)
	assert.Regexp(t, `Hotspots:\s+n1`, out)
}

// TestRebalanceStatusJSON prints the imbalance report as JSON.
func TestRebalanceStatusJSON(t *testing.T) {
	useFakeQRDBRebalance(t)

	out, err := runRebalance(t, "status", "--output", "json")
	require.NoError(t, err)
	var report qrdbcluster.ImbalanceReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	require.Len(t, report.Nodes, 2)
	assert.Equal(t, []string{"n1"}, report.Hotspots)
}

// TestRebalanceWithoutRebalanceService returns the typed refusal when the
// transport has no rebalance service.
func TestRebalanceWithoutRebalanceService(t *testing.T) {
	log = createTestLoggerForCluster(t)
	useFakeQRDBCluster(t, &qrdbcluster.Clients{Membership: threeReplicaMembership()}, nil)

	_, err := runRebalance(t, "status")
	var unsupported *sdkerrors.QRDBRebalanceUnsupportedError
	require.ErrorAs(t, err, &unsupported)
}

// TestRebalanceInvalidOutput refuses an unknown output format.
func TestRebalanceInvalidOutput(t *testing.T) {
	f := useFakeQRDBRebalance(t)

	_, err := runRebalance(t, "plan", "--output", "xml")
	require.Error(t, err)
	assert.Empty(t, f.requests)
}
