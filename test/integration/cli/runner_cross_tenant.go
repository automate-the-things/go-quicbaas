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

// crossTenantRefusers lists the transports that refuse a system admin who acts
// for another tenant: every one. REST refuses it too: the system tenant reaches
// another tenant only for the tenant's lifecycle and its first owner invite.
var crossTenantRefusers = []Transport{TransportGRPC, TransportUnix, TransportMCP, TransportREST}

// expectCrossTenantRefusal runs cmd, a system-admin command for another tenant,
// only on a transport in refusers (crossTenantRefusers when none is given). It
// requires the command to fail with FORBIDDEN and returns true, so the caller
// returns. Tenants are isolated: a system admin does not act for another
// tenant. On any other transport it runs nothing and returns false.
func expectCrossTenantRefusal(t *testing.T, runner *TestRunner, cmd CommandDef, refusers ...Transport) bool {
	t.Helper()
	if len(refusers) == 0 {
		refusers = crossTenantRefusers
	}
	refuses := false
	for _, tr := range refusers {
		if runner.transport == tr {
			refuses = true
			break
		}
	}
	if !refuses {
		return false
	}
	stdout, stderr, err := runner.Run(cmd)
	require.Error(t, err, "[%s] %s: a system admin acting for another tenant must be refused: stdout=%s stderr=%s",
		runner.transport, cmd.Name, stdout, stderr)
	require.Contains(t, stdout+stderr, "FORBIDDEN", "[%s] %s should be refused with FORBIDDEN", runner.transport, cmd.Name)
	return true
}

// dataOutRefusers lists every transport the IAM suites run on. Generating
// backup codes and requesting a data export are the tenant's own: REST
// refuses them to a system caller in another tenant (go-quicbaas#2945), and
// gRPC and MCP leave them unmapped, so every transport refuses the system
// admin.
var dataOutRefusers = []Transport{TransportREST, TransportGRPC, TransportUnix, TransportMCP}

// expectDataOutRefusedToSystemAdmin runs cmd, which generates backup codes
// or requests a data export for a user of the runner's tenant, as the system
// admin, selected explicitly, on every transport (dataOutRefusers), and
// requires FORBIDDEN: another tenant's recovery codes and data export are
// that tenant's own (go-quicbaas#2945). It runs independently of any setup
// the transport refuses, so the refusal is asserted on every transport.
// Backup codes use expectBackupCodesRefusedToSystemAdmin instead: a node with
// no MFA manager answers gRPC and the Unix socket with UNIMPLEMENTED.
func expectDataOutRefusedToSystemAdmin(t *testing.T, runner *TestRunner, cmd CommandDef) {
	t.Helper()
	runner.AsSystemAdmin(func() {
		expectCrossTenantRefusal(t, runner, cmd, dataOutRefusers...)
	})
}

// expectDataOutUnmappedToTenantAdmin runs cmd, which generates backup codes or
// requests a data export, as the tenant admin on gRPC, the Unix socket and
// MCP, requires the refusal of an operation with no permission mapping and
// returns true, so the caller returns. On REST it runs nothing and returns
// false. The runner must act as a tenant admin.
func expectDataOutUnmappedToTenantAdmin(t *testing.T, runner *TestRunner, cmd CommandDef) (refused bool) {
	t.Helper()
	runner.AsTenantAdminOnly(func() {
		if expectGRPCUnmappedRefusal(t, runner, cmd) {
			refused = true
			return
		}
		if runner.transport != TransportMCP {
			return
		}
		stdout, stderr, err := runner.Run(cmd)
		refused = refusedAsUnmappedOnMCP(t, runner, err, stdout+stderr)
	})
	return refused
}

// runDataOutAsTenantAdminOnREST runs cmd on REST only, as the tenant admin
// for every command (AsTenantAdminOnly), and returns its result for the
// caller to assert on; ran is false on any other transport, where nothing
// runs. Another account's recovery codes or data export keep the
// tenant-admin grant, tenants:delete, which the tenant's own admin holds in
// its tenant (owner ruling 361c, go-quicbaas#3864), so the tenant admin
// passes it. The runner must act as a tenant admin.
func runDataOutAsTenantAdminOnREST(runner *TestRunner, cmd CommandDef) (stdout, stderr string, ran bool, err error) {
	runner.t.Helper()
	if runner.transport != TransportREST {
		return "", "", false, nil
	}
	runner.AsTenantAdminOnly(func() {
		stdout, stderr, err = runner.Run(cmd)
	})
	return stdout, stderr, true, err
}

// ExpectCrossTenantRefusal is expectCrossTenantRefusal for the tests of other
// packages: on gRPC, the Unix socket and MCP it requires cmd, a system-admin
// command for another tenant, to be refused with FORBIDDEN and returns true,
// so the caller returns; on any other transport it runs nothing and returns
// false.
func ExpectCrossTenantRefusal(t *testing.T, runner *TestRunner, cmd CommandDef) bool {
	t.Helper()
	return expectCrossTenantRefusal(t, runner, cmd)
}
