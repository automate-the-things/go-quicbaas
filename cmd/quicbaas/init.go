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

// Package main provides Init / Ceremony CLI commands for QuicBaaS.
//
// The "init" command group hosts the post-bootstrap ceremony verbs that
// turn a fresh-started QuicBaaS into an operational system. The verb
// set mirrors xkmsctl init verb-for-verb so operators get a single,
// consistent surface across QuicBaaS / XKMS / qrdb clients.
//
// Verbs:
//
//	status                   Show the current ceremony state
//	claim-cert               Two-step certificate claim (begin then complete)
//	claim-share              Claim the officer's Shamir share (challenge-response)
//	sign-csr                 SO-authorised CSR signing
//	enroll-external-officer  Enrol an officer whose key material is held externally
//
// All commands route through the SDK CeremonyClient
// (sdk/go.Client.BarrierCeremony()), which speaks to the
// /api/v1/init/* REST surface (or the protocol-equivalent
// gRPC/QUIC/Unix/MCP/embedded endpoint). No transport-specific code
// lives in this file.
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

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/secure"
)

// =============================================================================
// init command flags
// =============================================================================

var (
	initServer       string
	initSPKIPin      string
	initUsername     string
	initCSRKeyPath   string
	initOutputPath   string
	initSOPin        string
	initCSRPath      string
	initRole         string
	initCertPath     string
	initPubKeyPath   string
	initShareIndex   int
	initAuthFactor   string
	initOutputFmt    string
	validAuthFactors = map[string]struct{}{"mtls": {}, "webauthn": {}, "piv": {}}
)

// =============================================================================
// CeremonyClient interface and factory
// =============================================================================

// CeremonyClient is the subset of the qrdb transport.CeremonyClient
// surface the CLI needs. The CLI never instantiates this directly;
// instead it goes through ceremonyClientFactory which wraps the SDK
// BarrierCeremony() call. Tests substitute their own factory to inject
// mocks.
type CeremonyClient interface {
	CeremonyInitialize(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error)
	CeremonyStatus(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error)
	CeremonySignCSR(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error)
}

// CeremonyClientFactory creates CeremonyClient instances.
type CeremonyClientFactory func() (CeremonyClient, error)

// ceremonyClientFactory creates CeremonyClient instances. Defaults to the
// SDK-backed implementation; tests override this for injection.
var ceremonyClientFactory CeremonyClientFactory = createSDKCeremonyClient

// createSDKCeremonyClient returns the SDK CeremonyClient. The SDK chooses
// the active transport (grpc, rest, quic, unix, mcp, embedded) per the
// global --transport flag.
func createSDKCeremonyClient() (CeremonyClient, error) {
	sdk, err := sdkClientFactory()
	if err != nil {
		return nil, err
	}
	return sdk.Security().Ceremony()
}

// =============================================================================
// Errors
// =============================================================================

// InitInvalidAuthFactorError is returned when --auth-factor is not one
// of mtls / webauthn / piv.
type InitInvalidAuthFactorError struct {
	Got string
}

// Error returns a human-readable description.
func (e *InitInvalidAuthFactorError) Error() string {
	return "init enroll-external-officer: invalid --auth-factor " + e.Got +
		" (must be one of mtls, webauthn, piv)"
}

// InitWriteFileError is returned when claim-cert / claim-share cannot
// write its output file.
type InitWriteFileError struct {
	Path string
	Err  error
}

// Error returns a human-readable description.
func (e *InitWriteFileError) Error() string {
	return "init: failed to write output to " + e.Path + ": " + e.Err.Error()
}

// Unwrap returns the wrapped error.
func (e *InitWriteFileError) Unwrap() error { return e.Err }

// =============================================================================
// Command tree
// =============================================================================

// newInitCommand creates the canonical "init" command group.
//
// IMPORTANT: This is the post-Phase-12 canonical surface. It coexists
// with the legacy single-call "quicbaas init" (canonical.go's
// newCanonicalInitCmd). The legacy single-call form is registered
// directly on rootCmd; this group is registered as the CLI surface
// users reach via 'quicbaas init <subcommand>'.
//
// Cobra resolves a subcommand path before falling back to the parent's
// RunE, so registering this group under the same Use as the legacy
// single-call form does not work. Phase 12 attaches THIS group under
// rootCmd while the legacy single-call form is reachable via
// 'quicbaas init-bundle' if a future phase decides to keep it.
func newInitCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Bootstrap-time ceremony commands (status, officer, sign-csr, ...)",
		Long: `Bootstrap-time ceremony commands.

These commands drive the initialization ceremony against a RUNNING daemon.
The verb set mirrors xkmsctl init.

For an M-of-N (shamir) barrier the daemon boots SEALED and serves these
verbs from its sealed window. The order follows go-qrdb's Security Officer
distribution model — shares are never written to disk and are released to
each officer exactly once, live, over their own mTLS certificate:

  1. officer register        Enrol each officer's CSR (returns their cert,
                             never share bytes)
  2. initialize              Run the ceremony: split the secret and seal one
                             share per officer

Verbs:
  initialize               Run the initialization ceremony
  status                   Show the current ceremony state
  officer register|list
                           Manage Security Officer enrolment
  sign-csr                 SO-authorised CSR signing`,
	}

	cmd.PersistentFlags().StringVar(&initOutputFmt, "output", "table",
		"Output format (json, yaml, table)")

	cmd.AddCommand(newInitInitializeCommand())
	cmd.AddCommand(newInitStatusCommand())
	cmd.AddCommand(newInitOfficerCommand())
	cmd.AddCommand(newInitSignCSRCommand())

	return cmd
}

