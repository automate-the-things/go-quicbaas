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

// Example: Lease Management
//
// This example follows the lease of one generated credential and prints what
// the server answered:
//   - create a dynamic secrets role
//   - generate a credential, which comes with a lease
//   - renew the lease
//   - list the leases
//   - revoke the lease
//   - delete the role
//
// It stops at the first call that fails, with the error and a non-zero exit.
// The error names the role, and the lease, that are left on the server.
//
// Prerequisites:
//   - A running QuicBaaS server (default: localhost:9443)
//   - Server must be initialized and unsealed
//   - An access token that may manage dynamic secrets
//
// Usage:
//
//	# gRPC (default transport)
//	go run ./examples/client/lease -address localhost:9443 -ca-cert ca.pem -token "$TOKEN"
//
//	# REST
//	go run ./examples/client/lease -transport rest -address https://localhost:8443 -ca-cert ca.pem -token "$TOKEN"
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/jeremyhahn/go-quicbaas/examples/internal/clientflags"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

const (
	// generatorType is the server's generator of random credentials.
	generatorType = "credential"

	defaultTTL = 5 * time.Minute
	maxTTL     = time.Hour
)

func main() {
	conn := clientflags.Register(flag.CommandLine)
	role := flag.String("role", "example-lease", "Name of the dynamic secrets role to create and delete")
	flag.Parse()

	fmt.Println("=== QuicBaaS Lease Management Example ===")
	fmt.Printf("Transport: %s\n", conn.Transport)
	fmt.Printf("Address:   %s\n", conn.Address)
	fmt.Println()

	opts, err := conn.Options()
	if err != nil {
		log.Fatalf("Invalid flags: %v", err)
	}

	client, err := quicbaas.NewClient(conn.Address, opts...)
	if err != nil {
		log.Fatalf("Failed to create client: %v", err)
	}

	err = run(context.Background(), client.Security().DynamicSecrets(), *role, os.Stdout)
	if closeErr := client.Close(); closeErr != nil {
		log.Printf("close: %v", closeErr)
	}
	if err != nil {
		log.Fatalf("Example failed: %v", err)
	}
}

// run takes one lease through its life and returns the first error.
func run(ctx context.Context, secrets quicbaas.DynamicSecretsClient, role string, out io.Writer) error {
	fmt.Fprintf(out, "Creating the role %s...\n", role)
	if _, err := secrets.CreateRole(ctx, &quicbaas.DynamicSecretsCreateRoleRequest{
		Name:          role,
		GeneratorType: generatorType,
		DefaultTTL:    defaultTTL,
		MaxTTL:        maxTTL,
	}); err != nil {
		return &qberrors.WrappedMessageError{Message: "create role", Cause: err}
	}
	fmt.Fprintln(out, "  Role created")
	fmt.Fprintln(out)

	leaseID, err := generate(ctx, secrets, role, out)
	if err != nil {
		return leftOnServer("generate credential", role, leaseID, err)
	}
	if err := renew(ctx, secrets, leaseID, out); err != nil {
		return leftOnServer("renew lease", role, leaseID, err)
	}
	if err := list(ctx, secrets, out); err != nil {
		return leftOnServer("list leases", role, leaseID, err)
	}

	fmt.Fprintln(out, "Revoking the lease...")
	if _, err := secrets.RevokeLease(ctx, &quicbaas.RevokeLeaseRequest{LeaseID: leaseID}); err != nil {
		return leftOnServer("revoke lease", role, leaseID, err)
	}
	fmt.Fprintln(out, "  Lease revoked")
	fmt.Fprintln(out)

	fmt.Fprintln(out, "Deleting the role...")
	if _, err := secrets.DeleteRole(ctx, &quicbaas.DynamicSecretsDeleteRoleRequest{Name: role}); err != nil {
		return leftOnServer("delete role", role, "", err)
	}
	fmt.Fprintln(out, "  Role deleted")
	return nil
}

// generate asks for a credential of the role and prints its lease. It returns
// the lease ID, also with an error when the server answered one.
func generate(ctx context.Context, secrets quicbaas.DynamicSecretsClient, role string, out io.Writer) (string, error) {
	fmt.Fprintln(out, "Generating a credential...")
	resp, err := secrets.GenerateCredential(ctx, &quicbaas.GenerateCredentialRequest{RoleName: role})
	if err != nil {
		return "", err
	}
	if resp.Credential == nil || resp.Lease == nil {
		return resp.LeaseID, &qberrors.MessageError{Message: "the answer holds no credential or no lease"}
	}

	fmt.Fprintf(out, "  Credential ID: %s\n", resp.Credential.CredentialID)
	fmt.Fprintln(out, "  Data:          not printed")
	printLease(out, resp.Lease)
	fmt.Fprintln(out)
	return resp.LeaseID, nil
}

// renew extends the lease by the default TTL and prints the renewed lease.
func renew(ctx context.Context, secrets quicbaas.DynamicSecretsClient, leaseID string, out io.Writer) error {
	fmt.Fprintln(out, "Renewing the lease...")
	resp, err := secrets.RenewLease(ctx, &quicbaas.RenewLeaseRequest{LeaseID: leaseID, Increment: defaultTTL})
	if err != nil {
		return err
	}
	if resp.Lease == nil {
		return &qberrors.MessageError{Message: "the answer holds no lease"}
	}

	printLease(out, resp.Lease)
	fmt.Fprintln(out)
	return nil
}

// list prints the leases the server returns to the caller.
func list(ctx context.Context, secrets quicbaas.DynamicSecretsClient, out io.Writer) error {
	fmt.Fprintln(out, "Listing the leases...")
	resp, err := secrets.ListLeases(ctx, &quicbaas.ListLeasesRequest{})
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "  Found %d leases:\n", len(resp.Leases))
	for _, lease := range resp.Leases {
		printLease(out, lease)
	}
	fmt.Fprintln(out)
	return nil
}

func printLease(out io.Writer, lease *quicbaas.DynamicSecretsLease) {
	fmt.Fprintf(out, "  Lease ID:      %s\n", lease.LeaseID)
	fmt.Fprintf(out, "    TTL:         %s\n", lease.TTL)
	fmt.Fprintf(out, "    Expires At:  %s\n", lease.ExpiresAt.Format(time.RFC3339))
}

// leftOnServer wraps the error of a step that ran after the role was created
// and names what the example leaves behind.
func leftOnServer(step, role, leaseID string, cause error) error {
	left := "role " + role
	if leaseID != "" {
		left += " and lease " + leaseID
	}
	return &qberrors.WrappedMessageError{Message: step + " (left on the server: " + left + ")", Cause: cause}
}
