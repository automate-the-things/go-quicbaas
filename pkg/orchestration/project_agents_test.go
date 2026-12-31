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

package orchestration

import (
	"encoding/json"
	"errors"
	"testing"
)

// newProjectAgent is a valid project-specific Agent definition.
func newProjectAgent(id string) *Agent {
	agent := testAgent(id, "claude", "claude-opus-4-7")
	return &agent
}

// requireFieldRefusal asserts err is an InputValidationError naming field.
func requireFieldRefusal(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *InputValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("want an InputValidationError on %q, got %v", field, err)
	}
	if invalid.Field != field {
		t.Fatalf("refusal names field %q, want %q (%v)", invalid.Field, field, err)
	}
}

func TestProjectAgentChoice_AcceptsAReuseOrANewAgent(t *testing.T) {
	choices := []ProjectAgentChoice{
		{Ref: AgentRefTo("coder")},
		{Ref: PoolRefTo("leads"), Role: ProjectRoleLead},
		{New: newProjectAgent("proj-reviewer"), Role: ProjectRoleWorker,
			Account: AgentAccountPolicy{Strategy: LeastUsageAccountStrategyName, Accounts: []string{"claude-a", "claude-b"}}},
	}
	if err := ValidateProjectAgentChoices(choices); err != nil {
		t.Fatalf("valid choices refused: %v", err)
	}
	if choices[0].IsNew() || !choices[2].IsNew() {
		t.Fatal("IsNew must report only the choice that defines an Agent")
	}
}

func TestProjectAgentChoice_RefusesEachMalformedChoice(t *testing.T) {
	owned := newProjectAgent("proj-coder")
	owned.ProjectID = "p-other"
	invalidAgent := newProjectAgent("proj-coder")
	invalidAgent.Model = ""
	// #3592: a new Agent's own account list gets the same shape check.
	blankOwnAccount := newProjectAgent("proj-coder")
	blankOwnAccount.Account = AgentAccountPolicy{Accounts: []string{"a", ""}}
	repeatedOwnAccount := newProjectAgent("proj-coder")
	repeatedOwnAccount.Account = AgentAccountPolicy{Accounts: []string{"a", "b", "a"}}
	spacedOwnStrategy := newProjectAgent("proj-coder")
	spacedOwnStrategy.Account = AgentAccountPolicy{Strategy: "static "}

	cases := []struct {
		name   string
		choice ProjectAgentChoice
		field  string
	}{
		{"neither ref nor new", ProjectAgentChoice{Role: ProjectRoleWorker}, "agents[0]"},
		{"both ref and new", ProjectAgentChoice{Ref: AgentRefTo("coder"), New: newProjectAgent("proj-coder")}, "agents[0]"},
		{"ref to an agent and a pool", ProjectAgentChoice{Ref: AgentRef{AgentID: "coder", PoolID: "leads"}}, "agents[0].ref"},
		{"malformed ref", ProjectAgentChoice{Ref: AgentRefTo("Not An ID")}, "agents[0].ref.agent_id"},
		{"new agent naming a project", ProjectAgentChoice{New: owned}, "agents[0].new.project_id"},
		{"invalid new agent", ProjectAgentChoice{New: invalidAgent}, "agents[0].new"},
		{"blank account", ProjectAgentChoice{Ref: AgentRefTo("coder"), Account: AgentAccountPolicy{Accounts: []string{"a", " "}}}, "agents[0].account.accounts[1]"},
		{"repeated account", ProjectAgentChoice{Ref: AgentRefTo("coder"), Account: AgentAccountPolicy{Accounts: []string{"a", "a"}}}, "agents[0].account.accounts[1]"},
		{"spaced strategy", ProjectAgentChoice{Ref: AgentRefTo("coder"), Account: AgentAccountPolicy{Strategy: " static"}}, "agents[0].account.strategy"},
		{"new agent's blank account", ProjectAgentChoice{New: blankOwnAccount}, "agents[0].new.account.accounts[1]"},
		{"new agent's repeated account", ProjectAgentChoice{New: repeatedOwnAccount}, "agents[0].new.account.accounts[2]"},
		{"new agent's spaced strategy", ProjectAgentChoice{New: spacedOwnStrategy}, "agents[0].new.account.strategy"},
		{"unknown role", ProjectAgentChoice{Ref: AgentRefTo("coder"), Role: "owner"}, "agents[0].role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireFieldRefusal(t, ValidateProjectAgentChoices([]ProjectAgentChoice{tc.choice}), tc.field)
		})
	}
}

