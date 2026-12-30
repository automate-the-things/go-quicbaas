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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// suspendRefusal is the text of iam.UserSuspensionUnsupportedError that the
// CLI prints on stderr when the client refuses a suspension.
const suspendRefusal = "user suspension is not supported"

// TestCLIUserSuspendRefused drives `iam user suspend` and `iam user
// unsuspend` on every CLI transport. User suspension is go-qrdb IAM state
// that is not served until go-qrdb#801, so the client refuses both verbs
// before any transport call: each must exit non-zero, print the typed
// refusal, and leave the user's state unchanged.
//
// MCP and embedded are not covered: the CLI has no selector for them (owner
// question 8). getAllProtocolConfigs returns REST, gRPC, QUIC and Unix.
func TestCLIUserSuspendRefused(t *testing.T) {
	tenantID := sharedIAMCLITenantID(t)
	// Provision once in the parent; each protocol reuses the cached tenant
	// admin session and acts in the tenant as that tenant's own admin.
	iamCLITenantAdmin(t, tenantID)

	type userState struct {
		ID string `json:"id"`
		// The CLI prints the SDK user, whose status is the numeric
		// iam.UserStatus enum, not a string.
		Status    int    `json:"status"`
		Lifecycle string `json:"lifecycle"`
	}

	for _, proto := range getAllProtocolConfigs() {
		t.Run(proto.name, func(t *testing.T) {
			cli := newIAMCLITenantSessionContextFor(t, tenantID, proto.name, proto.address)
			email := fmt.Sprintf("suspend-user-%s-%d@test.local", proto.name, time.Now().UnixNano())

			createOutput, err := cli.run("iam", "user", "create", email,
				"--tenant", tenantID,
				"--name", fmt.Sprintf("Suspend Test User %s %d", proto.name, time.Now().UnixNano()),
				"--role", fixtureRoleID(t, tenantID))
			require.NoError(t, err, "user create via %s should succeed", proto.name)

			var created userState
			require.NoError(t, cli.unmarshalJSON(createOutput, &created), "user create via %s should print JSON", proto.name)
			require.NotEmpty(t, created.ID, "user create via %s should return an ID", proto.name)
			userID := created.ID

			getState := func() userState {
				t.Helper()
				out, err := cli.run("iam", "user", "get", userID, "--tenant", tenantID)
				require.NoError(t, err, "user get via %s should succeed", proto.name)
				var got userState
				require.NoError(t, cli.unmarshalJSON(out, &got), "user get via %s should print JSON", proto.name)
				require.Equal(t, userID, got.ID)
				return got
			}

			before := getState()

			for _, verb := range []string{"suspend", "unsuspend"} {
				stderr, err := cli.runExpectError("iam", "user", verb, userID, "--tenant", tenantID)
				require.Error(t, err, "user %s via %s must be refused", verb, proto.name)
				require.Contains(t, stderr, suspendRefusal,
					"user %s via %s must print the typed refusal", verb, proto.name)
			}

			after := getState()
			require.Equal(t, before.Lifecycle, after.Lifecycle,
				"a refused suspend/unsuspend via %s must not change the user's lifecycle", proto.name)
			require.Equal(t, before.Status, after.Status,
				"a refused suspend/unsuspend via %s must not change the user's status", proto.name)

			_, err = cli.run("iam", "user", "delete", userID, "--tenant", tenantID, "--yes")
			require.NoError(t, err, "user delete via %s should succeed", proto.name)
		})
	}
}
