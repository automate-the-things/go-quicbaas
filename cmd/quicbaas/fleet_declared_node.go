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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// Fleet node declarations on the CLI (SPEC row fleet-node-enrolment,
// go-quicbaas#3550): quicbaas fleet declared-node declare|list|get|delete.

// fleetDeclaredNodeClient is the declaration surface of the orchestrator
// client, asserted as fleetPlacementClient is.
type fleetDeclaredNodeClient interface {
	DeclareFleetNode(ctx context.Context, req *orchestratorSDK.DeclareFleetNodeRequest) (*orchestratorSDK.FleetNodeDeclaration, error)
	GetFleetNodeDeclaration(ctx context.Context, req *orchestratorSDK.GetFleetNodeDeclarationRequest) (*orchestratorSDK.FleetNodeDeclaration, error)
	ListFleetNodeDeclarations(ctx context.Context, req *orchestratorSDK.ListFleetNodeDeclarationsRequest) (*orchestratorSDK.ListFleetNodeDeclarationsResponse, error)
	DeleteFleetNodeDeclaration(ctx context.Context, req *orchestratorSDK.DeleteFleetNodeDeclarationRequest) (*orchestratorSDK.DeleteFleetNodeDeclarationResponse, error)
}

var (
	declaredNodeDNSNames []string
	declaredNodeName     string
)

func newFleetDeclaredNodeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "declared-node",
		Short: "Declare the fleet nodes that may exist in the tenant",
		Long: `A declaration says that a fleet node may exist and reserves its names in the
tenant. It holds no credential, and its id is never reused. No field can be
changed: delete the declaration and declare the node again.

The Unix socket and gRPC do not carry these verbs yet; use --transport rest.

Examples:
  quicbaas --transport rest fleet declared-node declare edge-1 --dns-name edge-1.example.com
  quicbaas --transport rest fleet declared-node list
  quicbaas --transport rest fleet declared-node list --name edge-1 --output json
  quicbaas --transport rest fleet declared-node get ID
  quicbaas --transport rest fleet declared-node delete ID`,
	}
	declare := &cobra.Command{
		Use:   "declare NAME",
		Short: "Declare a node and reserve its names",
		Args:  cobra.ExactArgs(1),
		RunE:  runFleetDeclaredNodeDeclare,
	}
	declare.Flags().StringSliceVar(&declaredNodeDNSNames, "dns-name", nil, "Extra DNS name reserved with NAME (repeatable)")
	list := &cobra.Command{
		Use:   "list",
		Short: "List the tenant's declared nodes",
		Args:  cobra.NoArgs,
		RunE:  runFleetDeclaredNodeList,
	}
	list.Flags().StringVar(&declaredNodeName, "name", "", "Only the declaration of this name; a name that is not declared is an error")
	cmd.AddCommand(declare, list,
		&cobra.Command{Use: "get ID", Short: "Show a declared node", Args: cobra.ExactArgs(1), RunE: runFleetDeclaredNodeGet},
		&cobra.Command{Use: "delete ID", Short: "Delete a declaration and free its names", Args: cobra.ExactArgs(1), RunE: runFleetDeclaredNodeDelete},
	)
	return cmd
}

// withFleetDeclaredNodes opens the orchestrator client, runs fn on its
// declaration surface and prints the answer.
func withFleetDeclaredNodes(fn func(context.Context, fleetDeclaredNodeClient) (interface{}, error)) error {
	client, err := orchestratorClientFactory()
	if err != nil {
		return formatError(err)
	}
	defer client.Close()
	declarations, ok := client.(fleetDeclaredNodeClient)
	if !ok {
		return formatError(errors.New(errors.ErrConfiguration, "fleet declared-node", "the orchestrator client has no fleet node declaration verbs"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	out, err := fn(ctx, declarations)
	if err != nil {
		return formatError(err)
	}
	return formatFleetDeclaredNodes(out, fleetOutputFmt, os.Stdout)
}

func runFleetDeclaredNodeDeclare(_ *cobra.Command, args []string) error {
	return withFleetDeclaredNodes(func(ctx context.Context, c fleetDeclaredNodeClient) (interface{}, error) {
		return c.DeclareFleetNode(ctx, &orchestratorSDK.DeclareFleetNodeRequest{TenantID: globalTenantID, Name: args[0], DNSNames: declaredNodeDNSNames})
	})
}

func runFleetDeclaredNodeList(_ *cobra.Command, _ []string) error {
	return withFleetDeclaredNodes(func(ctx context.Context, c fleetDeclaredNodeClient) (interface{}, error) {
		return c.ListFleetNodeDeclarations(ctx, &orchestratorSDK.ListFleetNodeDeclarationsRequest{TenantID: globalTenantID, Name: declaredNodeName})
	})
}

func runFleetDeclaredNodeGet(_ *cobra.Command, args []string) error {
	return withFleetDeclaredNodes(func(ctx context.Context, c fleetDeclaredNodeClient) (interface{}, error) {
		return c.GetFleetNodeDeclaration(ctx, &orchestratorSDK.GetFleetNodeDeclarationRequest{TenantID: globalTenantID, ID: args[0]})
	})
}

func runFleetDeclaredNodeDelete(_ *cobra.Command, args []string) error {
	return withFleetDeclaredNodes(func(ctx context.Context, c fleetDeclaredNodeClient) (interface{}, error) {
		return c.DeleteFleetNodeDeclaration(ctx, &orchestratorSDK.DeleteFleetNodeDeclarationRequest{TenantID: globalTenantID, ID: args[0]})
	})
}

func formatFleetDeclaredNodes(v interface{}, format string, w io.Writer) error {
	outputFmt, err := cli.ParseOutputFormat(format)
	if err != nil {
		return err
	}
	switch outputFmt {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(v)
	case cli.OutputFormatYAML:
		// The SDK types carry json tags only: encode through JSON so the
		// YAML keys are the json names.
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var doc interface{}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return err
		}
		return yaml.NewEncoder(w).Encode(doc)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(d *orchestratorSDK.FleetNodeDeclaration) {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.ID, d.Name, strings.Join(d.DNSNames, ","), placementTime(d.CreatedAt))
	}
	const header = "ID\tNAME\tDNS NAMES\tCREATED\n"
	switch out := v.(type) {
	case *orchestratorSDK.FleetNodeDeclaration:
		fmt.Fprint(tw, header)
		row(out)
	case *orchestratorSDK.ListFleetNodeDeclarationsResponse:
		fmt.Fprint(tw, header)
		for _, d := range out.Declarations {
			row(d)
		}
	case *orchestratorSDK.DeleteFleetNodeDeclarationResponse:
		fmt.Fprintf(tw, "Deleted:\t%s\n", out.ID)
	default:
		return errors.New(errors.ErrInternal, "fleet declared-node", fmt.Sprintf("no table for %T", v))
	}
	return tw.Flush()
}
