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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	sdkrest "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// defaultTransactionRESTAddress is the --rest default: the daemon's
// defaults-layer REST port on the local host. The daemon serves REST over
// TLS only, so the scheme is https.
var defaultTransactionRESTAddress = "https://localhost:" + strconv.Itoa(config.DefaultRESTPort)

// txnNotKeptNote is the part of the help every txn command shares: what the
// commands do not do, and what runs a transaction today.
const txnNotKeptNote = `Nothing is kept between two shell commands: a condition or an operation given
to one command is gone when that command ends, and 'quicbaas txn execute' does
not see it. To run a transaction, send all of it in one request to the REST
route POST /api/v1/transaction; 'quicbaas txn --help' has an example.`

var (
	// Transaction builder state. It lives in this process only: the next
	// shell command starts with none of it.
	txnCompare []rest.CompareCondition
	txnSuccess []rest.TransactionOp
	txnFailure []rest.TransactionOp

	// Transaction flags.
	restAddress string
)

// newTransactionCommand creates the transaction command group.
func newTransactionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "txn",
		Short: "Transaction commands (compare-and-swap operations)",
		Long: `Check the parts of an atomic compare-and-swap transaction.

A transaction has compare conditions, success operations (executed if all
comparisons succeed) and failure operations (executed if any comparison fails).

` + txnNotKeptNote + `

So 'compare', 'success' and 'failure' only check their arguments, 'show' and
'reset' find an empty transaction, and 'execute' reports that the transaction
has no operations. There are no 'commit' and 'rollback' commands.

Examples:
  # Check the arguments of a condition and of an operation
  quicbaas txn compare user 123 version equal 1
  quicbaas txn success put user 123 '{"name":"Updated"}'

  # Run a transaction: update user 123 if its version is 1, else read it
  curl --cacert ca.crt -X POST ` + defaultTransactionRESTAddress + `/api/v1/transaction \
    -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
    -d '{"compare":[{"entity_type":"user","id":123,"target":"version","operator":"equal","version":1}],
         "success":[{"type":"put","entity_type":"user","id":123,"data":{"name":"Updated"}}],
         "failure":[{"type":"get","entity_type":"user","id":123}]}'`,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// This hook replaces the root's, so run the root initialisation
			// that resolves --rest from flag, env and config file.
			if err := initCLI(cmd); err != nil {
				return err
			}
			// Reset transaction state on each top-level invocation
			if cmd.Parent() == nil || cmd.Parent().Name() == "quicbaas" {
				resetTransaction()
			}
			return nil
		},
	}

	// Add persistent flags. --tls is the root's: it selects https for a
	// --rest given as host:port.
	cmd.PersistentFlags().StringVar(&restAddress, "rest", defaultTransactionRESTAddress, "REST API address (URL, or host:port with --tls for https)")

	// Add subcommands
	cmd.AddCommand(newTxnCompareCommand())
	cmd.AddCommand(newTxnSuccessCommand())
	cmd.AddCommand(newTxnFailureCommand())
	cmd.AddCommand(newTxnExecuteCommand())
	cmd.AddCommand(newTxnResetCommand())
	cmd.AddCommand(newTxnShowCommand())

	return cmd
}

// resetTransaction clears all transaction state.
func resetTransaction() {
	txnCompare = nil
	txnSuccess = nil
	txnFailure = nil
}

// newTxnCompareCommand creates the compare condition command.
func newTxnCompareCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "compare <entity-type> <id> <target> <operator> [value]",
		Short: "Check a comparison condition of a transaction",
		Long: `Check the arguments of a comparison condition.

` + txnNotKeptNote + `

Targets:
  version - Compare entity version number
  value   - Compare entity value (requires JSON value argument)
  exists  - Check if entity exists

Operators:
  equal, not_equal, greater, less, greater_equal, less_equal

Examples:
  # Check if user 123 exists
  quicbaas txn compare user 123 exists equal

  # Check if user 123 does not exist
  quicbaas txn compare user 123 exists not_equal

  # Check if user 123 version equals 1
  quicbaas txn compare user 123 version equal 1

  # Check if user 123 value matches JSON
  quicbaas txn compare user 123 value equal '{"name":"John"}'`,
		Args: cobra.RangeArgs(4, 5),
		RunE: runTxnCompareCommand,
	}

	return cmd
}

