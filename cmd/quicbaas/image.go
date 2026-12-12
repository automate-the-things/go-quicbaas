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
	"regexp"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// =============================================================================
// OCI image registry commands
// =============================================================================

// imagesClientFactory creates the OCI registry client. Defaults to
// createSDKImagesClient.
var imagesClientFactory func() (*quicbaas.ImagesClient, error) = createSDKImagesClient

// createSDKImagesClient returns the active SDK client's OCI registry client.
func createSDKImagesClient() (*quicbaas.ImagesClient, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Compute().Images()
}

// imageDigestRE is the digest form the CLI accepts: sha256 or sha512 in
// lower-case hex, checked before any request.
var imageDigestRE = regexp.MustCompile(`^(sha256:[a-f0-9]{64}|sha512:[a-f0-9]{128})$`)

// ImageCommandError is a registry call that failed; it wraps the SDK error.
type ImageCommandError struct {
	// Op is the command, e.g. "manifest get".
	Op string
	// Err is the SDK error.
	Err error
}

func (e *ImageCommandError) Error() string { return "image " + e.Op + ": " + e.Err.Error() }

// Unwrap returns the SDK error.
func (e *ImageCommandError) Unwrap() error { return e.Err }

// InvalidImageDigestError is a digest argument that is not
// <algorithm>:<hex>.
type InvalidImageDigestError struct {
	// Value is the argument given.
	Value string
}

func (e *InvalidImageDigestError) Error() string {
	return fmt.Sprintf("invalid digest %q: want sha256:<64 hex> or sha512:<128 hex>", e.Value)
}

// ImageFileError is a file named by a flag that could not be read or written.
type ImageFileError struct {
	// Flag is the flag that named the file.
	Flag string
	// Path is the file.
	Path string
	// Cause is the I/O error.
	Cause error
}

func (e *ImageFileError) Error() string {
	return fmt.Sprintf("--%s %s: %v", e.Flag, e.Path, e.Cause)
}

// Unwrap returns the I/O error.
func (e *ImageFileError) Unwrap() error { return e.Cause }

// imageCLI holds one command tree's flags, so every newImageCommand starts
// from the defaults.
type imageCLI struct {
	output       string
	file         string
	out          string
	mediaType    string
	artifactType string
}

// newImageCommand builds `quicbaas image`, the OCI image registry commands.
func newImageCommand() *cobra.Command {
	c := &imageCLI{}
	cmd := &cobra.Command{
		Use:   "image",
		Short: "OCI image registry: repositories, tags, blobs, manifests and referrers",
		Long: `Work with the node's OCI distribution registry (/v2/) through the SDK.

Blobs and manifests are addressed by repository name; manifests by tag or
digest. Digests are sha256:<hex> or sha512:<hex>.`,
	}
	cmd.PersistentFlags().StringVar(&c.output, "output", "table", "Output format (json, yaml, table)")

	cmd.AddCommand(
		&cobra.Command{
			Use:   "catalog",
			Short: "List the repositories",
			Args:  cobra.NoArgs,
			RunE:  c.runCatalog,
		},
		&cobra.Command{
			Use:   "tags <name>",
			Short: "List a repository's tags",
			Args:  cobra.ExactArgs(1),
			RunE:  c.runTags,
		},
		c.blobCommand(),
		c.manifestCommand(),
		c.referrersCommand(),
	)
	return cmd
}

func (c *imageCLI) blobCommand() *cobra.Command {
	blob := &cobra.Command{Use: "blob", Short: "Push and pull blobs"}
	push := &cobra.Command{
		Use:   "push <name> --file <path>",
		Short: "Push a file as a blob and print its digest",
		Args:  cobra.ExactArgs(1),
		RunE:  c.runBlobPush,
	}
	push.Flags().StringVar(&c.file, "file", "", "File to push")
	_ = push.MarkFlagRequired("file")
	pull := &cobra.Command{
		Use:   "pull <name> <digest>",
		Short: "Pull a blob to --out, or to standard output",
		Args:  cobra.ExactArgs(2),
		RunE:  c.runBlobPull,
	}
	pull.Flags().StringVar(&c.out, "out", "", "File to write the blob to (default standard output)")
	blob.AddCommand(push, pull)
	return blob
}

