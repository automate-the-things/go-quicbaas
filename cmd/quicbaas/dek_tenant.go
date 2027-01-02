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

// dek_tenant.go implements `quicbaas dek tenant` — the caller's tenant DEK
// keyring held by go-qrdb (status, rotate, retire), reached through
// Security().TenantDEK(). The server accepts only the caller's own tenant,
// so every request carries an empty TenantID and there is no --tenant flag.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/secure"
)

// SDKTenantDEKClientFactory returns the caller's tenant DEK keyring client.
type SDKTenantDEKClientFactory func() (quicbaas.QRDBDEKClient, error)

// sdkTenantDEKClientFactory is swapped by tests.
var sdkTenantDEKClientFactory SDKTenantDEKClientFactory = createSDKTenantDEKClient

// dekTenantRetireVersion is the --version flag of `dek tenant retire`.
var dekTenantRetireVersion uint64

// Flags of the encrypt, decrypt and rewrap verbs.
var (
	dekTenantPlaintext string
	// dekTenantPlaintextStdin reads the data to seal from stdin.
	dekTenantPlaintextStdin bool
	// dekTenantPlaintextFile reads the data to seal from a file.
	dekTenantPlaintextFile string

	dekTenantCiphertextStdin bool
	dekTenantCiphertextFile  string
	dekTenantCiphertext      string
	dekTenantAAD             string
)

func createSDKTenantDEKClient() (quicbaas.QRDBDEKClient, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Security().TenantDEK()
}

func newDEKTenantCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tenant",
		Short: "Per-tenant DEK keyring of the caller's tenant",
		Long: `Per-tenant DEK keyring of the caller's tenant, held by the database.

Verbs:
  status   Show the keyring's algorithm, current version and versions
  rotate   Create a new current keyring version
  retire   Retire one keyring version (--version N)
  encrypt  Seal data under the current version (--plaintext, --aad)
  decrypt  Open a ciphertext (--ciphertext, --ciphertext-file or --ciphertext-stdin, --aad)
  rewrap   Re-seal a ciphertext under the current version (--ciphertext, --ciphertext-file or --ciphertext-stdin, --aad)

The server acts only on the caller's own tenant.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newDEKTenantStatusCommand())
	cmd.AddCommand(newDEKTenantRotateCommand())
	cmd.AddCommand(newDEKTenantRetireCommand())
	cmd.AddCommand(newDEKTenantEncryptCommand())
	cmd.AddCommand(newDEKTenantDecryptCommand())
	cmd.AddCommand(newDEKTenantRewrapCommand())
	return cmd
}

func newDEKTenantStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the caller's tenant DEK keyring",
		Example: `  quicbaas dek tenant status
  quicbaas dek tenant status --output json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDEKTenant(cmd, "status", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKStatusResponse, error) {
				return c.TenantDEKStatus(ctx, &qrdbtransport.TenantDEKRequest{})
			})
		},
	}
}

func newDEKTenantRotateCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "rotate",
		Short:   "Rotate the caller's tenant DEK keyring to a new version",
		Example: `  quicbaas dek tenant rotate`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDEKTenant(cmd, "rotate", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKStatusResponse, error) {
				return c.TenantDEKRotate(ctx, &qrdbtransport.TenantDEKRequest{})
			})
		},
	}
}

func newDEKTenantRetireCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "retire",
		Short:   "Retire one version of the caller's tenant DEK keyring",
		Example: `  quicbaas dek tenant retire --version 2`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			version := dekTenantRetireVersion
			if version == 0 {
				return formatError(&DEKFlagInvalidError{Verb: "tenant retire", Flag: "version", Reason: "must be a positive keyring version"})
			}
			return runDEKTenant(cmd, "retire", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKStatusResponse, error) {
				return c.TenantDEKRetire(ctx, &qrdbtransport.TenantDEKRetireRequest{Version: version})
			})
		},
	}
	cmd.Flags().Uint64Var(&dekTenantRetireVersion, "version", 0, "Keyring version to retire (required, > 0)")
	return cmd
}

