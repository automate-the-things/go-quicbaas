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
	"math"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/qrdbcluster"
)

// newRebalanceCommands creates the rebalance command group.
func newRebalanceCommands() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rebalance",
		Short: "Cluster rebalancing operations",
		Long: `Commands for managing cluster data rebalancing.

These commands call go-qrdb's rebalance service through the QuicBaaS SDK
to report load imbalance and to plan and execute shard moves across nodes.

Note: Use the global --address flag to specify the server address.`,
	}

	cmd.AddCommand(newRebalanceStartCommand())
	cmd.AddCommand(newRebalanceStatusCommand())
	cmd.AddCommand(newRebalancePlanCommand())

	return cmd
}

// rebalanceStartOutput is what rebalance start prints as JSON: the plan and,
// unless --dry-run, the result of executing it.
type rebalanceStartOutput struct {
	Plan   *qrdbcluster.RebalancePlan   `json:"plan"`
	Result *qrdbcluster.RebalanceResult `json:"result,omitempty"`
}

// qrdbRebalanceClient returns go-qrdb's rebalance client from the SDK client,
// or a typed error when the transport has no rebalance service.
func qrdbRebalanceClient(client quicbaas.Client) (qrdbcluster.RebalanceClient, error) {
	mgmt := client.ClusterMgmt()
	if mgmt == nil {
		return nil, api.NewOperationFailedError("get rebalance client", fmt.Errorf("the client has no cluster management service"))
	}
	clients, err := mgmt.QRDBCluster()
	if err != nil {
		return nil, api.NewOperationFailedError("get rebalance client", err)
	}
	if clients == nil || clients.Rebalance == nil {
		return nil, sdkerrors.NewQRDBRebalanceUnsupported("rebalance")
	}
	return clients.Rebalance, nil
}

// newRebalancePlanRequest builds go-qrdb's plan request. targetImbalance is
// a fraction (0..1); go-qrdb takes a percent (0-100).
func newRebalancePlanRequest(maxMoves int, dryRun bool, targetImbalance float64) (*qrdbcluster.RebalancePlanRequest, error) {
	// NaN compares false to both bounds, so it needs its own check.
	if math.IsNaN(targetImbalance) || targetImbalance < 0 || targetImbalance > 1 {
		return nil, api.NewInvalidFormatMessageError("target imbalance (0..1)", fmt.Sprintf("%g", targetImbalance))
	}
	if maxMoves < 0 {
		return nil, api.NewInvalidFormatMessageError("max moves (0 = no limit)", fmt.Sprintf("%d", maxMoves))
	}
	return &qrdbcluster.RebalancePlanRequest{
		MaxMoves: maxMoves,
		DryRun:   dryRun,
		// go-qrdb's RebalancePlanRequest.TargetBalance is a percentage
		// (0-100), as its own CLI's --target-balance flag is; the fraction
		// is scaled to it.
		TargetBalance: targetImbalance * 100,
	}, nil
}

// errNoRebalancePlan reports a CreateRebalancePlan reply with neither a plan
// nor an error.
var errNoRebalancePlan = errors.New("the rebalance service returned no plan")

// errNoRebalanceResult reports an ExecuteRebalance reply with neither a
// result nor an error.
var errNoRebalanceResult = errors.New("the rebalance service returned no result")

// errNoImbalanceReport reports a GetImbalanceReport reply with neither a
// report nor an error.
var errNoImbalanceReport = errors.New("the rebalance service returned no imbalance report")

// checkRebalanceOutput refuses an output format other than json or table.
func checkRebalanceOutput(outputFormat string) error {
	if outputFormat != "json" && outputFormat != "table" {
		return NewUnsupportedOutputFormatError("rebalance", outputFormat)
	}
	return nil
}