func (c *imageCLI) manifestCommand() *cobra.Command {
	manifest := &cobra.Command{Use: "manifest", Short: "Put, get and delete manifests"}
	put := &cobra.Command{
		Use:   "put <name> <reference> --file <path> --media-type <type>",
		Short: "Put a manifest under a tag or digest",
		Args:  cobra.ExactArgs(2),
		RunE:  c.runManifestPut,
	}
	put.Flags().StringVar(&c.file, "file", "", "Manifest file")
	put.Flags().StringVar(&c.mediaType, "media-type", "", "Manifest media type, e.g. application/vnd.oci.image.manifest.v1+json")
	_ = put.MarkFlagRequired("file")
	_ = put.MarkFlagRequired("media-type")
	get := &cobra.Command{
		Use:   "get <name> <reference>",
		Short: "Get a manifest; with --out, write it there and print its digest and media type",
		Args:  cobra.ExactArgs(2),
		RunE:  c.runManifestGet,
	}
	get.Flags().StringVar(&c.out, "out", "", "File to write the manifest to (default standard output)")
	del := &cobra.Command{
		Use:   "delete <name> <reference>",
		Short: "Delete a manifest",
		Args:  cobra.ExactArgs(2),
		RunE:  c.runManifestDelete,
	}
	manifest.AddCommand(put, get, del)
	return manifest
}

func (c *imageCLI) referrersCommand() *cobra.Command {
	referrers := &cobra.Command{
		Use:   "referrers <name> <digest>",
		Short: "List the manifests whose subject is the digest",
		Args:  cobra.ExactArgs(2),
		RunE:  c.runReferrers,
	}
	referrers.Flags().StringVar(&c.artifactType, "artifact-type", "", "Only referrers of this artifact type")
	return referrers
}

// run checks the output format, then calls fn with a client and a context
// bounded by the global timeout; an SDK error comes back as an
// ImageCommandError.
func (c *imageCLI) run(op string, fn func(context.Context, *quicbaas.ImagesClient) error) error {
	if _, err := cli.ParseOutputFormat(c.output); err != nil {
		return formatError(err)
	}
	client, err := imagesClientFactory()
	if err != nil {
		return formatError(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()
	if err := fn(ctx, client); err != nil {
		return formatError(&ImageCommandError{Op: op, Err: err})
	}
	return nil
}

// write renders v as JSON or YAML, or through table.
func (c *imageCLI) write(w io.Writer, v interface{}, table func(io.Writer)) error {
	format, err := cli.ParseOutputFormat(c.output)
	if err != nil {
		return err
	}
	switch format {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(v)
	case cli.OutputFormatYAML:
		return yaml.NewEncoder(w).Encode(v)
	default:
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		table(tw)
		return tw.Flush()
	}
}

func checkImageDigest(digest string) error {
	if !imageDigestRE.MatchString(digest) {
		return formatError(&InvalidImageDigestError{Value: digest})
	}
	return nil
}

func (c *imageCLI) readFile() ([]byte, error) {
	b, err := os.ReadFile(c.file)
	if err != nil {
		return nil, formatError(&ImageFileError{Flag: "file", Path: c.file, Cause: err})
	}
	return b, nil
}

// emit writes content to --out, or to standard output when --out is unset.
func (c *imageCLI) emit(cmd *cobra.Command, content []byte) error {
	if c.out == "" {
		_, err := cmd.OutOrStdout().Write(content)
		return err
	}
	if err := os.WriteFile(c.out, content, 0o600); err != nil {
		return &ImageFileError{Flag: "out", Path: c.out, Cause: err}
	}
	return nil
}

func (c *imageCLI) runCatalog(cmd *cobra.Command, _ []string) error {
	return c.run("catalog", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		repos, err := client.Catalog(ctx)
		if err != nil {
			return err
		}
		if repos == nil {
			repos = []string{}
		}
		return c.write(cmd.OutOrStdout(), repos, func(w io.Writer) {
			fmt.Fprintln(w, "REPOSITORY")
			for _, r := range repos {
				fmt.Fprintln(w, r)
			}
		})
	})
}

func (c *imageCLI) runTags(cmd *cobra.Command, args []string) error {
	return c.run("tags", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		tags, err := client.Tags(ctx, args[0])
		if err != nil {
			return err
		}
		if tags == nil {
			tags = []string{}
		}
		return c.write(cmd.OutOrStdout(), tags, func(w io.Writer) {
			fmt.Fprintln(w, "TAG")
			for _, t := range tags {
				fmt.Fprintln(w, t)
			}
		})
	})
}

// imageDigestOutput is the result of a push or delete.
type imageDigestOutput struct {
	Name      string `json:"name" yaml:"name"`
	Reference string `json:"reference,omitempty" yaml:"reference,omitempty"`
	Digest    string `json:"digest" yaml:"digest"`
	MediaType string `json:"mediaType,omitempty" yaml:"mediaType,omitempty"`
	Subject   string `json:"subject,omitempty" yaml:"subject,omitempty"`
	Size      int    `json:"size,omitempty" yaml:"size,omitempty"`
}