// runDEKTenant resolves the client, runs call with the global timeout and
// prints the keyring status in the --output format.
func runDEKTenant(cmd *cobra.Command, verb string,
	call func(context.Context, quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKStatusResponse, error)) error {
	return runDEKTenantCall(cmd, verb, call, formatTenantDEKStatus)
}

// runDEKTenantCall resolves the keyring client, runs one verb under the
// global timeout and prints its result. Errors carry the verb.
func runDEKTenantCall[T any](cmd *cobra.Command, verb string,
	call func(context.Context, quicbaas.QRDBDEKClient) (T, error),
	format func(T, string, io.Writer) error) error {
	if _, err := cli.ParseOutputFormat(dekOutputFmt); err != nil {
		return formatError(fmt.Errorf("dek tenant %s: %w", verb, err))
	}
	client, err := sdkTenantDEKClientFactory()
	if err != nil {
		return formatError(fmt.Errorf("dek tenant %s: %w", verb, err))
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	resp, err := call(ctx, client)
	if err != nil {
		return formatError(fmt.Errorf("dek tenant %s: %w", verb, err))
	}
	return format(resp, dekOutputFmt, cmd.OutOrStdout())
}

// DEKTenantEmbeddedRefusedError refuses a verb that produces ciphertext on the
// embedded transport: the CLI's embedded node keeps its keyring in a temporary
// directory that is removed when the command exits, so the ciphertext could
// never be opened again.
type DEKTenantEmbeddedRefusedError struct {
	Verb string
}

func (e *DEKTenantEmbeddedRefusedError) Error() string {
	return "dek tenant " + e.Verb + " is refused on the embedded transport: its keyring is discarded when the command exits, so the ciphertext could never be decrypted; use a server transport"
}

// refuseEmbeddedCiphertextVerb refuses verb before any client is built when
// the selected transport is the CLI's disposable embedded node.
func refuseEmbeddedCiphertextVerb(verb string) error {
	if tr, _ := selectTransport(); tr == "embedded" {
		return formatError(&DEKTenantEmbeddedRefusedError{Verb: verb})
	}
	return nil
}

// tenantDEKCiphertext decodes the base64 --ciphertext flag of verb.
func tenantDEKCiphertext(cmd *cobra.Command, verb string) ([]byte, error) {
	text := dekTenantCiphertext
	switch {
	case dekTenantCiphertextStdin:
		raw, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, formatError(&DEKFlagInvalidError{Verb: "tenant " + verb, Flag: "ciphertext-stdin", Reason: "cannot be read: " + err.Error()})
		}
		text = string(raw)
	case cmd.Flags().Changed("ciphertext-file"):
		raw, err := os.ReadFile(filepath.Clean(dekTenantCiphertextFile))
		if err != nil {
			return nil, formatError(&DEKFlagInvalidError{Verb: "tenant " + verb, Flag: "ciphertext-file", Reason: "cannot be read: " + err.Error()})
		}
		text = string(raw)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, formatError(&DEKFlagInvalidError{Verb: "tenant " + verb, Flag: "ciphertext", Reason: "is required, or --ciphertext-file or --ciphertext-stdin (base64, as printed by dek tenant encrypt)"})
	}
	ct, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, formatError(&DEKFlagInvalidError{Verb: "tenant " + verb, Flag: "ciphertext", Reason: "must be base64: " + err.Error()})
	}
	return ct, nil
}

// addDEKTenantCiphertextSourceFlags adds the file and stdin ciphertext
// sources that decrypt and rewrap accept besides --ciphertext.
func addDEKTenantCiphertextSourceFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&dekTenantCiphertextStdin, "ciphertext-stdin", false, "Read the base64 ciphertext from stdin")
	cmd.Flags().StringVar(&dekTenantCiphertextFile, "ciphertext-file", "", "Read the base64 ciphertext from a file")
	cmd.MarkFlagsMutuallyExclusive("ciphertext", "ciphertext-stdin", "ciphertext-file")
}