// newRebalanceStartCommand creates the rebalance start command.
func newRebalanceStartCommand() *cobra.Command {
	var (
		targetImbalance float64
		maxMoves        int
		dryRun          bool
		outputFormat    string
	)

	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start cluster rebalancing",
		Long: `Plan and execute a rebalance of shards across cluster nodes.

Calls go-qrdb's rebalance service: CreateRebalancePlan, then ExecuteRebalance
on the returned plan unless --dry-run is set. It prints the planned moves,
then the moves completed and failed, the duration and the final imbalance.
go-qrdb executes the plan in the call; there is no operation to follow.

Options:
  - Target imbalance: tolerated imbalance as a fraction 0..1 (default: 0.1)
  - Max moves: most shard moves in the plan (default: 0, no limit)
  - Dry run: plan without executing (default: false)

Note: Use the global --address flag to specify the server address.

Examples:
  # Rebalance with default settings
  quicbaas rebalance start

  # Rebalance with a tighter imbalance target and at most 4 moves
  quicbaas rebalance start --target-imbalance 0.05 --max-moves 4

  # Show the plan without executing it
  quicbaas rebalance start --dry-run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRebalanceOutput(outputFormat); err != nil {
				return err
			}
			req, err := newRebalancePlanRequest(maxMoves, dryRun, targetImbalance)
			if err != nil {
				return err
			}

			ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
			defer cancel()

			sdkClient, err := createSDKClient()
			if err != nil {
				return api.NewOperationFailedError("create client", err)
			}
			defer func() { _ = closeSDKClient() }()

			rc, err := qrdbRebalanceClient(sdkClient)
			if err != nil {
				return err
			}
			plan, err := rc.CreateRebalancePlan(ctx, req)
			if err != nil {
				return api.NewOperationFailedError("create rebalance plan", err)
			}
			if plan == nil {
				return api.NewOperationFailedError("create rebalance plan", errNoRebalancePlan)
			}
			out := rebalanceStartOutput{Plan: plan}
			if !dryRun {
				result, err := rc.ExecuteRebalance(ctx, plan)
				if err != nil {
					return api.NewOperationFailedError("execute rebalance", err)
				}
				if result == nil {
					return api.NewOperationFailedError("execute rebalance", errNoRebalanceResult)
				}
				out.Result = result
			}

			if outputFormat == "json" {
				return printRebalanceJSON(os.Stdout, out)
			}
			if err := displayRebalanceReport(os.Stdout, plan); err != nil {
				return err
			}
			if out.Result == nil {
				fmt.Fprintln(os.Stdout, "Dry run: the plan was not executed.")
				return nil
			}
			return displayRebalanceResult(os.Stdout, out.Result)
		},
	}

	// --address and --timeout are global flags defined in main.go.
	cmd.Flags().Float64Var(&targetImbalance, "target-imbalance", 0.1, "Tolerated imbalance as a fraction 0..1 (0.1 = 10%)")
	cmd.Flags().IntVar(&maxMoves, "max-moves", 0, "Most shard moves in the plan (0 = no limit)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Plan without executing")
	cmd.Flags().StringVar(&outputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// newRebalanceStatusCommand creates the rebalance status command.
func newRebalanceStatusCommand() *cobra.Command {
	var outputFormat string

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check cluster load balance",
		Long: `Check the cluster's load balance.

Calls go-qrdb's rebalance service: GetImbalanceReport. It shows, per node,
the shard count, leader count, total keys and total bytes, then the
cluster's imbalance score and its hotspot nodes.

Note: Use the global --address flag to specify the server address.

Examples:
  # Check the cluster's balance
  quicbaas rebalance status

  # Check the cluster's balance with JSON output
  quicbaas rebalance status --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRebalanceOutput(outputFormat); err != nil {
				return err
			}

			ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
			defer cancel()

			sdkClient, err := createSDKClient()
			if err != nil {
				return api.NewOperationFailedError("create client", err)
			}
			defer func() { _ = closeSDKClient() }()

			rc, err := qrdbRebalanceClient(sdkClient)
			if err != nil {
				return err
			}
			report, err := rc.GetImbalanceReport(ctx)
			if err != nil {
				return api.NewOperationFailedError("get imbalance report", err)
			}
			if report == nil {
				return api.NewOperationFailedError("get imbalance report", errNoImbalanceReport)
			}

			if outputFormat == "json" {
				return printRebalanceJSON(os.Stdout, report)
			}
			return displayImbalanceReport(os.Stdout, report)
		},
	}

	// --address and --timeout are global flags defined in main.go.
	cmd.Flags().StringVar(&outputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// newRebalancePlanCommand creates the rebalance plan command.
func newRebalancePlanCommand() *cobra.Command {
	var (
		targetImbalance float64
		maxMoves        int
		outputFormat    string
	)

	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show rebalance plan (dry-run)",
		Long: `Show the rebalance plan without executing it.

Calls go-qrdb's rebalance service: CreateRebalancePlan with DryRun set. It
is equivalent to 'quicbaas rebalance start --dry-run'. The plan lists each
shard move (shard, source node, target node, estimated bytes), the
estimated duration and the current imbalance.

Note: Use the global --address flag to specify the server address.

Examples:
  # Show rebalance plan
  quicbaas rebalance plan

  # Show plan with JSON output
  quicbaas rebalance plan --output json

  # Show plan with custom target imbalance and at most 4 moves
  quicbaas rebalance plan --target-imbalance 0.05 --max-moves 4`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkRebalanceOutput(outputFormat); err != nil {
				return err
			}
			req, err := newRebalancePlanRequest(maxMoves, true, targetImbalance)
			if err != nil {
				return err
			}

			ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
			defer cancel()

			sdkClient, err := createSDKClient()
			if err != nil {
				return api.NewOperationFailedError("create client", err)
			}
			defer func() { _ = closeSDKClient() }()

			rc, err := qrdbRebalanceClient(sdkClient)
			if err != nil {
				return err
			}
			plan, err := rc.CreateRebalancePlan(ctx, req)
			if err != nil {
				return api.NewOperationFailedError("create rebalance plan", err)
			}
			if plan == nil {
				return api.NewOperationFailedError("create rebalance plan", errNoRebalancePlan)
			}

			if outputFormat == "json" {
				return printRebalanceJSON(os.Stdout, plan)
			}
			return displayRebalanceReport(os.Stdout, plan)
		},
	}

	// --address and --timeout are global flags defined in main.go.
	cmd.Flags().Float64Var(&targetImbalance, "target-imbalance", 0.1, "Tolerated imbalance as a fraction 0..1 (0.1 = 10%)")
	cmd.Flags().IntVar(&maxMoves, "max-moves", 0, "Most shard moves in the plan (0 = no limit)")
	cmd.Flags().StringVar(&outputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// printRebalanceJSON prints v as indented JSON.
func printRebalanceJSON(w io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return api.NewMarshalError(err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

// displayRebalanceReport prints a rebalance plan as a table.
func displayRebalanceReport(out io.Writer, plan *qrdbcluster.RebalancePlan) error {
	if plan == nil {
		plan = &qrdbcluster.RebalancePlan{}
	}
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "=== Rebalance Plan ===")
	fmt.Fprintf(w, "Current imbalance:\t%.4f\n", plan.CurrentImbalance)
	fmt.Fprintf(w, "Estimated duration:\t%s\n", plan.EstimatedDuration.Round(time.Millisecond))
	fmt.Fprintf(w, "Moves:\t%d\n", len(plan.Moves))
	if len(plan.Moves) == 0 {
		fmt.Fprintln(w, "Cluster is already balanced - no moves required")
		return w.Flush()
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "SHARD\tFROM\tTO\tEST. BYTES")
	for _, m := range plan.Moves {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", m.ShardID, m.FromNode, m.ToNode, formatBytes(m.EstimatedBytes))
	}
	return w.Flush()
}

// displayRebalanceResult prints the outcome of an executed rebalance.
func displayRebalanceResult(out io.Writer, result *qrdbcluster.RebalanceResult) error {
	if result == nil {
		result = &qrdbcluster.RebalanceResult{}
	}
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "=== Rebalance Result ===")
	fmt.Fprintf(w, "Moves completed:\t%d\n", result.MovesCompleted)
	fmt.Fprintf(w, "Moves failed:\t%d\n", result.MovesFailed)
	fmt.Fprintf(w, "Duration:\t%s\n", result.Duration.Round(time.Millisecond))
	fmt.Fprintf(w, "Final imbalance:\t%.4f\n", result.FinalImbalance)
	return w.Flush()
}

// displayImbalanceReport prints the cluster's load distribution.
func displayImbalanceReport(out io.Writer, report *qrdbcluster.ImbalanceReport) error {
	if report == nil {
		report = &qrdbcluster.ImbalanceReport{}
	}
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "NODE\tADDRESS\tSHARDS\tLEADERS\tKEYS\tBYTES")
	for _, n := range report.Nodes {
		fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%d\t%s\n", n.NodeID, n.Address, n.ShardCount, n.LeaderCount, n.TotalKeys, formatBytes(n.TotalBytes))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Imbalance score:\t%.4f\n", report.ImbalanceScore)
	hotspots := "none"
	if len(report.Hotspots) > 0 {
		hotspots = strings.Join(report.Hotspots, ", ")
	}
	fmt.Fprintf(w, "Hotspots:\t%s\n", hotspots)
	return w.Flush()
}
