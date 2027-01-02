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

// Example: Authentication
//
// This example asks a QuicBaaS server about identity providers, a token and
// its own discovery documents, and prints what the server answered:
//   - the identity providers of a tenant
//   - with a token: its claims, its introspection and the caller's sessions
//   - the OpenID configuration and the JWKS
//
// It stops at the first call that fails, with the error and a non-zero exit.
// The SDK's gRPC and REST transports do not carry every call: neither carries
// the OpenID configuration and the JWKS, and REST carries only the validation
// and the introspection of a token.
//
// Prerequisites:
//   - A running QuicBaaS server (default: localhost:9443)
//   - Server must be initialized and unsealed
//   - For the token steps: an access token from "quicbaas auth login"
//
// Usage:
//
//	# gRPC (default transport)
//	go run ./examples/client/auth -address localhost:9443 -ca-cert ca.pem -token "$TOKEN"
//
//	# REST
//	go run ./examples/client/auth -transport rest -address https://localhost:8443 -ca-cert ca.pem -token "$TOKEN"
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

func main() {
	conn := clientflags.Register(flag.CommandLine)
	tenantID := flag.String("tenant", "default", "Tenant whose identity providers are listed")
	flag.Parse()

	fmt.Println("=== QuicBaaS Authentication Example ===")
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

	err = run(context.Background(), client.Security().Auth(), *tenantID, conn.Token, os.Stdout)
	if closeErr := client.Close(); closeErr != nil {
		log.Printf("close: %v", closeErr)
	}
	if err != nil {
		log.Fatalf("Example failed: %v", err)
	}
}

// run makes every call of the example and returns the first error. The three
// token steps run only with a token.
func run(ctx context.Context, auth quicbaas.AuthClient, tenantID, token string, out io.Writer) error {
	if err := showProviders(ctx, auth, tenantID, out); err != nil {
		return err
	}

	if token == "" {
		fmt.Fprintln(out, "No -token given: token validation, token introspection and the session list were not run.")
		fmt.Fprintln(out, "\"quicbaas auth login\" gives a token.")
		fmt.Fprintln(out)
	} else {
		if err := showClaims(ctx, auth, token, out); err != nil {
			return err
		}
		if err := showIntrospection(ctx, auth, token, out); err != nil {
			return err
		}
		if err := showSessions(ctx, auth, out); err != nil {
			return err
		}
	}

	if err := showOpenIDConfiguration(ctx, auth, out); err != nil {
		return err
	}
	if err := showJWKS(ctx, auth, out); err != nil {
		return err
	}

	printKeyTakeaways(out)
	return nil
}

// showProviders prints the identity providers of a tenant.
func showProviders(ctx context.Context, auth quicbaas.AuthClient, tenantID string, out io.Writer) error {
	fmt.Fprintln(out, "Listing the identity providers...")
	providersResp, err := auth.ListProviders(ctx, tenantID)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "list identity providers", Cause: err}
	}

	fmt.Fprintf(out, "  Found %d providers:\n", len(providersResp.Providers))
	for _, p := range providersResp.Providers {
		fmt.Fprintf(out, "  Provider ID: %s\n", p.ID)
		fmt.Fprintf(out, "    Name:     %s\n", p.Name)
		fmt.Fprintf(out, "    Type:     %s\n", p.Type.String())
		fmt.Fprintf(out, "    Enabled:  %v\n", p.Enabled)
		fmt.Fprintln(out)
	}
	return nil
}