// runTxnCompareCommand executes the compare command.
func runTxnCompareCommand(cmd *cobra.Command, args []string) error {
	entityType := args[0]
	idStr := args[1]
	target := args[2]
	operator := args[3]

	// Parse ID
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInvalidInput, "txn compare", "invalid ID: %s", idStr)
	}

	// Create compare condition
	cmp := rest.CompareCondition{
		EntityType: entityType,
		ID:         id,
		Target:     rest.CompareTarget(target),
		Operator:   rest.CompareOperator(operator),
	}

	// Parse value or version if provided
	if len(args) == 5 {
		valueStr := args[4]
		switch cmp.Target {
		case rest.CompareTargetVersion:
			version, err := strconv.ParseInt(valueStr, 10, 64)
			if err != nil {
				return errors.Wrapf(err, errors.ErrInvalidInput, "txn compare", "invalid version: %s", valueStr)
			}
			cmp.Version = version

		case rest.CompareTargetValue:
			// Validate JSON
			var jsonData interface{}
			if err := json.Unmarshal([]byte(valueStr), &jsonData); err != nil {
				return errors.Wrapf(err, errors.ErrInvalidInput, "txn compare", "invalid JSON value")
			}
			cmp.Value = json.RawMessage(valueStr)

		default:
			return errors.Newf(errors.ErrInvalidInput, "txn compare", "value not allowed for target: %s", target)
		}
	}

	// Add to transaction
	txnCompare = append(txnCompare, cmp)

	fmt.Printf("Added comparison: %s %d %s %s", entityType, id, target, operator)
	if len(args) == 5 {
		if cmp.Target == rest.CompareTargetVersion {
			fmt.Printf(" %d", cmp.Version)
		} else {
			fmt.Printf(" <json>")
		}
	}
	fmt.Println()

	return nil
}

// newTxnSuccessCommand creates the success operation command.
func newTxnSuccessCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "success <operation> <entity-type> <id> [data]",
		Short: "Check a success operation of a transaction",
		Long: `Check the arguments of an operation to execute if all comparisons succeed.

` + txnNotKeptNote + `

Operations:
  put    - Create or update entity (requires JSON data argument)
  delete - Delete entity
  get    - Retrieve entity

Examples:
  # Check a put operation
  quicbaas txn success put user 123 '{"name":"John Updated"}'

  # Check a delete operation
  quicbaas txn success delete user 123

  # Check a get operation
  quicbaas txn success get user 123`,
		Args: cobra.RangeArgs(3, 4),
		RunE: runTxnSuccessCommand,
	}

	return cmd
}

// runTxnSuccessCommand executes the success command.
func runTxnSuccessCommand(cmd *cobra.Command, args []string) error {
	operation := args[0]
	entityType := args[1]
	idStr := args[2]

	// Parse ID
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInvalidInput, "txn success", "invalid ID: %s", idStr)
	}

	// Create operation
	op := rest.TransactionOp{
		Type:       rest.TransactionOpType(operation),
		EntityType: entityType,
		ID:         id,
	}

	// Parse data for put operations
	if len(args) == 4 {
		data := args[3]
		if op.Type != rest.TxnOpPut {
			return errors.Newf(errors.ErrInvalidInput, "txn success", "data only allowed for put operations")
		}

		// Validate JSON
		var jsonData interface{}
		if err := json.Unmarshal([]byte(data), &jsonData); err != nil {
			return errors.Wrapf(err, errors.ErrInvalidInput, "txn success", "invalid JSON data")
		}
		op.Data = json.RawMessage(data)
	} else if op.Type == rest.TxnOpPut {
		return errors.Newf(errors.ErrInvalidInput, "txn success", "put operation requires data argument")
	}

	// Add to transaction
	txnSuccess = append(txnSuccess, op)

	fmt.Printf("Added success operation: %s %s %d", operation, entityType, id)
	if op.Type == rest.TxnOpPut {
		fmt.Print(" <json>")
	}
	fmt.Println()

	return nil
}

