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
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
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
			// The output format is checked before the put: a typo must not
			// report failure after the policy has been applied.
			if _, err := cli.ParseOutputFormat(policyOutputFmt); err != nil {
				return err
			}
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
			if _, err := cli.ParseOutputFormat(policyOutputFmt); err != nil {
				return err
			}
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
	outputFmt, err := cli.ParseOutputFormat(format)
	if err != nil {
		return err
	}
	if outputFmt == cli.OutputFormatYAML {
		return writePolicyDocumentYAML(doc, w)
	}
	if done, err := writeStructured(doc, format, w); done || err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TENANT\tKIND\tNAME\tVERSION\tKEY_ID")
	fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", doc.Tenant, doc.Kind, doc.Name, doc.Version, doc.KeyID)
	return tw.Flush()
}

// policyDocumentYAML is the YAML view of a document: the spec is a decoded
// YAML node (a mapping for an object spec), not the raw JSON bytes, so its
// fields are addressable (spec.intake) and its integer tokens keep their
// exact digits.
type policyDocumentYAML struct {
	Tenant  string     `yaml:"tenant"`
	Kind    string     `yaml:"kind"`
	Name    string     `yaml:"name"`
	Version uint64     `yaml:"version"`
	Spec    *yaml.Node `yaml:"spec"`
	KeyID   string     `yaml:"key_id,omitempty"`
}

func writePolicyDocumentYAML(doc *policydocuments.Document, w io.Writer) error {
	out := policyDocumentYAML{Tenant: doc.Tenant, Kind: doc.Kind, Name: doc.Name, Version: doc.Version, KeyID: doc.KeyID}
	if len(doc.Spec) > 0 {
		// JSON is YAML: decoding the spec into a node keeps its structure
		// and its scalar tokens as written.
		var node yaml.Node
		if err := yaml.Unmarshal(doc.Spec, &node); err != nil {
			return fmt.Errorf("policy document spec: %w", err)
		}
		if node.Kind == yaml.DocumentNode && len(node.Content) == 1 {
			out.Spec = node.Content[0]
			blockStyle(out.Spec)
		}
	}
	return yaml.NewEncoder(w).Encode(out)
}

// blockStyle renders the node's collections in block style rather than the
// JSON flow style they were decoded from; scalars keep their tags.
func blockStyle(n *yaml.Node) {
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		n.Style = 0
	}
	if n.Kind == yaml.ScalarNode && n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		n.Style = 0
	}
	for _, c := range n.Content {
		blockStyle(c)
	}
}