// =============================================================================
// status
// =============================================================================

// newInitStatusCommand builds 'quicbaas init status'.
func newInitStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the current ceremony state",
		Long: `Display the current state of the initialization ceremony.

States: not_started, awaiting_officers, awaiting_shares, complete.

Example:
  quicbaas init status`,
		RunE: runInitStatusCommand,
	}
	cmd.Flags().StringVar(&initServer, "server", "",
		"Override the global --address for this call (optional)")
	return cmd
}

// runInitStatusCommand executes 'init status'.
func runInitStatusCommand(cmd *cobra.Command, _ []string) error {
	client, err := ceremonyClientFactory()
	if err != nil {
		return formatError(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	resp, err := client.CeremonyStatus(ctx)
	if err != nil {
		return formatError(err)
	}

	return formatInitStatusResponse(resp, initOutputFmt, cmd.OutOrStdout())
}

// =============================================================================
// claim-cert
// =============================================================================

// =============================================================================
// claim-share
// =============================================================================

// =============================================================================
// sign-csr
// =============================================================================

// newInitSignCSRCommand builds 'quicbaas init sign-csr'.
func newInitSignCSRCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sign-csr",
		Short: "Sign a CSR with SO authorisation",
		Long: `Submit a CSR for signing during or after the ceremony.

The Security Officer PIN authorises the operation. The signed cert is
printed to stdout (PEM).

Example:
  quicbaas init sign-csr \
      --username carol \
      --so-pin-file /run/secrets/so-pin \
      --csr carol.csr \
      --role officer`,
		RunE: runInitSignCSRCommand,
	}
	cmd.Flags().StringVar(&initUsername, "username", "",
		"Officer username (required)")
	addPINFlags(cmd, "required; ", soPINInput(&initSOPin))
	cmd.Flags().StringVar(&initCSRPath, "csr", "",
		"Path to the PEM-encoded CSR (required)")
	cmd.Flags().StringVar(&initRole, "role", "",
		"Role to assign to the issued cert (required)")
	return cmd
}

// runInitSignCSRCommand executes 'init sign-csr'.
func runInitSignCSRCommand(cmd *cobra.Command, _ []string) error {
	if initUsername == "" {
		return errors.Newf(errors.ErrInvalidInput, "init.sign-csr", "--username is required")
	}
	pins, release, err := resolvePINs(cmd, "init.sign-csr", soPINInput(&initSOPin))
	if err != nil {
		return formatError(err)
	}
	defer release()
	if !pins.has(0) {
		return errors.Newf(errors.ErrInvalidInput, "init.sign-csr",
			"--so-pin is required (or --so-pin-file, or set "+soPINEnv+")")
	}
	if initCSRPath == "" {
		return errors.Newf(errors.ErrInvalidInput, "init.sign-csr", "--csr is required")
	}
	if initRole == "" {
		return errors.Newf(errors.ErrInvalidInput, "init.sign-csr", "--role is required")
	}

	csrPEM, err := os.ReadFile(initCSRPath)
	if err != nil {
		return formatError(errors.Wrapf(err, errors.ErrInvalidInput,
			"init.sign-csr", "failed to read CSR file %s", initCSRPath))
	}

	client, err := ceremonyClientFactory()
	if err != nil {
		return formatError(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// The SO PIN travels in the request's SOPin field only; the transport
	// scopes it to this one ceremony call. Binding it to ctx would also put
	// it on the handshake and login requests the transport makes first.
	soPin := pins.field(0)
	defer secure.Wipe(soPin)
	resp, err := client.CeremonySignCSR(ctx, &qrdbtransport.SignCSRInitRequest{
		Username: initUsername,
		SOPin:    soPin,
		CSRPEM:   string(csrPEM),
		Role:     initRole,
	})
	if err != nil {
		return formatError(err)
	}

	fmt.Fprint(cmd.OutOrStdout(), resp.CertPEM)
	return nil
}

// =============================================================================
// enroll-external-officer
// =============================================================================

// =============================================================================
// helpers
// =============================================================================

// writeFileSecure writes data to path with mode 0600.
func writeFileSecure(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return &InitWriteFileError{Path: path, Err: err}
	}
	return nil
}

// formatInitStatusResponse renders a CeremonyStatusResponse.
func formatInitStatusResponse(resp *qrdbtransport.CeremonyStatusResponse, format string, w io.Writer) error {
	outputFormat, err := cli.ParseOutputFormat(format)
	if err != nil {
		return err
	}

	switch outputFormat {
	case cli.OutputFormatJSON:
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(map[string]interface{}{
			"state":    resp.State,
			"spki_pin": resp.SPKIPin,
		})
	case cli.OutputFormatTable:
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "CEREMONY STATUS\n")
		fmt.Fprintf(tw, "%s\n", strings.Repeat("=", 60))
		fmt.Fprintf(tw, "State:\t%s\n", resp.State)
		if resp.SPKIPin != "" {
			fmt.Fprintf(tw, "SPKI Pin:\t%s\n", resp.SPKIPin)
		}
		return tw.Flush()
	default:
		fmt.Fprintf(w, "State: %s\n", resp.State)
		if resp.SPKIPin != "" {
			fmt.Fprintf(w, "SPKI Pin: %s\n", resp.SPKIPin)
		}
		return nil
	}
}
