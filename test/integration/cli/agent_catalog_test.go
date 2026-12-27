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
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SPEC row agents (#2471): a user creates further agents of their own, with
// any name, each with its account and model. These tests drive the tenant
// Agent catalog through the quicbaas binary on every transport.

// agentCatalogBackend is the backend the tests' Agents run on. Its provider,
// claude, pools accounts, so an Agent of it may name its own account. The
// daemon registers it unconditionally (pkg/server/lifecycle_orchestration.go):
// a stack that does not serve it fails these tests, it never skips them.
const agentCatalogBackend = "claude"

// agentCatalogOtherProviderAccount is an account every tenant holds whose
// provider is not agentCatalogBackend's.
const agentCatalogOtherProviderAccount = "default-codex"

// agentCatalogUnservedModel is a model no backend offers.
const agentCatalogUnservedModel = "quicbaas-integration-no-such-model"

// agentCatalogTimeout bounds one catalog call.
const agentCatalogTimeout = 20 * time.Second

// agentDefinition is the Agent document `agents create -f` reads and the
// catalog returns, reduced to what these tests assert.
type agentDefinition struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Roles   []string           `json:"roles"`
	Backend string             `json:"backend"`
	Model   string             `json:"model,omitempty"`
	Account agentAccountPolicy `json:"account,omitempty"`
}

// agentAccountPolicy is an Agent's account policy.
type agentAccountPolicy struct {
	Accounts []string `json:"accounts,omitempty"`
}

// writeAgentDefinition writes def as a definition file. JSON is YAML, which
// is what the CLI reads.
func writeAgentDefinition(t *testing.T, def agentDefinition) string {
	t.Helper()
	encoded, err := json.Marshal(def)
	require.NoError(t, err, "encode agent definition %q", def.ID)
	path := filepath.Join(t.TempDir(), def.ID+".yaml")
	require.NoError(t, os.WriteFile(path, encoded, 0o600), "write agent definition %q", def.ID)
	return path
}

// AgentsCreateCommand creates an Agent from a definition file.
func AgentsCreateCommand(definitionPath string) CommandDef {
	return CommandDef{
		Name:          "agents create",
		Args:          []string{"agents", "create", "-f", definitionPath, "--output", "json"},
		ExpectSuccess: true,
		Timeout:       agentCatalogTimeout,
	}
}

// AgentsGetCommand reads one Agent.
func AgentsGetCommand(agentID string) CommandDef {
	return CommandDef{
		Name:          "agents get",
		Args:          []string{"agents", "get", agentID, "--output", "json"},
		ExpectSuccess: true,
		Timeout:       agentCatalogTimeout,
	}
}

// AgentsListCommand lists the tenant's Agents.
func AgentsListCommand() CommandDef {
	return CommandDef{
		Name:          "agents list",
		Args:          []string{"agents", "list", "--output", "json"},
		ExpectSuccess: true,
		Timeout:       agentCatalogTimeout,
	}
}

// AgentsDeleteCommand deletes an Agent nothing references.
func AgentsDeleteCommand(agentID string) CommandDef {
	return CommandDef{
		Name:          "agents delete",
		Args:          []string{"agents", "delete", agentID, "--output", "json"},
		ExpectSuccess: true,
		Timeout:       agentCatalogTimeout,
	}
}

// runAgentCatalog runs cmd, requires it to succeed and to leak no credential,
// and returns its stdout.
func runAgentCatalog(t *testing.T, runner *TestRunner, cmd CommandDef) string {
	t.Helper()
	stdout, stderr, err := runner.Run(cmd)
	require.NoError(t, err, "[%s] %s failed: stdout=%s stderr=%s", runner.transport, cmd.Name, stdout, stderr)
	assertNoCredentialLeak(t, runner.transport, cmd.Name, stdout+stderr)
	return stdout
}

