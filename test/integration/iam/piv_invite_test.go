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

//go:build integration

package iam_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestCLIPIVInviteActivateThenCertLogin drives the PIV invite flow through
// the CLI on every CLI transport: `iam user create --auth-methods piv` gives
// a pending user and its invite token, `iam invite activate-piv` binds a
// fixture-CA client certificate to it, and the user is then active, holds
// the piv and mtls login methods, and logs in with that certificate.
//
// MCP and embedded are not covered: the embedded CLI starts a fresh
// in-process server per command, so a multi-command flow cannot run there.
// getAllProtocolConfigs returns REST, gRPC, QUIC and Unix.
func TestCLIPIVInviteActivateThenCertLogin(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision once in the parent; each protocol reuses the cached tenant
	// admin session and acts in the tenant as that tenant's own admin.
	iamCLITenantAdmin(t, tenantID)

	type createdUser struct {
		ID          string `json:"id"`
		InviteToken string `json:"invite_token"`
		Lifecycle   string `json:"lifecycle"`
	}
	type userState struct {
		ID          string   `json:"id"`
		Lifecycle   string   `json:"lifecycle"`
		AuthMethods []string `json:"auth_methods"`
	}

	for _, proto := range getAllProtocolConfigs() {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)
			email := fmt.Sprintf("piv-%s-%d@integration.test", proto.name, time.Now().UnixNano())

			createOutput, err := cli.run("iam", "user", "create", email,
				"--tenant", tenantID,
				"--name", fmt.Sprintf("PIV Invite User %s", proto.name),
				"--role", fixtureRoleID(tenantID),
				"--auth-methods", "piv")
			require.NoError(t, err, "user create --auth-methods piv via %s should succeed", proto.name)

			var created createdUser
			require.NoError(t, cli.unmarshalJSON(createOutput, &created), "user create via %s should print JSON", proto.name)
			require.NotEmpty(t, created.ID, "user create via %s should return an ID", proto.name)
			userID := created.ID
			t.Cleanup(func() {
				if _, err := cli.run("iam", "user", "delete", userID, "--tenant", tenantID, "--yes"); err != nil {
					t.Errorf("user delete via %s: %v", proto.name, err)
				}
			})
			require.NotEmpty(t, created.InviteToken, "a pending user created via %s should carry an invite token", proto.name)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			certPEM, keyPEM, err := helpers.IssueTenantClientCert(ctx, tenantID)
			require.NoError(t, err, "issue a fixture-CA client certificate")
			certFile := filepath.Join(t.TempDir(), "piv.crt")
			require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))

			_, err = cli.run("iam", "invite", "activate-piv",
				"--tenant", tenantID,
				"--token", created.InviteToken,
				"--cert", certFile)
			require.NoError(t, err, "invite activate-piv via %s should succeed", proto.name)

			getOutput, err := cli.run("iam", "user", "get", userID, "--tenant", tenantID)
			require.NoError(t, err, "user get via %s should succeed", proto.name)
			var got userState
			require.NoError(t, cli.unmarshalJSON(getOutput, &got), "user get via %s should print JSON", proto.name)
			require.Equal(t, userID, got.ID)
			assert.Equal(t, "active", got.Lifecycle, "an activated PIV user via %s must be active", proto.name)
			assert.Contains(t, got.AuthMethods, "piv", "an activated PIV user via %s must hold piv", proto.name)
			assert.Contains(t, got.AuthMethods, "mtls", "an activated PIV user via %s must hold mtls", proto.name)

			bearer, err := helpers.LoginWithCert(ctx, getRESTEndpointForCLI(), certPEM, keyPEM)
			require.NoError(t, err, "the activated user (via %s) should log in with its certificate", proto.name)
			assert.NotEmpty(t, bearer, "certificate login for the user activated via %s should return a bearer", proto.name)
		})
	}
}
