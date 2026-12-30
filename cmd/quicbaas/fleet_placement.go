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
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/page"
)

// Fleet placement specs on the CLI (SPEC row declarative-placement,
// go-quicbaas#1681): quicbaas fleet placement declare|get|list|withdraw|drift
// and quicbaas fleet placement consent list|answer.

// fleetPlacementClient is the placement surface of the orchestrator client.
// It is asserted, not added to OrchestratorClient, so the CLI's many
// orchestrator fakes need not grow five methods each.
type fleetPlacementClient interface {
	DeclareFleetPlacementSpec(ctx context.Context, req *orchestratorSDK.DeclareFleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementSpec, error)
	GetFleetPlacementSpec(ctx context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementSpec, error)
	ListFleetPlacementSpecs(ctx context.Context, req *orchestratorSDK.ListFleetPlacementSpecsRequest) (*orchestratorSDK.ListFleetPlacementSpecsResponse, error)
	WithdrawFleetPlacementSpec(ctx context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.WithdrawFleetPlacementSpecResponse, error)
	GetFleetPlacementDrift(ctx context.Context, req *orchestratorSDK.FleetPlacementSpecRequest) (*orchestratorSDK.FleetPlacementDrift, error)
}

var (
	placementRole         string
	placementHosts        []string
	placementHostCount    int
	placementCapabilities []string
	placementActuate      bool
	placementGeneration   uint64
	placementFile         string

	placementConsentState  string
	placementConsentGrant  bool
	placementConsentRefuse bool
	placementConsentReason string

	// placementActuationsPage pages, orders and searches `fleet placement
	// actuations`.
	placementActuationsPage pageFlags
)

// fleetPlacementConsentClient is the consent surface of the orchestrator
// client, asserted apart from fleetPlacementClient so a client with the spec
// verbs only still serves them. The answer names no decider: the server
// records the authenticated subject.
type fleetPlacementConsentClient interface {
	ListFleetPlacementConsents(ctx context.Context, req *orchestratorSDK.ListFleetPlacementConsentsRequest) (*orchestratorSDK.ListFleetPlacementConsentsResponse, error)
	AnswerFleetPlacementConsent(ctx context.Context, req *orchestratorSDK.AnswerFleetPlacementConsentRequest) (*orchestratorSDK.FleetPlacementConsentRequest, error)
}

// fleetPlacementActuationClient is the read of the actuator's ledger.
type fleetPlacementActuationClient interface {
	ListFleetPlacementActuations(ctx context.Context, req *orchestratorSDK.ListFleetPlacementActuationsRequest) (*orchestratorSDK.ListFleetPlacementActuationsResponse, error)
}

func newFleetPlacementCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "placement",
		Short: "Declare where a role's work may run across the fleet's hosts",
		Long: `Placement specs say where a role's work may run across the fleet's hosts.
The drift report compares the role's work with the hosts a spec admits; it is
read-only. Design: docs/scheduler/.

Examples:
  quicbaas fleet placement declare agents --role agent --hosts h1,h2
  quicbaas fleet placement declare ci --role ci --host-count 2 --capability gpu --generation 3
  quicbaas fleet placement declare agents --file agents.json
  quicbaas fleet placement list
  quicbaas fleet placement drift agents --output json
  quicbaas fleet placement withdraw agents
  quicbaas fleet placement consent list --state pending
  quicbaas fleet placement consent answer CONSENT_ID --grant --reason "maintenance window"
  quicbaas fleet placement consent answer CONSENT_ID --refuse
  quicbaas fleet placement actuations
  quicbaas fleet placement actuations agents --output json`,
	}
	declare := &cobra.Command{
		Use:   "declare NAME",
		Short: "Create or replace a placement spec (generation 0 creates)",
		Args:  cobra.ExactArgs(1),
		RunE:  runFleetPlacementDeclare,
	}
	declare.Flags().StringVar(&placementRole, "role", "", "Workload role the spec places (agent, ci, review, ...)")
	declare.Flags().StringSliceVar(&placementHosts, "hosts", nil, "Named hosts that carry the role")
	declare.Flags().IntVar(&placementHostCount, "host-count", 0, "How many admissible hosts carry the role (instead of --hosts)")
	declare.Flags().StringSliceVar(&placementCapabilities, "capability", nil, "Capability every host must have (repeatable)")
	declare.Flags().BoolVar(&placementActuate, "actuate", false, "Permit the actuator to move the role's work; the drift report then gives the role's disposition instead of forbidden. The server does not run the actuator, so no work moves")
	declare.Flags().Uint64Var(&placementGeneration, "generation", 0, "Generation read; 0 creates")
	declare.Flags().StringVar(&placementFile, "file", "", "Read the spec from a JSON or YAML file; flags given override it")

	named := func(use, short string, run func(*cobra.Command, []string) error) *cobra.Command {
		return &cobra.Command{Use: use + " NAME", Short: short, Args: cobra.ExactArgs(1), RunE: run}
	}
	cmd.AddCommand(declare,
		named("get", "Show a placement spec", runFleetPlacementGet),
		&cobra.Command{Use: "list", Short: "List the tenant's placement specs", Args: cobra.NoArgs, RunE: runFleetPlacementList},
		named("withdraw", "Withdraw a placement spec", runFleetPlacementWithdraw),
		named("drift", "Report a spec's role work against the hosts it admits", runFleetPlacementDrift),
		newFleetPlacementConsentCommand(),
		newFleetPlacementActuationsCommand(),
	)
	return cmd
}

func newFleetPlacementConsentCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "consent",
		Short: "List and answer per-move consent requests",
		Long: `A spec's moves of consent-class work wait on a per-move consent request.
List them and grant or refuse each; the answer is recorded as the caller's.

Examples:
  quicbaas fleet placement consent list
  quicbaas fleet placement consent list --state pending
  quicbaas fleet placement consent answer CONSENT_ID --grant --reason "maintenance window"
  quicbaas fleet placement consent answer CONSENT_ID --refuse`,
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List the tenant's consent requests",
		Args:  cobra.NoArgs,
		RunE:  runFleetPlacementConsentList,
	}
	list.Flags().StringVar(&placementConsentState, "state", "", "Only requests in this state (pending, granted, refused); empty for all")
	answer := &cobra.Command{
		Use:   "answer ID",
		Short: "Grant or refuse a pending consent request",
		Args:  cobra.ExactArgs(1),
		RunE:  runFleetPlacementConsentAnswer,
	}
	answer.Flags().BoolVar(&placementConsentGrant, "grant", false, "Grant the move")
	answer.Flags().BoolVar(&placementConsentRefuse, "refuse", false, "Refuse the move")
	answer.Flags().StringVar(&placementConsentReason, "reason", "", "Why the move is granted or refused")
	cmd.AddCommand(list, answer)
	return cmd
}