// requireAgentCatalogRefusal runs cmd, requires it to fail, and returns its
// stdout and stderr together.
func requireAgentCatalogRefusal(t *testing.T, runner *TestRunner, cmd CommandDef, why string) string {
	t.Helper()
	cmd.ExpectSuccess = false
	stdout, stderr, err := runner.Run(cmd)
	require.Error(t, err, "[%s] %s: %s must be refused: stdout=%s stderr=%s",
		runner.transport, cmd.Name, why, stdout, stderr)
	assertNoCredentialLeak(t, runner.transport, cmd.Name, stdout+stderr)
	return stdout + stderr
}

// agentFromJSON decodes one Agent document.
func agentFromJSON(t *testing.T, transport Transport, stdout string) agentDefinition {
	t.Helper()
	var agent agentDefinition
	require.NoError(t, json.Unmarshal([]byte(stdout), &agent),
		"[%s] output is not an agent document: %s", transport, stdout)
	return agent
}

// agentListFromJSON decodes `agents list --output json`.
func agentListFromJSON(t *testing.T, transport Transport, stdout string) []agentDefinition {
	t.Helper()
	var agents []agentDefinition
	require.NoError(t, json.Unmarshal([]byte(stdout), &agents),
		"[%s] output is not an agent list: %s", transport, stdout)
	return agents
}

// listAgentIDs returns the IDs of the tenant's Agents, sorted.
func listAgentIDs(t *testing.T, runner *TestRunner) []string {
	t.Helper()
	agents := agentListFromJSON(t, runner.transport, runAgentCatalog(t, runner, AgentsListCommand()))
	ids := make([]string, 0, len(agents))
	for _, agent := range agents {
		ids = append(ids, agent.ID)
	}
	slices.Sort(ids)
	return ids
}

