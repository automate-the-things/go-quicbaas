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

package multiprotocol

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// asTenant returns a copy of c that names tenantID with a leading global
// --tenant flag. The runner puts its tenant admin's own --tenant before
// c.Args and the CLI keeps the last occurrence, so the call goes out as the
// runner's tenant admin naming tenantID.
func asTenant(c cli.CommandDef, tenantID string) cli.CommandDef {
	c.Name = c.Name + " as " + tenantID
	c.Args = append([]string{"--tenant", tenantID}, c.Args...)
	return c
}

// refusedForbidden reports whether out, the output of a call of family on
// transport tr, carries the forbidden error code. The SDK's typed errors print
// it as FORBIDDEN, and every case must print that form except two, where the
// CLI's secrets verbs do not use the SDK: on the gRPC and Unix transports they
// use the go-qrdb gRPC client, whose QRDBError prints the same code as
// "grpc: forbidden: <message>"; on QUIC they use the REST client over HTTP/3,
// whose QBError prints it as "RESTClient: forbidden: <message>". Each form is
// accepted only there; anywhere else it would mean the CLI took the wrong
// client.
func refusedForbidden(tr cli.Transport, family, out string) bool {
	if strings.Contains(out, "FORBIDDEN") {
		return true
	}
	if family != "secrets" {
		return false
	}
	switch tr {
	case cli.TransportGRPC, cli.TransportUnix:
		return strings.Contains(out, "grpc: forbidden: ")
	case cli.TransportQUIC:
		return strings.Contains(out, "RESTClient: forbidden: ")
	}
	return false
}

// onEveryTransport returns c with no skipped transport. The shared secrets
// and data commands still skip transports the CLI once did not serve them on
// (secrets on REST and QUIC, data on MCP); the CLI now serves both families
// on every transport, and a skip here would let the cross-tenant test pass
// without ever reaching the boundary it proves.
func onEveryTransport(c cli.CommandDef) cli.CommandDef {
	c.SkipTransports = nil
	return c
}

// tenantFamily is a tenant-scoped verb family: a write of a value under a
// key and a read of it back.
type tenantFamily struct {
	name string
	put  func(key, value string) cli.CommandDef
	get  func(key string) cli.CommandDef
	// operator says the family's verbs need go-qrdb's Operator role: the
	// built-in Admin role holds no kv grant, so a tenant admin's data verbs
	// are refused by role before the tenant boundary is reached.
	operator bool
}

// tenantFamilies are the families the cross-tenant test drives, each on
// every transport (onEveryTransport).
var tenantFamilies = []tenantFamily{
	{
		name: "data",
		put: func(key, value string) cli.CommandDef {
			return onEveryTransport(cli.DataPutCommand("mptenant", key, value))
		},
		get:      func(key string) cli.CommandDef { return onEveryTransport(cli.DataGetCommand("mptenant", key)) },
		operator: true,
	},
	{
		name: "secrets",
		put: func(key, value string) cli.CommandDef {
			return onEveryTransport(cli.SecretsStoreCommand("mptenant/"+key, value))
		},
		get: func(key string) cli.CommandDef { return onEveryTransport(cli.SecretsGetCommand("mptenant/"+key, 0)) },
	},
}

// TestCrossTenantRefusal_EveryTransport proves on every transport that a
// tenant admin or, for a family that needs it, tenant operator naming another
// tenant is refused with FORBIDDEN when it reads or writes that tenant's data
// key or secret, and that the owning tenant's own calls succeed and keep their
// value.
func TestCrossTenantRefusal_EveryTransport(t *testing.T) {
	configs := requireEveryTransportServed(t)
	for _, tr := range everyTransport {
		cfg := configs[tr]
		t.Run(string(tr), func(t *testing.T) {
			owner := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
			require.NoError(t, owner.Authenticate(), "[%s] owner system admin login", tr)
			other := cli.NewTestRunner(t, cfg.Transport, cfg.Address)
			require.NoError(t, other.Authenticate(), "[%s] other system admin login", tr)
			owner.ActAsTenantAdmin(cli.UniqueKey("mpta"))
			other.ActAsTenantAdmin(cli.UniqueKey("mptb"))
			tenantA := owner.TenantAdminID()
			opA := owner.NewTenantOperatorSession()
			opB := other.NewTenantOperatorSession()
			runOwner := func(op bool, c cli.CommandDef) (string, string, error) {
				if !op {
					return owner.Run(c)
				}
				var stdout, stderr string
				var err error
				owner.AsTenantOperator(opA, func() { stdout, stderr, err = owner.Run(c) })
				return stdout, stderr, err
			}
			runOther := func(op bool, c cli.CommandDef) (string, string, error) {
				if !op {
					return other.Run(c)
				}
				var stdout, stderr string
				var err error
				other.AsTenantOperator(opB, func() { stdout, stderr, err = other.Run(c) })
				return stdout, stderr, err
			}

			for _, f := range tenantFamilies {
				require.False(t, owner.IsSkipped(f.put("probe", "probe")), "[%s] %s is skipped on this transport", tr, f.name)
				t.Run(f.name, func(t *testing.T) {
					key := cli.UniqueKey("mpkey")
					value := cli.UniqueKey("mpval")

					// (a) The owning tenant's admin or, for a family that needs it,
					// tenant operator writes and reads back its own value.
					put, get := f.put(key, value), f.get(key)
					stdout, stderr, err := runOwner(f.operator, put)
					require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", tr, put.Name, stdout, stderr)
					stdout, stderr, err = runOwner(f.operator, get)
					require.NoError(t, err, "[%s] %s: stdout=%s stderr=%s", tr, get.Name, stdout, stderr)
					require.Contains(t, stdout, value, "[%s] %s did not read back the value: stdout=%s stderr=%s", tr, get.Name, stdout, stderr)

					// (b) Tenant B's admin or, for a family that needs it, tenant
					// operator naming tenant A is refused the read.
					cross := asTenant(f.get(key), tenantA)
					stdout, stderr, err = runOther(f.operator, cross)
					require.Error(t, err, "[%s] %s was not refused: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)
					require.True(t, refusedForbidden(tr, f.name, stdout+stderr), "[%s] %s was not refused with the forbidden code: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)
					require.NotContains(t, stdout+stderr, value, "[%s] %s leaked tenant A's value: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)

					// (c) Tenant B's admin or, for a family that needs it, tenant
					// operator naming tenant A is refused the write.
					cross = asTenant(f.put(key, cli.UniqueKey("intruder")), tenantA)
					stdout, stderr, err = runOther(f.operator, cross)
					require.Error(t, err, "[%s] %s was not refused: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)
					require.True(t, refusedForbidden(tr, f.name, stdout+stderr), "[%s] %s was not refused with the forbidden code: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)
					require.NotContains(t, stdout+stderr, value, "[%s] %s leaked tenant A's value: stdout=%s stderr=%s", tr, cross.Name, stdout, stderr)

					// (d) Tenant A's value is unchanged.
					stdout, stderr, err = runOwner(f.operator, get)
					require.NoError(t, err, "[%s] %s after the refused write: stdout=%s stderr=%s", tr, get.Name, stdout, stderr)
					require.Contains(t, stdout, value, "[%s] %s lost the original value after the refused write: stdout=%s stderr=%s", tr, get.Name, stdout, stderr)
				})
			}
		})
	}
}
