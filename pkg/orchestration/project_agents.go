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
	"strconv"
	"strings"
)

// =============================================================================
// Project agents (SPEC row project-agents, #2472)
//
// Creating a project chooses its agents and their accounts. Each choice either
// reuses an Agent or pool already in the tenant's catalog, or defines a
// project-specific Agent that the create stores in the catalog with
// Agent.ProjectID set. The project keeps only references: after create, every
// ProjectAgent names its Agent or pool by AgentRef.
//
// The account options are the catalog's rotate-on-failure ones
// (AgentAccountPolicy): a registered selection strategy and the accounts the
// agent may use and rotate through. A choice's policy narrows the Agent's own
// and never widens it; whether the strategy is registered and the accounts are
// the tenant's and of the Agent's provider is checked against the live catalog
// when the project is saved, as it is for an Agent.
// =============================================================================

// ProjectAgent is one agent a project uses, as the project stores it.
type ProjectAgent struct {
	// Ref names the Agent or pool. A project-specific Agent is named here
	// by its ID once the create has stored it.
	Ref AgentRef `json:"ref" yaml:"ref"`

	// Account narrows the accounts this agent uses for the project's work and
	// sets the strategy that rotates between them. The zero value keeps the
	// Agent's own policy.
	Account AgentAccountPolicy `json:"account,omitzero" yaml:"account,omitempty"`

	// Role is the agent's role in the project. Empty grants none beyond what
	// the project's permissions already say.
	Role ProjectRole `json:"role,omitempty" yaml:"role,omitempty"`
}

// ProjectAgentChoice is one agent a project create request chooses: exactly
// one of Ref (reuse an Agent or pool of the tenant's catalog) or New (define a
// project-specific Agent).
type ProjectAgentChoice struct {
	// Ref reuses an Agent or pool already in the tenant's catalog.
	Ref AgentRef `json:"ref,omitzero" yaml:"ref,omitempty"`

	// New defines a project-specific Agent. The create stores it in the
	// tenant's catalog with ProjectID set to the new project; the request
	// never sets ProjectID itself.
	New *Agent `json:"new,omitempty" yaml:"new,omitempty"`

	// Account and Role are as on ProjectAgent.
	Account AgentAccountPolicy `json:"account,omitzero" yaml:"account,omitempty"`
	Role    ProjectRole        `json:"role,omitempty" yaml:"role,omitempty"`
}

// IsNew reports whether the choice defines a project-specific Agent.
func (c ProjectAgentChoice) IsNew() bool { return c.New != nil }

// Validate refuses a choice that names neither or both of a reference and a
// new Agent, a malformed reference, an invalid new Agent or one that already
// names a project, and malformed account options or role. field is the path
// the refusal names, such as "agents[0]".
func (c ProjectAgentChoice) Validate(field string) error {
	switch {
	case c.New == nil && c.Ref.IsZero():
		return &InputValidationError{Field: field, Message: "choose an existing agent or pool (ref) or define a new agent (new)"}
	case c.New != nil && !c.Ref.IsZero():
		return &InputValidationError{Field: field, Message: "reuses an agent (ref) or defines a new one (new), not both"}
	}
	if c.New != nil {
		if strings.TrimSpace(c.New.ProjectID) != "" {
			return &InputValidationError{Field: field + ".new.project_id", Message: "is set by the create to the new project; leave it empty"}
		}
		if err := c.New.Validate(); err != nil {
			return &InputValidationError{Field: field + ".new", Message: err.Error()}
		}
		// Agent.Validate leaves the account list to the catalog's live
		// checks; a new Agent's own list gets the same shape check as the
		// choice's, so either place a blank or repeated account is refused.
		if err := validateAccountPolicyShape(field+".new.account", c.New.Account); err != nil {
			return err
		}
	} else if err := c.Ref.Validate(field + ".ref"); err != nil {
		return err
	}
	return validateProjectAgentOptions(field, c.Account, c.Role)
}

// Validate refuses a stored project agent with no reference, a malformed one,
// or malformed account options or role.
func (p ProjectAgent) Validate(field string) error {
	if err := RequireAgentRef(p.Ref, field+".ref"); err != nil {
		return err
	}
	return validateProjectAgentOptions(field, p.Account, p.Role)
}

// validateProjectAgentOptions checks the shape of a choice's account options
// and role. A blank or repeated account is refused: the list is the set the
// agent rotates through.
func validateProjectAgentOptions(field string, account AgentAccountPolicy, role ProjectRole) error {
	if err := validateAccountPolicyShape(field+".account", account); err != nil {
		return err
	}
	if role != "" {
		if _, ok := validProjectRoles[role]; !ok {
			return &InputValidationError{Field: field + ".role", Message: "unknown project role " + strconv.Quote(string(role)) + "; one of lead, worker, observer, denied"}
		}
	}
	return nil
}

// validateAccountPolicyShape checks the shape of an account policy, whether
// a choice's override or a new Agent's own: a strategy without surrounding
// spaces and no blank or repeated account. field is the policy's path, such
// as "agents[0].account" or "agents[0].new.account".
func validateAccountPolicyShape(field string, account AgentAccountPolicy) error {
	if account.Strategy != strings.TrimSpace(account.Strategy) {
		return &InputValidationError{Field: field + ".strategy", Message: "must not carry surrounding spaces"}
	}
	seen := make(map[string]bool, len(account.Accounts))
	for i, id := range account.Accounts {
		accountField := field + ".accounts[" + strconv.Itoa(i) + "]"
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || trimmed != id {
			return &InputValidationError{Field: accountField, Message: "names no account"}
		}
		if seen[id] {
			return &InputValidationError{Field: accountField, Message: "account " + strconv.Quote(id) + " is listed twice"}
		}
		seen[id] = true
	}
	return nil
}

// ValidateProjectAgentChoices validates every choice of a create request and
// refuses two choices of the same Agent or pool: a new Agent's ID counts as a
// reference to it, so a request cannot define an Agent and reuse it too.
func ValidateProjectAgentChoices(choices []ProjectAgentChoice) error {
	seen := make(map[string]int, len(choices))
	for i, choice := range choices {
		field := "agents[" + strconv.Itoa(i) + "]"
		if err := choice.Validate(field); err != nil {
			return err
		}
		ref := choice.Ref
		if choice.New != nil {
			ref = AgentRefTo(choice.New.ID)
		}
		key := ref.String()
		if first, ok := seen[key]; ok {
			return &InputValidationError{Field: field, Message: key + " is already chosen by agents[" + strconv.Itoa(first) + "]"}
		}
		seen[key] = i
	}
	return nil
}

// UsableByProject reports whether the Agent may serve projectID's work. A
// tenant Agent (no ProjectID) serves every project of its tenant; a
// project-specific Agent serves only its own project.
func (a Agent) UsableByProject(projectID string) bool {
	owner := strings.TrimSpace(a.ProjectID)
	return owner == "" || owner == strings.TrimSpace(projectID)
}