func TestValidateProjectAgentChoices_RefusesTheSameAgentTwice(t *testing.T) {
	cases := map[string][]ProjectAgentChoice{
		"reused twice":            {{Ref: AgentRefTo("coder")}, {Ref: AgentRefTo("coder")}},
		"pool twice":              {{Ref: PoolRefTo("leads")}, {Ref: PoolRefTo("leads")}},
		"defined and reused":      {{New: newProjectAgent("proj-coder")}, {Ref: AgentRefTo("proj-coder")}},
		"defined twice by one id": {{New: newProjectAgent("proj-coder")}, {New: newProjectAgent("proj-coder")}},
	}
	for name, choices := range cases {
		t.Run(name, func(t *testing.T) {
			requireFieldRefusal(t, ValidateProjectAgentChoices(choices), "agents[1]")
		})
	}
	// An Agent and a pool of the same ID are different choices.
	if err := ValidateProjectAgentChoices([]ProjectAgentChoice{{Ref: AgentRefTo("x")}, {Ref: PoolRefTo("x")}}); err != nil {
		t.Fatalf("an agent and a pool sharing an ID are distinct: %v", err)
	}
}

func TestProjectAgent_ValidateRequiresARef(t *testing.T) {
	requireFieldRefusal(t, ProjectAgent{Role: ProjectRoleWorker}.Validate("agents[0]"), "agents[0].ref")
	requireFieldRefusal(t, ProjectAgent{Ref: AgentRefTo("coder"), Role: "boss"}.Validate("agents[0]"), "agents[0].role")
	if err := (ProjectAgent{Ref: AgentRefTo("coder"), Account: AgentAccountPolicy{Strategy: StaticAccountStrategyName, Accounts: []string{"a"}}}).Validate("agents[0]"); err != nil {
		t.Fatalf("a valid project agent refused: %v", err)
	}
}

func TestAgent_UsableByProject(t *testing.T) {
	tenantAgent := testAgent("coder", "claude", "claude-opus-4-7")
	if !tenantAgent.UsableByProject("p1") || !tenantAgent.UsableByProject("p2") {
		t.Fatal("a tenant Agent serves every project of its tenant")
	}
	owned := testAgent("proj-coder", "claude", "claude-opus-4-7")
	owned.ProjectID = "p1"
	if !owned.UsableByProject("p1") {
		t.Fatal("a project-specific Agent serves its own project")
	}
	if owned.UsableByProject("p2") {
		t.Fatal("a project-specific Agent must refuse another project")
	}
	if owned.UsableByProject("") {
		t.Fatal("a project-specific Agent must refuse work that names no project")
	}
}

func TestProjectAgents_JSONShape(t *testing.T) {
	project := Project{ID: "p1", Agents: []ProjectAgent{{Ref: AgentRefTo("coder"), Role: ProjectRoleLead,
		Account: AgentAccountPolicy{Strategy: StaticAccountStrategyName, Accounts: []string{"a"}}}}}
	raw, err := json.Marshal(project)
	if err != nil {
		t.Fatalf("marshal project: %v", err)
	}
	var back Project
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal project: %v", err)
	}
	got := back.Agents
	if len(got) != 1 || got[0].Ref.AgentID != "coder" || got[0].Role != ProjectRoleLead ||
		got[0].Account.Strategy != StaticAccountStrategyName || len(got[0].Account.Accounts) != 1 {
		t.Fatalf("project agents did not round-trip: %s", raw)
	}
	var shape map[string]any
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatalf("unmarshal shape: %v", err)
	}
	if _, ok := shape["agents"]; !ok {
		t.Fatalf("project JSON has no agents key: %s", raw)
	}
	owned := testAgent("proj-coder", "claude", "claude-opus-4-7")
	owned.ProjectID = "p1"
	raw, err = json.Marshal(owned)
	if err != nil {
		t.Fatalf("marshal agent: %v", err)
	}
	var agentShape map[string]any
	if err := json.Unmarshal(raw, &agentShape); err != nil || agentShape["project_id"] != "p1" {
		t.Fatalf("agent JSON must carry project_id: %s (%v)", raw, err)
	}
}
