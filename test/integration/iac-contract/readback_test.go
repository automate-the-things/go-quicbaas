//go:build integration

package iaccontract

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// TestIaCContractReadBack drives every entry of Kinds through the CLI on
// every enabled transport, acting as a tenant admin: create, read, update,
// lookup by name, delete, not found. A kind whose writes run as the system
// admin (CLIOps.SystemAdminWrites) must instead have its create refused as
// FORBIDDEN on gRPC, the Unix socket and MCP, which refuse a system admin
// acting for another tenant; REST drives its whole lifecycle. Where the
// create is refused, the tenant admin looks up an object the tenant has from
// the start (CLIOps.ExistingName). Refusals of what cannot be stored are
// driven by TestIaCContractReadBackEmbedded: the CLI's inputs have no form
// for them.
func TestIaCContractReadBack(t *testing.T) {
	for _, k := range Kinds {
		t.Run(k.Name, func(t *testing.T) {
			require.Empty(t, k.Coverage())
			cli.RunForAllTransportsAsTenantAdmin(t, "iac-"+k.Name, "iac", func(t *testing.T, runner *cli.TestRunner) {
				runCLI(t, k, runner)
			})
		})
	}
}

// runCLI drives k through runner.
func runCLI(t *testing.T, k Kind, runner *cli.TestRunner) {
	tenant := runner.TenantAdminID()
	require.NotEmpty(t, tenant)
	name := cli.UniqueKey("iac-" + k.Name)

	command := func(verb string, args []string) cli.CommandDef {
		return cli.CommandDef{
			Name:           k.Noun + " " + verb,
			Args:           args,
			Timeout:        30 * time.Second,
			SkipTransports: k.CLI.Skip,
		}
	}
	if runner.IsSkipped(command("probe", nil)) {
		t.Skip(k.CLI.SkipReason)
	}
	run := func(verb string, args []string) string {
		t.Helper()
		stdout, stderr, err := runner.Run(command(verb, args))
		require.NoError(t, err, "%s %s: %s", k.Noun, verb, stderr)
		return stdout
	}
	decode := func(verb, stdout string) any {
		t.Helper()
		v := reflect.New(k.Read)
		require.NoError(t, json.Unmarshal([]byte(stdout), v.Interface()), "%s %s output: %s", k.Noun, verb, stdout)
		return v.Interface()
	}

	req, err := k.CreateRequest(name, tenant)
	require.NoError(t, err)
	if k.CLI.SystemAdminWrites && cli.ExpectCrossTenantRefusal(t, runner, command("create", k.CLI.Create(t, tenant, req))) {
		if k.CLI.ExistingName != "" {
			lookupExisting(t, k, runner, tenant, command, decode)
		}
		return
	}
	created := decode("create", run("create", k.CLI.Create(t, tenant, req)))
	k.CheckRead(t, created, name, tenant, false)
	id, err := k.ID(created)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	t.Cleanup(func() { _, _, _ = runner.Run(command("delete", k.CLI.Delete(tenant, id))) })

	k.CheckRead(t, decode("get", run("get", k.CLI.Get(tenant, id))), name, tenant, false)

	updated, err := k.UpdatedCreateRequest(name, tenant)
	require.NoError(t, err)
	run("update", k.CLI.Update(t, tenant, id, updated))
	k.CheckRead(t, decode("get", run("get", k.CLI.Get(tenant, id))), name, tenant, true)

	byName := decode("get by name", run("get by name", k.CLI.GetByName(tenant, k.FinalName(name))))
	gotID, err := k.ID(byName)
	require.NoError(t, err)
	assert.Equal(t, id, gotID, "%s: lookup by name finds the object", k.Name)

	run("delete", k.CLI.Delete(tenant, id))
	stdout, stderr, err := runner.Run(command("get", k.CLI.Get(tenant, id)))
	require.Error(t, err, "%s: a deleted object is not found", k.Name)
	assert.Contains(t, stderr, "NOT_FOUND", "%s: a get of a deleted object answers not found: stdout=%s", k.Name, stdout)
}

// lookupExisting looks up k's ExistingName by name as the tenant admin. A
// transport in ExistingNameRefused must refuse it as FORBIDDEN; any other must
// return the object of that name in tenant.
func lookupExisting(t *testing.T, k Kind, runner *cli.TestRunner, tenant string,
	command func(verb string, args []string) cli.CommandDef, decode func(verb, stdout string) any) {
	t.Helper()
	const verb = "get by name"
	var stdout, stderr string
	var err error
	runner.AsTenantAdminOnly(func() {
		stdout, stderr, err = runner.Run(command(verb, k.CLI.GetByName(tenant, k.CLI.ExistingName)))
	})
	if runner.IsSkipped(cli.CommandDef{SkipTransports: k.CLI.ExistingNameRefused}) {
		require.Error(t, err, "%s: the lookup of %q must be refused: stdout=%s", k.Name, k.CLI.ExistingName, stdout)
		require.Contains(t, stdout+stderr, "FORBIDDEN", "%s: the lookup of %q is refused as FORBIDDEN", k.Name, k.CLI.ExistingName)
		return
	}
	require.NoError(t, err, "%s %s %q: %s", k.Noun, verb, k.CLI.ExistingName, stderr)
	found := reflect.ValueOf(decode(verb, stdout))
	for path, want := range map[string]string{"Name": k.CLI.ExistingName, k.Scope: tenant} {
		got, err := lookup(found, path)
		require.NoError(t, err)
		assert.Equal(t, want, got.String(), "%s: %s of the object looked up by name", k.Name, path)
	}
}