func (c *imageCLI) writeDigest(cmd *cobra.Command, o imageDigestOutput) error {
	return c.write(cmd.OutOrStdout(), o, func(w io.Writer) {
		fmt.Fprintln(w, "NAME\tREFERENCE\tDIGEST\tMEDIA TYPE\tSUBJECT\tSIZE")
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\n", o.Name, o.Reference, o.Digest, o.MediaType, o.Subject, o.Size)
	})
}

func (c *imageCLI) runBlobPush(cmd *cobra.Command, args []string) error {
	content, err := c.readFile()
	if err != nil {
		return err
	}
	return c.run("blob push", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		digest, err := client.PushBlob(ctx, args[0], content)
		if err != nil {
			return err
		}
		return c.writeDigest(cmd, imageDigestOutput{Name: args[0], Digest: digest, Size: len(content)})
	})
}

func (c *imageCLI) runBlobPull(cmd *cobra.Command, args []string) error {
	if err := checkImageDigest(args[1]); err != nil {
		return err
	}
	return c.run("blob pull", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		content, err := client.GetBlob(ctx, args[0], args[1])
		if err != nil {
			return err
		}
		return c.emit(cmd, content)
	})
}

func (c *imageCLI) runManifestPut(cmd *cobra.Command, args []string) error {
	body, err := c.readFile()
	if err != nil {
		return err
	}
	return c.run("manifest put", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		pushed, err := client.PutManifest(ctx, args[0], args[1], c.mediaType, body)
		if err != nil {
			return err
		}
		return c.writeDigest(cmd, imageDigestOutput{
			Name: args[0], Reference: args[1], Digest: pushed.Digest,
			MediaType: c.mediaType, Subject: pushed.Subject, Size: len(body),
		})
	})
}

func (c *imageCLI) runManifestGet(cmd *cobra.Command, args []string) error {
	return c.run("manifest get", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		m, err := client.GetManifest(ctx, args[0], args[1])
		if err != nil {
			return err
		}
		if err := c.emit(cmd, m.Body); err != nil || c.out == "" {
			return err
		}
		return c.writeDigest(cmd, imageDigestOutput{
			Name: args[0], Reference: args[1], Digest: m.Digest, MediaType: m.MediaType, Size: len(m.Body),
		})
	})
}

func (c *imageCLI) runManifestDelete(cmd *cobra.Command, args []string) error {
	return c.run("manifest delete", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		if err := client.DeleteManifest(ctx, args[0], args[1]); err != nil {
			return err
		}
		return c.write(cmd.OutOrStdout(), imageDigestOutput{Name: args[0], Reference: args[1], Digest: args[1]}, func(w io.Writer) {
			fmt.Fprintf(w, "Deleted %s@%s\n", args[0], args[1])
		})
	})
}

// imageReferrersOutput is a referrers index as the CLI prints it.
type imageReferrersOutput struct {
	Descriptors    []imageReferrer `json:"descriptors" yaml:"descriptors"`
	FiltersApplied bool            `json:"filtersApplied" yaml:"filtersApplied"`
}

// imageReferrer is one referrer.
type imageReferrer struct {
	MediaType    string            `json:"mediaType" yaml:"mediaType"`
	Digest       string            `json:"digest" yaml:"digest"`
	Size         int64             `json:"size" yaml:"size"`
	ArtifactType string            `json:"artifactType,omitempty" yaml:"artifactType,omitempty"`
	Annotations  map[string]string `json:"annotations,omitempty" yaml:"annotations,omitempty"`
}

func (c *imageCLI) runReferrers(cmd *cobra.Command, args []string) error {
	if err := checkImageDigest(args[1]); err != nil {
		return err
	}
	return c.run("referrers", func(ctx context.Context, client *quicbaas.ImagesClient) error {
		list, err := client.Referrers(ctx, args[0], args[1], c.artifactType)
		if err != nil {
			return err
		}
		out := imageReferrersOutput{Descriptors: []imageReferrer{}, FiltersApplied: list.FiltersApplied}
		for _, d := range list.Descriptors {
			out.Descriptors = append(out.Descriptors, imageReferrer{
				MediaType: d.MediaType, Digest: d.Digest, Size: d.Size,
				ArtifactType: d.ArtifactType, Annotations: d.Annotations,
			})
		}
		return c.write(cmd.OutOrStdout(), out, func(w io.Writer) {
			fmt.Fprintln(w, "DIGEST\tARTIFACT TYPE\tMEDIA TYPE\tSIZE")
			for _, d := range out.Descriptors {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", d.Digest, d.ArtifactType, d.MediaType, d.Size)
			}
		})
	})
}
