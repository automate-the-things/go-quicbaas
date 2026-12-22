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
// for another tenant: gRPC, the Unix socket and MCP.
var crossTenantRefusers = []Transport{TransportGRPC, TransportUnix, TransportMCP}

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

// expectDataOutRefusedForAnotherUser runs cmd, which generates backup codes
// or requests a data export for another user of the runner's tenant, twice
// and requires FORBIDDEN both times. First as the system admin, selected
// explicitly, on every transport (dataOutRefusers). Then, on REST only, as
// the tenant admin: another account's recovery codes or data export keep the
// tenant-admin grant, tenants:create, which a tenant admin does not hold
// (owner ruling 361c, go-quicbaas#3864). The runner must act as a tenant
// admin.
func expectDataOutRefusedForAnotherUser(t *testing.T, runner *TestRunner, cmd CommandDef) {
	t.Helper()
	runner.AsSystemAdmin(func() {
		expectCrossTenantRefusal(t, runner, cmd, dataOutRefusers...)
	})
	if runner.transport != TransportREST {
		return
	}
	runner.AsTenantAdminOnly(func() {
		stdout, stderr, err := runner.Run(cmd)
		require.Error(t, err, "[%s] %s: the tenant admin must be refused another user's account: stdout=%s stderr=%s",
			runner.transport, cmd.Name, stdout, stderr)
		require.Contains(t, stdout+stderr, "FORBIDDEN", "[%s] %s should be refused with FORBIDDEN", runner.transport, cmd.Name)
	})
}