// servedAgentModels returns the models agentCatalogBackend offers, as the
// catalog itself states them: an Agent naming a model the backend does not
// offer is refused with the list of the ones it does ("(known: a, b)"). The
// CLI has no per-transport model listing (`orchestrator backends` runs on
// REST alone and names no models), and the refusal is the list the catalog
// checks against. It requires at least two, so two Agents can each have a
// model of their own.
func servedAgentModels(t *testing.T, runner *TestRunner) []string {
	t.Helper()
	probe := agentDefinition{
		ID:      "model-probe",
		Name:    "model probe",
		Roles:   []string{"general"},
		Backend: agentCatalogBackend,
		Model:   agentCatalogUnservedModel,
	}
	out := requireAgentCatalogRefusal(t, runner, AgentsCreateCommand(writeAgentDefinition(t, probe)),
		"a model the backend does not offer")
	require.NotContains(t, out, "no node serves this backend",
		"[%s] the stack serves no %s backend; these tests need one: %s", runner.transport, agentCatalogBackend, out)

	const marker = "(known: "
	start := strings.Index(out, marker)
	require.GreaterOrEqual(t, start, 0,
		"[%s] the refusal of an unserved model lists no served models: %s", runner.transport, out)
	rest := out[start+len(marker):]
	end := strings.Index(rest, ")")
	require.GreaterOrEqual(t, end, 0, "[%s] unterminated served-model list: %s", runner.transport, out)

	var models []string
	for _, model := range strings.Split(rest[:end], ",") {
		if model = strings.TrimSpace(model); model != "" && !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	require.GreaterOrEqual(t, len(models), 2,
		"[%s] backend %s offers fewer than two models: %v", runner.transport, agentCatalogBackend, models)
	return models
}

// createAgentAccount creates a further claude account in the runner's tenant
// and returns its ID.
func createAgentAccount(t *testing.T, runner *TestRunner) string {
	t.Helper()
	stdout := runAgentCatalog(t, runner, AccountCreateCommand(writeAccountCredential(t, "SECRET-ACCESS-TOKEN")))
	return accountIDFromJSON(t, runner.transport, stdout)
}

// assertAgentHolds asserts that got is want: its ID, name, model and
// accounts, unchanged.
func assertAgentHolds(t *testing.T, transport Transport, command string, want, got agentDefinition) {
	t.Helper()
	assert.Equal(t, want.ID, got.ID, "[%s] %s: id", transport, command)
	assert.Equal(t, want.Name, got.Name, "[%s] %s: name of %s", transport, command, want.ID)
	assert.Equal(t, want.Backend, got.Backend, "[%s] %s: backend of %s", transport, command, want.ID)
	assert.Equal(t, want.Model, got.Model, "[%s] %s: model of %s", transport, command, want.ID)
	assert.Equal(t, want.Account.Accounts, got.Account.Accounts, "[%s] %s: accounts of %s", transport, command, want.ID)
}

// TestAgentCatalogCreateOwnAgents: a tenant's Admin creates two Agents of
// their own, each with a free-form name, an account of its own and a model of
// its own, and reads each back unchanged.
func TestAgentCatalogCreateOwnAgents(t *testing.T) {
	RunForAllTransports(t, "AgentCatalogCreateOwnAgents", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("agcat"))

		models := servedAgentModels(t, runner)
		ownAccount := createAgentAccount(t, runner)

		wants := []agentDefinition{
			{
				ID:      "first-own-agent",
				Name:    "Ada's reviewer, #1 — naïve & thorough (ünïcödé, 日本語)",
				Roles:   []string{"general"},
				Backend: agentCatalogBackend,
				Model:   models[0],
				Account: agentAccountPolicy{Accounts: []string{"default-claude"}},
			},
			{
				ID:      "second-own-agent",
				Name:    strings.TrimSpace(strings.Repeat("a long, free-form agent name; ", 12)),
				Roles:   []string{"general"},
				Backend: agentCatalogBackend,
				Model:   models[len(models)-1],
				Account: agentAccountPolicy{Accounts: []string{ownAccount}},
			},
		}
		for _, want := range wants {
			stdout := runAgentCatalog(t, runner, AgentsCreateCommand(writeAgentDefinition(t, want)))
			assertAgentHolds(t, runner.transport, "agents create", want, agentFromJSON(t, runner.transport, stdout))
		}

		for _, want := range wants {
			stdout := runAgentCatalog(t, runner, AgentsGetCommand(want.ID))
			assertAgentHolds(t, runner.transport, "agents get", want, agentFromJSON(t, runner.transport, stdout))
		}

		listed := agentListFromJSON(t, runner.transport, runAgentCatalog(t, runner, AgentsListCommand()))
		for _, want := range wants {
			idx := slices.IndexFunc(listed, func(a agentDefinition) bool { return a.ID == want.ID })
			if !assert.GreaterOrEqual(t, idx, 0, "[%s] agents list does not list %s: %v", runner.transport, want.ID, listed) {
				continue
			}
			assertAgentHolds(t, runner.transport, "agents list", want, listed[idx])
		}

		for _, want := range wants {
			runAgentCatalog(t, runner, AgentsDeleteCommand(want.ID))
		}
	})
}

