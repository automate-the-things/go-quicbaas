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

// dek.go implements the `quicbaas dek` CLI group. Per-tenant Data Encryption
// Keys live in the go-qrdb tenant keyring, which `quicbaas dek tenant`
// (dek_tenant.go) drives; it is the only DEK tree. The path-addressed DEK
// verbs were retired.
package main

import (
	"github.com/spf13/cobra"
)

// dekOutputFmt is the --output persistent flag of the dek group, shared by
// every verb under it.
var dekOutputFmt string

// =============================================================================
// Typed errors
// =============================================================================

// DEKArgRequiredError is returned when a dek verb is missing its positional
// argument.
type DEKArgRequiredError struct {
	Verb string
	Arg  string
}

// Error implements the error interface.
func (e *DEKArgRequiredError) Error() string {
	return "dek " + e.Verb + ": <" + e.Arg + "> argument is required"
}

// DEKFlagInvalidError is returned when a dek flag carries an unusable value.
type DEKFlagInvalidError struct {
	Verb   string
	Flag   string
	Reason string
}

// Error implements the error interface.
func (e *DEKFlagInvalidError) Error() string {
	return "dek " + e.Verb + ": --" + e.Flag + ": " + e.Reason
}

// =============================================================================
// Command tree
// =============================================================================

func newDEKCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dek",
		Short: "Data Encryption Key management",
		Long: `Data Encryption Key (DEK) management against the active QuicBaaS daemon.

Per-tenant DEKs live in the go-qrdb tenant keyring: data is encrypted with the
tenant's DEK, and the DEK itself is wrapped by a KMS master key.

Subcommands:
  tenant  Manage the active tenant's DEK keyring (status, rotate, retire,
          encrypt, decrypt, rewrap)`,
	}
	cmd.PersistentFlags().StringVar(&dekOutputFmt, "output", "table",
		"Output format (json, yaml, table)")

	cmd.AddCommand(newDEKTenantCommand())
	return cmd
}