// newTxnFailureCommand creates the failure operation command.
func newTxnFailureCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "failure <operation> <entity-type> <id> [data]",
		Short: "Check a failure operation of a transaction",
		Long: `Check the arguments of an operation to execute if any comparison fails.

` + txnNotKeptNote + `

Operations:
  put    - Create or update entity (requires JSON data argument)
  delete - Delete entity
  get    - Retrieve entity

Examples:
  # Check a put operation
  quicbaas txn failure put user 123 '{"name":"John New"}'

  # Check a delete operation
  quicbaas txn failure delete user 123

  # Check a get operation
  quicbaas txn failure get user 123`,
		Args: cobra.RangeArgs(3, 4),
		RunE: runTxnFailureCommand,
	}

	return cmd
}

// runTxnFailureCommand executes the failure command.
func runTxnFailureCommand(cmd *cobra.Command, args []string) error {
	operation := args[0]
	entityType := args[1]
	idStr := args[2]

	// Parse ID
	id, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInvalidInput, "txn failure", "invalid ID: %s", idStr)
	}

	// Create operation
	op := rest.TransactionOp{
		Type:       rest.TransactionOpType(operation),
		EntityType: entityType,
		ID:         id,
	}

	// Parse data for put operations
	if len(args) == 4 {
		data := args[3]
		if op.Type != rest.TxnOpPut {
			return errors.Newf(errors.ErrInvalidInput, "txn failure", "data only allowed for put operations")
		}

		// Validate JSON
		var jsonData interface{}
		if err := json.Unmarshal([]byte(data), &jsonData); err != nil {
			return errors.Wrapf(err, errors.ErrInvalidInput, "txn failure", "invalid JSON data")
		}
		op.Data = json.RawMessage(data)
	} else if op.Type == rest.TxnOpPut {
		return errors.Newf(errors.ErrInvalidInput, "txn failure", "put operation requires data argument")
	}

	// Add to transaction
	txnFailure = append(txnFailure, op)

	fmt.Printf("Added failure operation: %s %s %d", operation, entityType, id)
	if op.Type == rest.TxnOpPut {
		fmt.Print(" <json>")
	}
	fmt.Println()

	return nil
}

// newTxnExecuteCommand creates the execute command.
func newTxnExecuteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "execute",
		Short: "Execute the transaction (always empty in a shell command)",
		Long: `Execute the transaction of this process.

` + txnNotKeptNote + `

Run from a shell, the transaction therefore has no operations and the command
fails with that error.`,
		Args: cobra.NoArgs,
		RunE: runTxnExecuteCommand,
	}

	return cmd
}