// TestAgentCatalogCreateRefusals: an Agent with a blank name, no model, a
// model its backend does not offer, an account the tenant does not hold or an
// account of another provider is refused with an error naming what is wrong,
// and the tenant's Agents are unchanged after each.
func TestAgentCatalogCreateRefusals(t *testing.T) {
	RunForAllTransports(t, "AgentCatalogCreateRefusals", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("agcatref"))

		models := servedAgentModels(t, runner)
		valid := func(id string) agentDefinition {
			return agentDefinition{
				ID:      id,
				Name:    "refused agent",
				Roles:   []string{"general"},
				Backend: agentCatalogBackend,
				Model:   models[0],
			}
		}
		// One Agent stored first, so "unchanged" is a list with something in it.
		kept := valid("kept-agent")
		kept.Name = "kept agent"
		runAgentCatalog(t, runner, AgentsCreateCommand(writeAgentDefinition(t, kept)))
		before := listAgentIDs(t, runner)
		require.Equal(t, []string{kept.ID}, before, "[%s] the tenant's agents before the refusals", runner.transport)

		missingAccount := UniqueKey("acct-not-held")
		cases := []struct {
			why  string
			def  agentDefinition
			want string
		}{
			{why: "a blank name", def: func() agentDefinition { d := valid("blank-name"); d.Name = "  \t "; return d }(), want: "agent.name"},
			{why: "no model", def: func() agentDefinition { d := valid("no-model"); d.Model = ""; return d }(), want: "agent.model"},
			{why: "a model the backend does not offer", def: func() agentDefinition {
				d := valid("unserved-model")
				d.Model = agentCatalogUnservedModel
				return d
			}(), want: "agent.model"},
			{why: "an account the tenant does not hold", def: func() agentDefinition {
				d := valid("account-not-held")
				d.Account.Accounts = []string{missingAccount}
				return d
			}(), want: missingAccount},
			{why: "an account of another provider", def: func() agentDefinition {
				d := valid("other-provider-account")
				d.Account.Accounts = []string{agentCatalogOtherProviderAccount}
				return d
			}(), want: "agent.account.accounts"},
		}
		for _, tc := range cases {
			out := requireAgentCatalogRefusal(t, runner, AgentsCreateCommand(writeAgentDefinition(t, tc.def)), tc.why)
			assert.Contains(t, out, tc.want, "[%s] the refusal of %s must name %q", runner.transport, tc.why, tc.want)
			assert.Equal(t, before, listAgentIDs(t, runner),
				"[%s] the tenant's agents changed after the refusal of %s", runner.transport, tc.why)
		}

		runAgentCatalog(t, runner, AgentsDeleteCommand(kept.ID))
	})
}

// TestAgentCatalogOtherTenantRefused: an Agent and the account it names are
// its tenant's. Another tenant's Admin neither reads the Agent nor creates an
// Agent naming the account.
func TestAgentCatalogOtherTenantRefused(t *testing.T) {
	RunForAllTransports(t, "AgentCatalogOtherTenantRefused", func(t *testing.T, runner *TestRunner) {
		runner.ActAsTenantAdmin(UniqueKey("agcat-own"))
		models := servedAgentModels(t, runner)
		ownAccount := createAgentAccount(t, runner)
		owned := agentDefinition{
			ID:      "owned-agent",
			Name:    "owned agent",
			Roles:   []string{"general"},
			Backend: agentCatalogBackend,
			Model:   models[0],
			Account: agentAccountPolicy{Accounts: []string{ownAccount}},
		}
		runAgentCatalog(t, runner, AgentsCreateCommand(writeAgentDefinition(t, owned)))
		owner := runner.tenantAdmin

		runner.ActAsTenantAdmin(UniqueKey("agcat-other"))

		out := strings.ToLower(requireAgentCatalogRefusal(t, runner, AgentsGetCommand(owned.ID),
			"reading another tenant's agent"))
		assert.True(t, strings.Contains(out, "not found") || strings.Contains(out, "not_found"),
			"[%s] another tenant's agent must be not found: %s", runner.transport, out)
		assert.NotContains(t, listAgentIDs(t, runner), owned.ID,
			"[%s] another tenant lists the agent", runner.transport)

		foreign := owned
		foreign.ID = "foreign-account-agent"
		out = requireAgentCatalogRefusal(t, runner, AgentsCreateCommand(writeAgentDefinition(t, foreign)),
			"an agent naming another tenant's account")
		assert.Contains(t, out, ownAccount, "[%s] the refusal must name the account", runner.transport)
		assert.NotContains(t, listAgentIDs(t, runner), foreign.ID,
			"[%s] the refused agent was stored", runner.transport)

		// Back in the owning tenant, the Agent is there and unchanged.
		runner.tenantAdmin = owner
		stdout := runAgentCatalog(t, runner, AgentsGetCommand(owned.ID))
		assertAgentHolds(t, runner.transport, "agents get by its own tenant", owned, agentFromJSON(t, runner.transport, stdout))
		runAgentCatalog(t, runner, AgentsDeleteCommand(owned.ID))
	})
}