// showClaims validates the token and prints its claims.
func showClaims(ctx context.Context, auth quicbaas.AuthClient, token string, out io.Writer) error {
	fmt.Fprintln(out, "Validating the token...")
	claims, err := auth.ValidateToken(ctx, token)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "validate token", Cause: err}
	}

	fmt.Fprintf(out, "  Valid:       %v\n", claims.Valid)
	fmt.Fprintf(out, "  User ID:     %s\n", claims.UserID)
	fmt.Fprintf(out, "  Username:    %s\n", claims.Username)
	fmt.Fprintf(out, "  Email:       %s\n", claims.Email)
	fmt.Fprintf(out, "  Tenant ID:   %s\n", claims.TenantID)
	fmt.Fprintf(out, "  Roles:       %v\n", claims.Roles)
	fmt.Fprintf(out, "  Groups:      %v\n", claims.Groups)
	fmt.Fprintf(out, "  Permissions: %v\n", claims.Permissions)
	fmt.Fprintf(out, "  Session ID:  %s\n", claims.SessionID)
	fmt.Fprintf(out, "  Issued At:   %s\n", claims.IssuedAt.Format(time.RFC3339))
	fmt.Fprintf(out, "  Expires At:  %s\n", claims.ExpiresAt.Format(time.RFC3339))
	fmt.Fprintf(out, "  Issuer:      %s\n", claims.Issuer)
	fmt.Fprintf(out, "  Audience:    %v\n", claims.Audience)
	fmt.Fprintln(out)
	return nil
}

// showIntrospection introspects the token and prints the answer.
func showIntrospection(ctx context.Context, auth quicbaas.AuthClient, token string, out io.Writer) error {
	fmt.Fprintln(out, "Introspecting the token...")
	introspection, err := auth.IntrospectToken(ctx, token)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "introspect token", Cause: err}
	}

	fmt.Fprintf(out, "  Active:     %v\n", introspection.Active)
	fmt.Fprintf(out, "  Scope:      %s\n", introspection.Scope)
	fmt.Fprintf(out, "  Client ID:  %s\n", introspection.ClientID)
	fmt.Fprintf(out, "  Username:   %s\n", introspection.Username)
	fmt.Fprintf(out, "  Token Type: %s\n", introspection.TokenType)
	fmt.Fprintf(out, "  Issued At:  %s\n", introspection.IssuedAt.Format(time.RFC3339))
	fmt.Fprintf(out, "  Expires At: %s\n", introspection.ExpiresAt.Format(time.RFC3339))
	fmt.Fprintf(out, "  Not Before: %s\n", introspection.NotBefore.Format(time.RFC3339))
	fmt.Fprintf(out, "  Subject:    %s\n", introspection.Subject)
	fmt.Fprintf(out, "  Audience:   %v\n", introspection.Audience)
	fmt.Fprintf(out, "  Issuer:     %s\n", introspection.Issuer)
	fmt.Fprintf(out, "  JWT ID:     %s\n", introspection.JTI)
	fmt.Fprintln(out)
	return nil
}

// showSessions prints the caller's sessions.
func showSessions(ctx context.Context, auth quicbaas.AuthClient, out io.Writer) error {
	fmt.Fprintln(out, "Listing the sessions...")
	sessionsResp, err := auth.ListSessions(ctx)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "list sessions", Cause: err}
	}

	fmt.Fprintf(out, "  Found %d active sessions:\n", len(sessionsResp.Sessions))
	for i, s := range sessionsResp.Sessions {
		fmt.Fprintf(out, "\n  Session %d:\n", i+1)
		fmt.Fprintf(out, "    ID:          %s\n", s.ID)
		fmt.Fprintf(out, "    Created:     %s\n", s.CreatedAt.Format(time.RFC3339))
		fmt.Fprintf(out, "    Last Active: %s\n", s.LastActive.Format(time.RFC3339))
		fmt.Fprintf(out, "    Expires:     %s\n", s.ExpiresAt.Format(time.RFC3339))
		fmt.Fprintf(out, "    IP Address:  %s\n", s.IPAddress)
		fmt.Fprintf(out, "    User Agent:  %s\n", s.UserAgent)
		fmt.Fprintf(out, "    Device:      %s\n", s.DeviceInfo)
		fmt.Fprintf(out, "    Auth Method: %s\n", s.AuthMethod)
		fmt.Fprintf(out, "    MFA Verified: %v\n", s.MFAVerified)
	}
	fmt.Fprintln(out)
	return nil
}

