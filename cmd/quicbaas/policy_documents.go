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
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/policydocuments"
)

// PolicyDocumentsClientFactory builds the policy documents client the policy
// commands use; tests replace it with a fake.
type PolicyDocumentsClientFactory func() (policydocuments.Client, error)

var policyDocumentsClientFactory PolicyDocumentsClientFactory = createSDKPolicyDocumentsClient

var (
	policyOutputFmt string
	policyVersion   uint64
	policySpec      string
	policyFile      string
)

func createSDKPolicyDocumentsClient() (policydocuments.Client, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.PolicyDocuments(), nil
}

// PolicySpecSourceError reports that put was given both or neither of
// --spec and --file.
type PolicySpecSourceError struct {
	Both bool
}

func (e *PolicySpecSourceError) Error() string {
	if e.Both {
		return "policy put: give the spec with --spec or --file, not both"
	}
	return "policy put: a spec is required (--spec or --file)"
}

// Unwrap answers nil: the error has no cause.
func (e *PolicySpecSourceError) Unwrap() error { return nil }

// PolicySpecFileError reports a spec file that cannot be read.
type PolicySpecFileError struct {
	Path string
	Err  error
}

func (e *PolicySpecFileError) Error() string {
	return fmt.Sprintf("policy put: read spec file %q: %v", e.Path, e.Err)
}

// Unwrap answers the read failure.
func (e *PolicySpecFileError) Unwrap() error { return e.Err }

// PolicySpecJSONError reports a spec that is not valid JSON.
type PolicySpecJSONError struct {
	Source string
}

func (e *PolicySpecJSONError) Error() string {
	return fmt.Sprintf("policy put: the spec from %s is not valid JSON", e.Source)
}

// Unwrap answers nil: the error has no cause.
func (e *PolicySpecJSONError) Unwrap() error { return nil }

func newPolicyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Put and get signed policy documents",
	}
	cmd.PersistentFlags().StringVarP(&policyOutputFmt, "output", "o", "table", "Output format (table|json|yaml)")
	cmd.AddCommand(newPolicyPutCommand(), newPolicyGetCommand())
	return cmd
}

func newPolicyPutCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "put <kind> <name>",
		Short: "Store a policy document; the server signs it",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec, err := readPolicySpec(policySpec, policyFile)
			if err != nil {
				return err
			}
			return withPolicyDocumentsClient(func(ctx context.Context, client policydocuments.Client) error {
				doc, err := client.Put(ctx, &policydocuments.PutRequest{
					TenantID: globalTenantID, Kind: args[0], Name: args[1],
					Version: policyVersion, Spec: spec,
				})
				if err != nil {
					return err
				}
				return writePolicyDocument(doc, policyOutputFmt, cmd.OutOrStdout())
			})
		},
	}
	cmd.Flags().Uint64Var(&policyVersion, "version", 0, "Document version; must advance the stored version")
	cmd.Flags().StringVar(&policySpec, "spec", "", "Document spec as inline JSON")
	cmd.Flags().StringVarP(&policyFile, "file", "f", "", "Read the document spec from a JSON file")
	return cmd
}

func newPolicyGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get <kind> <name>",
		Short: "Read a policy document",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withPolicyDocumentsClient(func(ctx context.Context, client policydocuments.Client) error {
				doc, err := client.Get(ctx, &policydocuments.GetRequest{
					TenantID: globalTenantID, Kind: args[0], Name: args[1],
				})
				if err != nil {
					return err
				}
				return writePolicyDocument(doc, policyOutputFmt, cmd.OutOrStdout())
			})
		},
	}
}

// readPolicySpec answers the spec from exactly one of the inline flag and
// the file, checked to be JSON.
func readPolicySpec(inline, path string) (json.RawMessage, error) {
	switch {
	case inline != "" && path != "":
		return nil, &PolicySpecSourceError{Both: true}
	case inline == "" && path == "":
		return nil, &PolicySpecSourceError{}
	}
	raw, source := []byte(inline), "--spec"
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, &PolicySpecFileError{Path: path, Err: err}
		}
		raw, source = data, "--file"
	}
	if !json.Valid(raw) {
		return nil, &PolicySpecJSONError{Source: source}
	}
	return json.RawMessage(raw), nil
}

func withPolicyDocumentsClient(fn func(ctx context.Context, client policydocuments.Client) error) error {
	client, err := policyDocumentsClientFactory()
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

func writePolicyDocument(doc *policydocuments.Document, format string, w io.Writer) error {
	if done, err := writeStructured(doc, format, w); done || err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TENANT\tKIND\tNAME\tVERSION\tKEY_ID")
	fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", doc.Tenant, doc.Kind, doc.Name, doc.Version, doc.KeyID)
	return tw.Flush()
}
