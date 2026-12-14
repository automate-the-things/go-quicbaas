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
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// commandLookupPolicies adds the lifecycle command decision to
// lookupPolicies.
type commandLookupPolicies struct {
	lookupPolicies
	decision     *CommandDecision
	err          error
	calls        int
	gotTenant    string
	gotCriterion string
	gotCommand   string
	daemonAllows bool
}

func (l *commandLookupPolicies) DecideCommand(_ context.Context, tenantID string, daemon JobLifecyclePolicy, criterion, command string) (*CommandDecision, error) {
	l.calls++
	l.gotTenant, l.gotCriterion, l.gotCommand = tenantID, criterion, command
	l.daemonAllows = daemon.Guard.CheckCommand(criterion, command) == nil
	return l.decision, l.err
}

// touchJob is a job whose only allowlisted command creates a marker file in
// its work directory, so a test sees whether the command ran.
func touchJob(t *testing.T, lookup TenantCommandLookup) (*JobContext, ReviewCriterion, string) {
	t.Helper()
	dir := t.TempDir()
	job := &JobContext{
		TenantID:       "acme",
		WorkDir:        dir,
		Guard:          guardAllowing(t, "touch ran"),
		TenantCommands: lookup,
	}
	return job, ReviewCriterion{Name: "marker", Config: "touch ran"}, filepath.Join(dir, "ran")
}

func ran(t *testing.T, marker string) bool {
	t.Helper()
	_, err := os.Stat(marker)
	return err == nil
}

// TestValidateWithCommand_TenantLifecyclePolicyDeniesRefuses: a command the
// operator's allowlist carries but the tenant's signed lifecycle policy
// refuses is refused as every refused command is, and never runs.
func TestValidateWithCommand_TenantLifecyclePolicyDeniesRefuses(t *testing.T) {
	t.Parallel()
	lookup := &commandLookupPolicies{decision: &CommandDecision{Reason: "not in the tenant's commands"}}
	job, criterion, marker := touchJob(t, lookup)

	result, err := validateWithCommand(context.Background(), job, criterion)
	var denied *TenantCommandDeniedError
	if !errors.As(err, &denied) || denied.Name != "marker" || denied.Reason != "not in the tenant's commands" {
		t.Fatalf("got %v, want TenantCommandDeniedError", err)
	}
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("a tenant refusal must unwrap to ErrCommandRefused: %v", err)
	}
	if result.Passed {
		t.Fatal("a refused command must not pass")
	}
	if ran(t, marker) {
		t.Fatal("a command the tenant's policy refuses must not run")
	}
	if lookup.gotTenant != "acme" || lookup.gotCriterion != "marker" || lookup.gotCommand != "touch ran" || !lookup.daemonAllows {
		t.Fatalf("the lookup must be asked for the job's tenant and command under the operator's guard: %+v", lookup)
	}
}

// TestValidateWithCommand_OperatorAllowlistDecidesFirst: a command the
// operator's allowlist refuses never reaches the tenant's policy.
func TestValidateWithCommand_OperatorAllowlistDecidesFirst(t *testing.T) {
	t.Parallel()
	lookup := &commandLookupPolicies{decision: &CommandDecision{Allow: true}}
	job, _, marker := touchJob(t, lookup)

	_, err := validateWithCommand(context.Background(), job, ReviewCriterion{Name: "other", Config: "touch other"})
	var refused *CommandRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("got %v, want CommandRefusedError", err)
	}
	if lookup.calls != 0 {
		t.Fatal("the tenant's policy must not be asked about a command the operator refused")
	}
	if ran(t, marker) {
		t.Fatal("a refused command must not run")
	}
}

// TestValidateWithCommand_TenantLifecyclePolicyErrorRefuses: a policy that
// cannot be read or verified refuses the command rather than standing aside.
func TestValidateWithCommand_TenantLifecyclePolicyErrorRefuses(t *testing.T) {
	t.Parallel()
	cause := errors.New("signature does not verify")
	job, criterion, marker := touchJob(t, &commandLookupPolicies{err: cause})

	result, err := validateWithCommand(context.Background(), job, criterion)
	if !errors.Is(err, cause) {
		t.Fatalf("got %v, want the lookup's error", err)
	}
	if result.Passed || ran(t, marker) {
		t.Fatal("a command whose tenant policy cannot be verified must not run")
	}
}

// TestValidateWithCommand_TenantLifecyclePolicyAllowsOrDefers: an allow, or
// no tenant policy at all, leaves the operator's allowlist in force and the
// command runs.
func TestValidateWithCommand_TenantLifecyclePolicyAllowsOrDefers(t *testing.T) {
	t.Parallel()
	for name, lookup := range map[string]TenantCommandLookup{
		"allow":     &commandLookupPolicies{decision: &CommandDecision{Allow: true}},
		"no policy": &commandLookupPolicies{},
		"no lookup": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			job, criterion, marker := touchJob(t, lookup)
			result, err := validateWithCommand(context.Background(), job, criterion)
			if err != nil || !result.Passed {
				t.Fatalf("result=%v err=%v", result, err)
			}
			if !ran(t, marker) {
				t.Fatal("an allowed command must run")
			}
		})
	}
}

// TestJobRun_ContextCarriesTheTenantCommandLookup: a job built over the
// agent service consults the registered tenant policy provider when it can
// decide commands, and nothing when it cannot.
func TestJobRun_ContextCarriesTheTenantCommandLookup(t *testing.T) {
	t.Parallel()
	lookup := &commandLookupPolicies{}
	svc := &agentServiceImpl{logger: &controlLoopMockLogger{}}
	svc.SetTenantPolicyProvider(lookup)
	run := newJobRun(JobRunConfig{Agents: svc, Logger: &controlLoopMockLogger{}})
	if got := run.Context().TenantCommands; got != TenantCommandLookup(lookup) {
		t.Fatalf("TenantCommands = %v, want the registered provider", got)
	}

	svc.SetTenantPolicyProvider(&lookupPolicies{})
	plain := newJobRun(JobRunConfig{Agents: svc, Logger: &controlLoopMockLogger{}})
	if got := plain.Context().TenantCommands; got != nil {
		t.Fatalf("TenantCommands = %v, want nil for a provider that cannot decide commands", got)
	}
}
