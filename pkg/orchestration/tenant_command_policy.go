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

package orchestration

import (
	"context"
	"fmt"
	"strings"
)

// CommandDecision is a tenant's signed lifecycle policy's answer for one
// criterion command.
type CommandDecision struct {
	// Allow reports whether the tenant's policy lists the command.
	Allow bool

	// Reason is the policy's explanation, for the refusal message.
	Reason string
}

// TenantCommandLookup decides a criterion command against the tenant's
// signed lifecycle policy, under the operator's policy. A nil decision with
// a nil error means the tenant has no such policy and the operator's
// allowlist stands; an error refuses the command, since a policy that cannot
// be read or verified is never treated as no policy.
type TenantCommandLookup interface {
	DecideCommand(ctx context.Context, tenantID string, daemon JobLifecyclePolicy, criterion, command string) (*CommandDecision, error)
}

// TenantCommandLookupProvider is satisfied by an agent service whose tenant
// policy provider can decide criterion commands, so a job built over the
// service consults the tenant's policy without every construction site
// having to pass it.
type TenantCommandLookupProvider interface {
	TenantCommandLookup() TenantCommandLookup
}

// TenantCommandLookup implements TenantCommandLookupProvider: the registered
// tenant policy provider when it can decide commands, nil otherwise.
func (s *agentServiceImpl) TenantCommandLookup() TenantCommandLookup {
	lookup, ok := s.tenantPolicies.(TenantCommandLookup)
	if !ok {
		return nil
	}
	return lookup
}

// TenantCommandDeniedError reports a criterion command the operator's
// allowlist carries but the tenant's signed lifecycle policy does not. A
// tenant policy only tightens: it never adds a command, it refuses one. It
// unwraps to ErrCommandRefused, so it is handled as every refused command is.
type TenantCommandDeniedError struct {
	// Name is the criterion's name.
	Name string

	// Reason is the tenant policy's explanation.
	Reason string
}

// Error implements the error interface.
func (e *TenantCommandDeniedError) Error() string {
	return ErrCommandRefused.Error() + ": criterion " + e.Name +
		" not permitted by the tenant's lifecycle policy: " + e.Reason
}

// Unwrap returns ErrCommandRefused.
func (e *TenantCommandDeniedError) Unwrap() error {
	return ErrCommandRefused
}

// authorizeTenantCommand asks the tenant's signed lifecycle policy, when the
// job carries a lookup, whether the criterion's command may run. It runs
// after the operator's allowlist accepted the command and before anything
// executes.
func authorizeTenantCommand(ctx context.Context, job *JobContext, criterion ReviewCriterion) error {
	if job.TenantCommands == nil {
		return nil
	}
	decision, err := job.TenantCommands.DecideCommand(ctx, job.TenantID, JobLifecyclePolicy{Guard: job.Guard}, criterion.Name, criterion.Config)
	if err != nil {
		return fmt.Errorf("orchestration: tenant %s lifecycle policy: %w", job.TenantID, err)
	}
	if decision == nil || decision.Allow {
		return nil
	}
	return &TenantCommandDeniedError{Name: criterion.Name, Reason: decision.Reason}
}


// containerCommandValidatorKind is the criterion kind whose command runs
// inside the job's worker container (the SDLC module's verification
// validator). Its validator is registered from outside this package, so the
// pipeline puts its command through the tenant's lifecycle policy as
// validateWithCommand does for a host command.
const containerCommandValidatorKind = "container_command"

// authorizeContainerCommand applies the tenant's signed lifecycle policy to a
// container command criterion before its validator runs. A command the
// operator's allowlist refuses is left to the validator, which refuses it with
// the allowlist's own error; the tenant policy is asked only about a command
// the allowlist carries, since it can only narrow it.
func authorizeContainerCommand(ctx context.Context, job *JobContext, criterion ReviewCriterion) error {
	if job == nil || criterion.Validator != containerCommandValidatorKind {
		return nil
	}
	command := strings.TrimSpace(criterion.Config)
	if command == "" || job.Guard.CheckCommand(criterion.Name, command) != nil {
		return nil
	}
	criterion.Config = command
	return authorizeTenantCommand(ctx, job, criterion)
}