// withFleetPlacementConsent opens the orchestrator client and runs fn on its
// consent surface.
func withFleetPlacementConsent(fn func(context.Context, fleetPlacementConsentClient) (interface{}, error)) error {
	client, err := orchestratorClientFactory()
	if err != nil {
		return formatError(err)
	}
	defer client.Close()
	consent, ok := client.(fleetPlacementConsentClient)
	if !ok {
		return formatError(errors.New(errors.ErrConfiguration, "fleet placement consent", "the orchestrator client has no fleet placement consent verbs"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	out, err := fn(ctx, consent)
	if err != nil {
		return formatError(err)
	}
	return formatFleetPlacement(out, fleetOutputFmt, os.Stdout)
}

func runFleetPlacementConsentList(_ *cobra.Command, _ []string) error {
	switch placementConsentState {
	case "", "pending", "granted", "refused":
	default:
		return formatError(errors.New(errors.ErrInvalidInput, "fleet placement consent", fmt.Sprintf("--state %q: want pending, granted or refused", placementConsentState)))
	}
	return withFleetPlacementConsent(func(ctx context.Context, c fleetPlacementConsentClient) (interface{}, error) {
		return c.ListFleetPlacementConsents(ctx, &orchestratorSDK.ListFleetPlacementConsentsRequest{TenantID: globalTenantID, State: placementConsentState})
	})
}

func runFleetPlacementConsentAnswer(_ *cobra.Command, args []string) error {
	if placementConsentGrant == placementConsentRefuse {
		return formatError(errors.New(errors.ErrInvalidInput, "fleet placement consent", "give exactly one of --grant or --refuse"))
	}
	state := "granted"
	if placementConsentRefuse {
		state = "refused"
	}
	return withFleetPlacementConsent(func(ctx context.Context, c fleetPlacementConsentClient) (interface{}, error) {
		return c.AnswerFleetPlacementConsent(ctx, &orchestratorSDK.AnswerFleetPlacementConsentRequest{
			TenantID: globalTenantID, ID: args[0], State: state, Reason: placementConsentReason,
		})
	})
}

// placementTime renders a record's time for a table cell: RFC 3339 in UTC,
// or an empty cell when the time is unset rather than the zero time.
func placementTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// newFleetPlacementActuationsCommand creates `fleet placement actuations`,
// paged like every other list command.
func newFleetPlacementActuationsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "actuations [SPEC]",
		Short: "List the actuator's ledger: each move ordered, refused or failed",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runFleetPlacementActuations,
	}
	placementActuationsPage.bind(cmd)
	return cmd
}

// runFleetPlacementActuations lists one page of the actuation ledger (every
// page with --all), of one spec when SPEC is given.
func runFleetPlacementActuations(cmd *cobra.Command, args []string) error {
	spec := ""
	if len(args) == 1 {
		spec = args[0]
	}
	client, err := orchestratorClientFactory()
	if err != nil {
		return formatError(err)
	}
	defer client.Close()
	actuations, ok := client.(fleetPlacementActuationClient)
	if !ok {
		return formatError(errors.New(errors.ErrConfiguration, "fleet placement actuations", "the orchestrator client has no fleet placement actuation verbs"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	records, env, err := fetchPages(&placementActuationsPage, func(params page.Params) ([]*orchestratorSDK.FleetPlacementActuation, page.Envelope, error) {
		resp, err := actuations.ListFleetPlacementActuations(ctx, &orchestratorSDK.ListFleetPlacementActuationsRequest{TenantID: globalTenantID, Spec: spec, Params: params})
		if err != nil || resp == nil {
			return nil, page.Envelope{}, err
		}
		return resp.Actuations, resp.Envelope, nil
	})
	if err != nil {
		return formatError(err)
	}
	out := &orchestratorSDK.ListFleetPlacementActuationsResponse{Actuations: records, Count: len(records), Envelope: env}
	w := cmd.OutOrStdout()
	if err := formatFleetPlacement(out, fleetOutputFmt, w); err != nil {
		return err
	}
	if format, err := cli.ParseOutputFormat(fleetOutputFmt); err == nil && format != cli.OutputFormatJSON && format != cli.OutputFormatYAML {
		writePageFooter(w, len(records), env)
	}
	return nil
}

// withFleetPlacement opens the orchestrator client and runs fn on its
// placement surface.
func withFleetPlacement(fn func(context.Context, fleetPlacementClient) (interface{}, error)) error {
	client, err := orchestratorClientFactory()
	if err != nil {
		return formatError(err)
	}
	defer client.Close()
	placement, ok := client.(fleetPlacementClient)
	if !ok {
		return formatError(errors.New(errors.ErrConfiguration, "fleet placement", "the orchestrator client has no fleet placement verbs"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	out, err := fn(ctx, placement)
	if err != nil {
		return formatError(err)
	}
	return formatFleetPlacement(out, fleetOutputFmt, os.Stdout)
}

// fleetPlacementSpecFromFlags builds the spec from --file, then the flags the
// caller set.
func fleetPlacementSpecFromFlags(cmd *cobra.Command, name string) (*orchestratorSDK.FleetPlacementSpec, error) {
	spec := &orchestratorSDK.FleetPlacementSpec{}
	if placementFile != "" {
		data, err := os.ReadFile(filepath.Clean(placementFile))
		if err != nil {
			return nil, errors.Wrap(err, errors.ErrInvalidInput, "fleet placement: read --file")
		}
		// YAML is a superset of JSON; decode through JSON so the spec's json
		// names (required_capabilities, host_count) are the file's names.
		var doc interface{}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, errors.Wrap(err, errors.ErrInvalidInput, "fleet placement: parse --file")
		}
		if data, err = json.Marshal(doc); err == nil {
			err = json.Unmarshal(data, spec)
		}
		if err != nil {
			return nil, errors.Wrap(err, errors.ErrInvalidInput, "fleet placement: parse --file")
		}
		if spec.Name != "" && spec.Name != name {
			return nil, errors.New(errors.ErrInvalidInput, "fleet placement", fmt.Sprintf("--file names spec %q, not %q", spec.Name, name))
		}
	}
	spec.Name = name
	flags := cmd.Flags()
	if flags.Changed("role") {
		spec.Role = placementRole
	}
	if flags.Changed("hosts") {
		spec.Hosts = placementHosts
	}
	if flags.Changed("host-count") {
		spec.HostCount = placementHostCount
	}
	if flags.Changed("capability") {
		spec.RequiredCapabilities = placementCapabilities
	}
	if flags.Changed("actuate") {
		spec.Actuate = placementActuate
	}
	if flags.Changed("generation") {
		spec.Generation = placementGeneration
	}
	return spec, nil
}

func runFleetPlacementDeclare(cmd *cobra.Command, args []string) error {
	spec, err := fleetPlacementSpecFromFlags(cmd, args[0])
	if err != nil {
		return formatError(err)
	}
	return withFleetPlacement(func(ctx context.Context, c fleetPlacementClient) (interface{}, error) {
		return c.DeclareFleetPlacementSpec(ctx, &orchestratorSDK.DeclareFleetPlacementSpecRequest{TenantID: globalTenantID, Spec: spec})
	})
}

func runFleetPlacementGet(_ *cobra.Command, args []string) error {
	return withFleetPlacement(func(ctx context.Context, c fleetPlacementClient) (interface{}, error) {
		return c.GetFleetPlacementSpec(ctx, &orchestratorSDK.FleetPlacementSpecRequest{TenantID: globalTenantID, Name: args[0]})
	})
}

func runFleetPlacementList(_ *cobra.Command, _ []string) error {
	return withFleetPlacement(func(ctx context.Context, c fleetPlacementClient) (interface{}, error) {
		return c.ListFleetPlacementSpecs(ctx, &orchestratorSDK.ListFleetPlacementSpecsRequest{TenantID: globalTenantID})
	})
}

func runFleetPlacementWithdraw(_ *cobra.Command, args []string) error {
	return withFleetPlacement(func(ctx context.Context, c fleetPlacementClient) (interface{}, error) {
		return c.WithdrawFleetPlacementSpec(ctx, &orchestratorSDK.FleetPlacementSpecRequest{TenantID: globalTenantID, Name: args[0]})
	})
}

func runFleetPlacementDrift(_ *cobra.Command, args []string) error {
	return withFleetPlacement(func(ctx context.Context, c fleetPlacementClient) (interface{}, error) {
		return c.GetFleetPlacementDrift(ctx, &orchestratorSDK.FleetPlacementSpecRequest{TenantID: globalTenantID, Name: args[0]})
	})
}

func formatFleetPlacement(v interface{}, format string, w io.Writer) error {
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
		// YAML keys are the json names (required_capabilities,
		// host_count) that declare --file reads back.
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
	specRow := func(s *orchestratorSDK.FleetPlacementSpec) {
		target := strings.Join(s.Hosts, ",")
		if s.HostCount > 0 {
			target = fmt.Sprintf("%d hosts", s.HostCount)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\t%d\n", s.Name, s.Role, target, strings.Join(s.RequiredCapabilities, ","), s.Actuate, s.Generation)
	}
	const specHeader = "NAME\tROLE\tHOSTS\tCAPABILITIES\tACTUATE\tGENERATION\n"
	consentRow := func(r *orchestratorSDK.FleetPlacementConsentRequest) {
		m := r.Move
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", r.ID, r.State, m.SpecName, m.SpecGeneration, m.Class, m.WorkID, m.SourceHost, r.By)
	}
	const consentHeader = "ID\tSTATE\tSPEC\tGENERATION\tCLASS\tWORK\tSOURCE HOST\tBY\n"
	switch out := v.(type) {
	case *orchestratorSDK.FleetPlacementSpec:
		fmt.Fprint(tw, specHeader)
		specRow(out)
	case *orchestratorSDK.ListFleetPlacementSpecsResponse:
		fmt.Fprint(tw, specHeader)
		for _, s := range out.Specs {
			specRow(s)
		}
	case *orchestratorSDK.WithdrawFleetPlacementSpecResponse:
		fmt.Fprintf(tw, "Withdrawn:\t%s\n", out.Name)
	case *orchestratorSDK.FleetPlacementDrift:
		fmt.Fprintf(tw, "Spec:\t%s (role %s, generation %d)\n", out.Spec, out.Role, out.Generation)
		fmt.Fprintf(tw, "Disposition:\t%s\n", out.Disposition)
		fmt.Fprintf(tw, "Observed work:\t%d\n", out.ObservedWork)
		fmt.Fprintf(tw, "Admissible hosts:\t%s\n", strings.Join(out.AdmissibleHosts, ","))
		if len(out.Findings) > 0 {
			fmt.Fprint(tw, "\nKIND\tHOST\tWORK\tREMEDY\tDESTINATIONS\n")
			for _, f := range out.Findings {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.Kind, f.Host, f.WorkID, f.Remedy.Action, strings.Join(f.Remedy.Destinations, ","))
			}
		}
	case *orchestratorSDK.ListFleetPlacementConsentsResponse:
		fmt.Fprint(tw, consentHeader)
		for _, r := range out.Requests {
			consentRow(r)
		}
	case *orchestratorSDK.FleetPlacementConsentRequest:
		fmt.Fprint(tw, consentHeader)
		consentRow(out)
		if out.Reason != "" {
			fmt.Fprintf(tw, "\nReason:\t%s\n", out.Reason)
		}
	case *orchestratorSDK.ListFleetPlacementActuationsResponse:
		fmt.Fprint(tw, "ID\tOUTCOME\tSPEC\tGENERATION\tROLE\tWORK\tFROM\tTO\tORDERED\tDETAIL\n")
		for _, a := range out.Actuations {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", a.ID, a.Outcome, a.SpecName, a.SpecGeneration, a.Role, a.WorkID, a.FromHost, a.ToHost, placementTime(a.OrderedAt), a.Detail)
		}
	default:
		return errors.New(errors.ErrInternal, "fleet placement", fmt.Sprintf("no table for %T", v))
	}
	return tw.Flush()
}