// tenantDEKAAD returns the --aad flag's bytes, nil when unset.
func tenantDEKAAD() []byte {
	if dekTenantAAD == "" {
		return nil
	}
	return []byte(dekTenantAAD)
}

func newDEKTenantEncryptCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "encrypt",
		Short: "Seal data under the caller's current tenant DEK version",
		Long: `Seal data under the current version of the caller's tenant DEK keyring.

The ciphertext is printed base64-encoded. --aad, when given, is bound into the
ciphertext and must be presented unchanged to decrypt and rewrap.

The data to seal comes from exactly one of --plaintext-stdin, --plaintext-file
or --plaintext. Prefer the first two: a --plaintext value is visible in shell
history and the process list.`,
		Example: `  printf 'card 4111' | quicbaas dek tenant encrypt --plaintext-stdin --aad order-42
  quicbaas dek tenant encrypt --plaintext-file ./card.txt --output json
  quicbaas dek tenant encrypt --plaintext "card 4111" --aad order-42`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmbeddedCiphertextVerb("encrypt"); err != nil {
				return err
			}
			plaintext, err := tenantDEKPlaintext(cmd)
			if err != nil {
				return formatError(err)
			}
			// The data to seal does not outlive the request.
			defer secure.Wipe(plaintext)
			req := &qrdbtransport.TenantDEKEncryptRequest{Plaintext: plaintext, AAD: tenantDEKAAD()}
			return runDEKTenantCall(cmd, "encrypt", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKEncryptResponse, error) {
				return c.TenantDEKEncrypt(ctx, req)
			}, formatTenantDEKEncrypt)
		},
	}
	cmd.Flags().StringVar(&dekTenantPlaintext, "plaintext", "", "Data to seal; visible in shell history, prefer --plaintext-stdin or --plaintext-file")
	cmd.Flags().BoolVar(&dekTenantPlaintextStdin, "plaintext-stdin", false, "Read the data to seal from stdin")
	cmd.Flags().StringVar(&dekTenantPlaintextFile, "plaintext-file", "", "Read the data to seal from a file")
	cmd.MarkFlagsMutuallyExclusive("plaintext", "plaintext-stdin", "plaintext-file")
	cmd.Flags().StringVar(&dekTenantAAD, "aad", "", "Associated data bound into the ciphertext")
	return cmd
}

// tenantDEKPlaintext returns the data to seal from whichever of
// --plaintext-stdin, --plaintext-file or --plaintext was given. Cobra has
// already refused more than one; none is refused as required.
func tenantDEKPlaintext(cmd *cobra.Command) ([]byte, error) {
	switch {
	case dekTenantPlaintextStdin:
		value, err := readSecretValueStdin(cmd)
		if err != nil {
			return nil, &DEKFlagInvalidError{Verb: "tenant encrypt", Flag: "plaintext-stdin", Reason: "cannot be read: " + err.Error()}
		}
		return value, nil
	case cmd.Flags().Changed("plaintext-file"):
		value, err := readSecretValueFile(dekTenantPlaintextFile)
		if err != nil {
			return nil, &DEKFlagInvalidError{Verb: "tenant encrypt", Flag: "plaintext-file", Reason: "cannot be read: " + err.Error()}
		}
		return value, nil
	case cmd.Flags().Changed("plaintext"):
		return []byte(dekTenantPlaintext), nil
	default:
		return nil, &DEKFlagInvalidError{Verb: "tenant encrypt", Flag: "plaintext", Reason: "is required"}
	}
}

func newDEKTenantDecryptCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "decrypt",
		Short: "Open a ciphertext sealed under the caller's tenant DEK keyring",
		Long: "Open a ciphertext sealed under the caller's tenant DEK keyring.\n\n" +
			"The default output is the plaintext bytes exactly, with no newline added, so\n" +
			"redirecting stdout to a file preserves them. JSON and YAML output carry\n" +
			"plaintext that is not valid UTF-8 base64-encoded, with encoding: base64.\n\n" +
			"A ciphertext too long for the command line can be given with --ciphertext-file or --ciphertext-stdin.",
		Example: `  quicbaas dek tenant decrypt --ciphertext <base64> --aad order-42 > plain.bin
  quicbaas dek tenant decrypt --ciphertext-file ./card.ct --aad order-42 > plain.bin`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ct, err := tenantDEKCiphertext(cmd, "decrypt")
			if err != nil {
				return err
			}
			req := &qrdbtransport.TenantDEKDecryptRequest{Ciphertext: ct, AAD: tenantDEKAAD()}
			return runDEKTenantCall(cmd, "decrypt", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKDecryptResponse, error) {
				return c.TenantDEKDecrypt(ctx, req)
			}, func(resp *qrdbtransport.TenantDEKDecryptResponse, format string, w io.Writer) error {
				// The plaintext is wiped once it has been written, so it
				// does not linger in process memory.
				if resp != nil {
					defer secure.Wipe(resp.Plaintext)
				}
				return formatTenantDEKDecrypt(resp, format, w)
			})
		},
	}
	cmd.Flags().StringVar(&dekTenantCiphertext, "ciphertext", "", "Base64 ciphertext from dek tenant encrypt (required)")
	addDEKTenantCiphertextSourceFlags(cmd)
	cmd.Flags().StringVar(&dekTenantAAD, "aad", "", "Associated data the ciphertext was sealed with")
	return cmd
}

func newDEKTenantRewrapCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rewrap",
		Short: "Re-seal a ciphertext under the caller's current tenant DEK version",
		Long: `Re-seal a ciphertext under the current version of the caller's tenant DEK
keyring, without returning its plaintext. Rewrap existing ciphertext after a
rotate and before retiring the version it was sealed under.

A ciphertext too long for the command line can be given with --ciphertext-file or --ciphertext-stdin.`,
		Example: `  quicbaas dek tenant rewrap --ciphertext <base64> --aad order-42
  quicbaas dek tenant rewrap --ciphertext-file ./card.ct --aad order-42`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmbeddedCiphertextVerb("rewrap"); err != nil {
				return err
			}
			ct, err := tenantDEKCiphertext(cmd, "rewrap")
			if err != nil {
				return err
			}
			req := &qrdbtransport.TenantDEKRewrapRequest{Ciphertext: ct, AAD: tenantDEKAAD()}
			return runDEKTenantCall(cmd, "rewrap", func(ctx context.Context, c quicbaas.QRDBDEKClient) (*qrdbtransport.TenantDEKRewrapResponse, error) {
				return c.TenantDEKRewrap(ctx, req)
			}, formatTenantDEKRewrap)
		},
	}
	cmd.Flags().StringVar(&dekTenantCiphertext, "ciphertext", "", "Base64 ciphertext to move to the current version (required)")
	addDEKTenantCiphertextSourceFlags(cmd)
	cmd.Flags().StringVar(&dekTenantAAD, "aad", "", "Associated data the ciphertext was sealed with")
	return cmd
}

// tenantDEKSealedView is the printed form of encrypt and rewrap results:
// ciphertext base64-encoded, so JSON, YAML and text agree.
type tenantDEKSealedView struct {
	Ciphertext  string `json:"ciphertext" yaml:"ciphertext"`
	Version     uint64 `json:"version,omitempty" yaml:"version,omitempty"`
	FromVersion uint64 `json:"from_version,omitempty" yaml:"from_version,omitempty"`
	ToVersion   uint64 `json:"to_version,omitempty" yaml:"to_version,omitempty"`
}

