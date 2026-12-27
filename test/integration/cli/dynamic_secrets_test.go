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

//go:build integration

package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The dynamic-secrets suite drives the `credential` generator on every
// transport as a tenant admin: go-qrdb registers the dynamic_secrets:*
// permission family tenant-only, so the system admin is refused.
//
// The shared integration cluster runs behind a seal, so this test runs on
// test-selfreg, the one node that runs secrets without a seal. A node with no
// seal has no credential service, so the product registers no `credential`
// generator and CreateRole refuses it as "credential generator not found"
// (docs/secrets/dynamic-secrets.md). This test asserts that documented
// refusal on every transport. The mint, resolve and revoke path on a
// seal-enabled node is covered by pkg/server
// TestDynamicSecretCredentials_SealEnabledNodeRegistersAndResolves. The
// end-to-end generate/store/revoke and bad-config cases run through the CLI
// on all five transports, and over REST, on the seal-enabled node in
// test/integration/tenantbarrier (dynamic_secrets_cli_test.go,
// dynamic_secrets_test.go).
//
// No generated secret value is ever logged by this file: none can be minted
// on this node, and no assertion message names one.

func TestDynamicSecretsCredentialRoleRefusedWithoutSeal(t *testing.T) {
	for _, tc := range unsealedNodeTransports() {
		t.Run(string(tc.transport), func(t *testing.T) {
			runner := NewTestRunner(t, tc.transport, tc.address)
			runner.ActAsTenantAdmin(UniqueKey("dsc"))
			runner.tenantAdmin.restEndpoint = unsealedNodeRESTURL()
			for _, config := range [][]string{
				{},
				{"length=48", "encoding=hex"},
				{"length=8"},
			} {
				role := UniqueKey("dsc-noseal")

				create := DynamicSecretsRoleCreateCredentialCommand(role, config...)
				create.ExpectSuccess = false
				// The refusal must be the missing generator, not an
				// authorization refusal or a config refusal.
				create.ExpectError = []string{"credential generator not found"}
				runner.RunAndAssert(create)

				// The refused role was not stored, so nothing can be minted
				// from it.
				generate := DynamicSecretsGenerateJSONCommand(role)
				generate.ExpectSuccess = false
				_, _, err := runner.Run(generate)
				require.Error(t, err, "[%s] dynamic-secrets generate %s succeeded from a refused role", runner.transport, role)

				// A role that was wrongly accepted must not outlive the test.
				_, _, _ = runner.Run(DynamicSecretsRoleDeleteCommand(role))
			}
		})
	}
}