// runTxnExecuteCommand executes the transaction.
func runTxnExecuteCommand(cmd *cobra.Command, args []string) error {
	// Validate transaction has operations
	if len(txnSuccess) == 0 && len(txnFailure) == 0 {
		return errors.Newf(errors.ErrInvalidInput, "txn execute", "transaction has no operations: nothing is kept between two shell commands, so what 'quicbaas txn success' or 'quicbaas txn failure' was given is not here. Send the whole transaction in one request to POST /api/v1/transaction; 'quicbaas txn --help' has an example.")
	}

	// Build transaction request
	txnReq := rest.TransactionRequest{
		Compare: txnCompare,
		Success: txnSuccess,
		Failure: txnFailure,
	}

	// Validate request
	if err := txnReq.Validate(); err != nil {
		return errors.Wrapf(err, errors.ErrInvalidInput, "txn execute", "invalid transaction")
	}

	// Marshal request
	reqBody, err := json.Marshal(txnReq)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "txn execute", "failed to marshal request")
	}

	// Build REST URL
	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	url := fmt.Sprintf("%s/api/v1/transaction", strings.TrimSuffix(restAddress, "/"))
	if !strings.HasPrefix(restAddress, "http://") && !strings.HasPrefix(restAddress, "https://") {
		url = fmt.Sprintf("%s://%s/api/v1/transaction", scheme, restAddress)
	}

	// Create HTTP client. QuicBaaS bans insecure TLS — when HTTPS is in use,
	// trust the CA via --tls-ca.
	client := sdktransport.NewTLS13Client(globalTimeout)
	if tlsCfg, tlsErr := buildTLSConfig(); tlsErr != nil {
		return errors.Wrapf(tlsErr, errors.ErrConfiguration, "txn execute", "failed to build TLS config")
	} else if tlsCfg != nil {
		client.Transport = sdktransport.RefuseBelowTLS13(&http.Transport{TLSClientConfig: sdktransport.TLS13ClientConfig(tlsCfg)})
	}
	// The SDK's rules for a request with a credential: never over plain http,
	// and no redirect to http or to another host.
	client.Transport = sdktransport.PlaintextCredentialGuard(client.Transport, sdkrest.ErrPlaintextBearer)
	client.CheckRedirect = sdktransport.CredentialRedirectPolicy(client.CheckRedirect)

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(reqBody))
	if err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "txn execute", "failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")
	if token := loadStoredAuthToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	// Execute request
	resp, err := client.Do(req)
	if err != nil {
		return errors.Wrapf(err, errors.ErrUnavailable, "txn execute", "failed to execute request")
	}
	defer resp.Body.Close()

	// Read response
	var txnResp rest.TransactionResponse
	if err := json.NewDecoder(resp.Body).Decode(&txnResp); err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "txn execute", "failed to decode response")
	}

	// Check HTTP status
	if resp.StatusCode != http.StatusOK {
		return errors.Newf(errors.ErrInternal, "txn execute", "transaction failed: HTTP %d - %s", resp.StatusCode, txnResp.Message)
	}

	// Display results
	fmt.Println("Transaction executed successfully")
	fmt.Printf("Succeeded: %v\n", txnResp.Succeeded)
	fmt.Printf("Timestamp: %s\n", txnResp.Timestamp.Format(time.RFC3339))
	fmt.Printf("Message: %s\n", txnResp.Message)
	fmt.Printf("\nOperations executed: %d\n", len(txnResp.Responses))

	for i, opResp := range txnResp.Responses {
		fmt.Printf("\n[%d] %s %s/%d\n", i+1, opResp.Type, opResp.EntityType, opResp.ID)
		fmt.Printf("    Success: %v\n", opResp.Success)
		if opResp.Error != "" {
			fmt.Printf("    Error: %s\n", opResp.Error)
		}
		if len(opResp.Data) > 0 {
			fmt.Printf("    Data: %s\n", string(opResp.Data))
		}
	}

	// Reset transaction state
	resetTransaction()

	return nil
}

// newTxnResetCommand creates the reset command.
func newTxnResetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reset",
		Short: "Reset the transaction (clear all conditions and operations)",
		Long: `Reset the transaction of this process, clearing all conditions and operations.

` + txnNotKeptNote + `

Run from a shell, there is therefore nothing to clear.

Examples:
  # Reset the transaction
  quicbaas txn reset`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			resetTransaction()
			fmt.Fprintln(cmd.OutOrStdout(), "Transaction reset")
			return nil
		},
	}

	return cmd
}

// newTxnShowCommand creates the show command.
func newTxnShowCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the current transaction state",
		Long: `Show the transaction of this process: its conditions and operations.

` + txnNotKeptNote + `

Run from a shell, the transaction is therefore empty.

Examples:
  # Show current transaction
  quicbaas txn show`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "Transaction State:")
			fmt.Fprintf(out, "\nComparisons: %d\n", len(txnCompare))
			for i, cmp := range txnCompare {
				fmt.Fprintf(out, "  [%d] %s/%d %s %s", i+1, cmp.EntityType, cmp.ID, cmp.Target, cmp.Operator)
				if cmp.Target == rest.CompareTargetVersion {
					fmt.Fprintf(out, " %d", cmp.Version)
				} else if len(cmp.Value) > 0 {
					fmt.Fprint(out, " <json>")
				}
				fmt.Fprintln(out)
			}

			fmt.Fprintf(out, "\nSuccess Operations: %d\n", len(txnSuccess))
			for i, op := range txnSuccess {
				fmt.Fprintf(out, "  [%d] %s %s/%d", i+1, op.Type, op.EntityType, op.ID)
				if len(op.Data) > 0 {
					fmt.Fprint(out, " <json>")
				}
				fmt.Fprintln(out)
			}

			fmt.Fprintf(out, "\nFailure Operations: %d\n", len(txnFailure))
			for i, op := range txnFailure {
				fmt.Fprintf(out, "  [%d] %s %s/%d", i+1, op.Type, op.EntityType, op.ID)
				if len(op.Data) > 0 {
					fmt.Fprint(out, " <json>")
				}
				fmt.Fprintln(out)
			}

			return nil
		},
	}

	return cmd
}