// tenantDEKOpenedView is the printed form of a decrypt result. Binary
// (non-UTF-8) plaintext is base64-encoded, with Encoding set to "base64".
type tenantDEKOpenedView struct {
	Plaintext string `json:"plaintext" yaml:"plaintext"`
	Encoding  string `json:"encoding,omitempty" yaml:"encoding,omitempty"`
	Version   uint64 `json:"version" yaml:"version"`
}

// printTenantDEKView prints v as JSON or YAML, or prints text for the table
// and default formats.
func printTenantDEKView(v any, text string, format string, w io.Writer) error {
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
		return yaml.NewEncoder(w).Encode(v)
	default:
		_, err := fmt.Fprintln(w, text)
		return err
	}
}

func formatTenantDEKEncrypt(resp *qrdbtransport.TenantDEKEncryptResponse, format string, w io.Writer) error {
	if resp == nil {
		fmt.Fprintln(w, "(no result)")
		return nil
	}
	ct := base64.StdEncoding.EncodeToString(resp.Ciphertext)
	return printTenantDEKView(tenantDEKSealedView{Ciphertext: ct, Version: resp.Version}, ct, format, w)
}

func formatTenantDEKDecrypt(resp *qrdbtransport.TenantDEKDecryptResponse, format string, w io.Writer) error {
	if resp == nil {
		fmt.Fprintln(w, "(no result)")
		return nil
	}
	outputFmt, err := cli.ParseOutputFormat(format)
	if err != nil {
		return err
	}
	switch outputFmt {
	case cli.OutputFormatJSON, cli.OutputFormatYAML:
		view := tenantDEKOpenedView{Plaintext: string(resp.Plaintext), Version: resp.Version}
		if !utf8.Valid(resp.Plaintext) {
			view.Plaintext = base64.StdEncoding.EncodeToString(resp.Plaintext)
			view.Encoding = "base64"
		}
		return printTenantDEKView(view, "", format, w)
	default:
		_, err := w.Write(resp.Plaintext)
		return err
	}
}

func formatTenantDEKRewrap(resp *qrdbtransport.TenantDEKRewrapResponse, format string, w io.Writer) error {
	if resp == nil {
		fmt.Fprintln(w, "(no result)")
		return nil
	}
	ct := base64.StdEncoding.EncodeToString(resp.Ciphertext)
	return printTenantDEKView(tenantDEKSealedView{Ciphertext: ct, FromVersion: resp.FromVersion, ToVersion: resp.ToVersion}, ct, format, w)
}

func formatTenantDEKStatus(resp *qrdbtransport.TenantDEKStatusResponse, format string, w io.Writer) error {
	outputFmt, err := cli.ParseOutputFormat(format)
	if err != nil {
		return err
	}
	if resp == nil {
		fmt.Fprintln(w, "(no status)")
		return nil
	}

	switch outputFmt {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(resp)

	case cli.OutputFormatYAML:
		return yaml.NewEncoder(w).Encode(resp)

	case cli.OutputFormatTable:
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "Tenant:\t%s\n", resp.TenantID)
		fmt.Fprintf(tw, "Algorithm:\t%s\n", resp.Algorithm)
		fmt.Fprintf(tw, "Current Version:\t%d\n", resp.CurrentVersion)
		if len(resp.Versions) > 0 {
			fmt.Fprintf(tw, "\nVERSION\tCREATED\tRETIRED\n")
			for _, v := range resp.Versions {
				retired := "-"
				if v.RetiredAt != nil {
					retired = v.RetiredAt.UTC().Format(time.RFC3339)
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\n", v.Version, v.CreatedAt.UTC().Format(time.RFC3339), retired)
			}
		}
		return tw.Flush()

	default:
		fmt.Fprintf(w, "%s v%d (%s)\n", resp.TenantID, resp.CurrentVersion, resp.Algorithm)
		return nil
	}
}
