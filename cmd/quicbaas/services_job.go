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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	servicesSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// newServicesJobCommand is `quicbaas services job`: the signed jobs of the
// caller's tenant.
func newServicesJobCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "job",
		Short: "Deploy, undeploy, get and list signed jobs",
		Long: `Deploy a signed job manifest and manage the deployed jobs. A job runs its
unit to a number of completions; the node's scheduler starts each run. Jobs
are named apart from services, and every command is scoped to your tenant.

The deploy --manifest file is a signed job manifest as JSON:
  {"payload": "<base64 job manifest>", "key_id": "<signing key>", "signature": "<base64>"}

Deploy and undeploy need services:deploy; get and list need services:control.

Examples:
  quicbaas services job deploy --manifest report.signed.json
  quicbaas services job get report
  quicbaas services job list
  quicbaas services job undeploy report`,
	}
	cmd.AddCommand(newServicesJobDeployCommand(), newServicesJobUndeployCommand(),
		newServicesJobGetCommand(), newServicesJobListCommand())
	return cmd
}

// withServicesClient runs fn with the active service plane client under the
// global timeout.
func withServicesClient(fn func(context.Context, servicesSDK.Client) error) error {
	client, err := servicesClientFactory()
	if err != nil {
		return formatError(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	if err := fn(ctx, client); err != nil {
		return formatError(err)
	}
	return nil
}

func newServicesJobDeployCommand() *cobra.Command {
	var manifest string
	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy a signed job manifest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			signed, err := readSignedManifest(manifest)
			if err != nil {
				return formatError(err)
			}
			return withServicesClient(func(ctx context.Context, c servicesSDK.Client) error {
				rec, err := c.DeployJob(ctx, (*servicesSDK.SignedJob)(signed))
				if err != nil {
					return err
				}
				return writeServicesJob(cmd.OutOrStdout(), rec)
			})
		},
	}
	cmd.Flags().StringVar(&manifest, "manifest", "", "Signed job manifest JSON file, or - for stdin (required)")
	return cmd
}

func newServicesJobUndeployCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "undeploy NAME",
		Short: "Remove a job and revoke its grants",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withServicesClient(func(ctx context.Context, c servicesSDK.Client) error {
				if err := c.UndeployJob(ctx, args[0]); err != nil {
					return err
				}
				done := map[string]interface{}{"name": args[0], "undeployed": true}
				return writeServicesOutput(cmd.OutOrStdout(), done, func(tw io.Writer) {
					fmt.Fprintf(tw, "Undeployed job:\t%s\n", args[0])
				})
			})
		},
	}
}

func newServicesJobGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get NAME",
		Short: "Show a deployed job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withServicesClient(func(ctx context.Context, c servicesSDK.Client) error {
				rec, err := c.GetJob(ctx, args[0])
				if err != nil {
					return err
				}
				return writeServicesJob(cmd.OutOrStdout(), rec)
			})
		},
	}
}

func newServicesJobListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List your tenant's jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withServicesClient(func(ctx context.Context, c servicesSDK.Client) error {
				recs, err := c.ListJobs(ctx)
				if err != nil {
					return err
				}
				views := make([]servicesJobView, 0, len(recs))
				for _, rec := range recs {
					views = append(views, servicesJobView{rec})
				}
				return writeServicesOutput(cmd.OutOrStdout(), views, func(tw io.Writer) {
					fmt.Fprintln(tw, "NAME\tRUNS\tSCHEDULER JOB\tUPDATED")
					for _, rec := range recs {
						fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", rec.Name, rec.Runs, rec.SchedulerJob, rec.UpdatedAt.Format(time.RFC3339))
					}
				})
			})
		},
	}
}

// servicesJobView is a job record as the CLI prints it.
type servicesJobView struct{ *servicesSDK.JobRecord }

// MarshalYAML gives the YAML output the JSON output's keys and its manifest as
// an object; the encoder would write the manifest's raw JSON as a byte list.
func (v servicesJobView) MarshalYAML() (interface{}, error) {
	raw, err := json.Marshal(v.JobRecord)
	if err != nil {
		return nil, fmt.Errorf("encode job %s: %w", v.Name, err)
	}
	// JSON is YAML, and the YAML decoder keeps integers exact.
	var out map[string]interface{}
	if err := yaml.NewDecoder(bytes.NewReader(raw)).Decode(&out); err != nil {
		return nil, fmt.Errorf("encode job %s: %w", v.Name, err)
	}
	return out, nil
}

func writeServicesJob(w io.Writer, rec *servicesSDK.JobRecord) error {
	return writeServicesOutput(w, servicesJobView{rec}, func(tw io.Writer) {
		fmt.Fprintf(tw, "Name:\t%s\n", rec.Name)
		fmt.Fprintf(tw, "Tenant:\t%s\n", rec.Tenant)
		fmt.Fprintf(tw, "Generation:\t%s\n", rec.Generation)
		fmt.Fprintf(tw, "Runs:\t%d\n", rec.Runs)
		fmt.Fprintf(tw, "Scheduler job:\t%d\n", rec.SchedulerJob)
		fmt.Fprintf(tw, "Signing key:\t%s\n", rec.KeyID)
		fmt.Fprintf(tw, "Created:\t%s\n", rec.CreatedAt.Format(time.RFC3339))
		fmt.Fprintf(tw, "Updated:\t%s\n", rec.UpdatedAt.Format(time.RFC3339))
		if len(rec.Grants) > 0 {
			fmt.Fprintf(tw, "Grants:\t%s\n", formatServicesGrants(rec.Grants))
		}
	})
}