// showOpenIDConfiguration prints the OpenID discovery document.
func showOpenIDConfiguration(ctx context.Context, auth quicbaas.AuthClient, out io.Writer) error {
	fmt.Fprintln(out, "Fetching the OpenID configuration...")
	config, err := auth.GetOpenIDConfiguration(ctx)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "get OpenID configuration", Cause: err}
	}

	fmt.Fprintf(out, "  Issuer:                    %s\n", config.Issuer)
	fmt.Fprintf(out, "  Authorization Endpoint:    %s\n", config.AuthorizationEndpoint)
	fmt.Fprintf(out, "  Token Endpoint:            %s\n", config.TokenEndpoint)
	fmt.Fprintf(out, "  UserInfo Endpoint:         %s\n", config.UserInfoEndpoint)
	fmt.Fprintf(out, "  JWKS URI:                  %s\n", config.JWKSURI)
	fmt.Fprintf(out, "  Revocation Endpoint:       %s\n", config.RevocationEndpoint)
	fmt.Fprintf(out, "  Introspection Endpoint:    %s\n", config.IntrospectionEndpoint)
	fmt.Fprintf(out, "  End Session Endpoint:      %s\n", config.EndSessionEndpoint)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  Scopes Supported:          %v\n", config.ScopesSupported)
	fmt.Fprintf(out, "  Response Types Supported:  %v\n", config.ResponseTypesSupported)
	fmt.Fprintf(out, "  Grant Types Supported:     %v\n", config.GrantTypesSupported)
	fmt.Fprintf(out, "  Token Auth Methods:        %v\n", config.TokenEndpointAuthMethodsSupported)
	fmt.Fprintf(out, "  ID Token Signing Algs:     %v\n", config.IDTokenSigningAlgValuesSupported)
	fmt.Fprintf(out, "  PKCE Methods Supported:    %v\n", config.CodeChallengeMethodsSupported)
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  MFA Supported:             %v\n", config.MFASupported)
	fmt.Fprintf(out, "  MFA Methods:               %v\n", config.MFAMethodsSupported)
	fmt.Fprintln(out)
	return nil
}

// showJWKS prints the server's public signing keys.
func showJWKS(ctx context.Context, auth quicbaas.AuthClient, out io.Writer) error {
	fmt.Fprintln(out, "Fetching the JWKS (JSON Web Key Set)...")
	jwks, err := auth.GetJWKS(ctx)
	if err != nil {
		return &qberrors.WrappedMessageError{Message: "get JWKS", Cause: err}
	}

	fmt.Fprintf(out, "  Found %d keys:\n", len(jwks.Keys))
	for i, key := range jwks.Keys {
		fmt.Fprintf(out, "\n  Key %d:\n", i+1)
		fmt.Fprintf(out, "    Key ID (kid):     %s\n", key.KID)
		fmt.Fprintf(out, "    Key Type (kty):   %s\n", key.KTY)
		fmt.Fprintf(out, "    Algorithm (alg):  %s\n", key.ALG)
		fmt.Fprintf(out, "    Use:              %s\n", key.Use)
		switch key.KTY {
		case "RSA":
			fmt.Fprintf(out, "    Modulus (n):      %s... (truncated)\n", truncateString(key.N, 10))
			fmt.Fprintf(out, "    Exponent (e):     %s\n", key.E)
		case "EC":
			fmt.Fprintf(out, "    Curve (crv):      %s\n", key.CRV)
			fmt.Fprintf(out, "    X Coordinate:     %s... (truncated)\n", truncateString(key.X, 10))
			fmt.Fprintf(out, "    Y Coordinate:     %s... (truncated)\n", truncateString(key.Y, 10))
		}
	}
	fmt.Fprintln(out)
	return nil
}

// printKeyTakeaways prints what the calls are for.
func printKeyTakeaways(out io.Writer) {
	fmt.Fprintln(out, "=== Example Complete ===")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Key Takeaways:")
	fmt.Fprintln(out, "  - ListProviders names the identity providers a tenant can sign in with")
	fmt.Fprintln(out, "  - ValidateToken returns the claims of a token, IntrospectToken whether it is active")
	fmt.Fprintln(out, "  - ListSessions returns the sessions of the caller")
	fmt.Fprintln(out, "  - The OpenID configuration names the server's endpoints, and the JWKS holds")
	fmt.Fprintln(out, "    the public keys that verify its tokens")
}

// truncateString safely truncates a string for display.
func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
