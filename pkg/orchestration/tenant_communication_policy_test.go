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
	"testing"
)

// communicationLookupPolicies adds the communication decision to
// lookupPolicies.
type communicationLookupPolicies struct {
	lookupPolicies
	decision  *CommunicationDecision
	err       error
	calls     int
	gotTenant string
	gotFrom   string
	gotTo     string
	gotAction string
}

func (l *communicationLookupPolicies) DecideCommunication(_ context.Context, tenantID, from, to, action string) (*CommunicationDecision, error) {
	l.calls++
	l.gotTenant, l.gotFrom, l.gotTo, l.gotAction = tenantID, from, to, action
	return l.decision, l.err
}

func communicationRun(t *testing.T, provider TenantPolicyProvider) *JobRun {
	t.Helper()
	svc := &agentServiceImpl{logger: &controlLoopMockLogger{}}
	svc.SetTenantPolicyProvider(provider)
	run := newJobRun(JobRunConfig{Agents: svc, Logger: &controlLoopMockLogger{}})
	run.TenantID = "acme"
	return run
}

// TestJobRun_TenantCommunicationPolicyDeniesRefuses: a message the
// workflow's topology permits but the tenant's signed communication policy
// refuses is refused with a typed error.
func TestJobRun_TenantCommunicationPolicyDeniesRefuses(t *testing.T) {
	t.Parallel()
	lookup := &communicationLookupPolicies{decision: &CommunicationDecision{Reason: "topology hub_and_spoke"}}
	run := communicationRun(t, lookup)

	err := run.authorizeCommunication(context.Background(), TopologyPeerToPeer, "worker", "worker", "delegate")
	var denied *TenantCommunicationDeniedError
	if !errors.As(err, &denied) || denied.Reason != "topology hub_and_spoke" || denied.Action != "delegate" {
		t.Fatalf("got %v, want TenantCommunicationDeniedError", err)
	}
	if lookup.gotTenant != "acme" || lookup.gotFrom != "worker" || lookup.gotTo != "worker" || lookup.gotAction != "delegate" {
		t.Fatalf("the lookup must be asked for the run's tenant and message: %+v", lookup)
	}
}

// TestJobRun_WorkflowTopologyDecidesFirst: a message the workflow's
// topology forbids never reaches the tenant's policy.
func TestJobRun_WorkflowTopologyDecidesFirst(t *testing.T) {
	t.Parallel()
	lookup := &communicationLookupPolicies{decision: &CommunicationDecision{Allow: true}}
	run := communicationRun(t, lookup)

	err := run.authorizeCommunication(context.Background(), TopologyHubAndSpoke, "worker", "worker", "delegate")
	var w2w *WorkerToWorkerError
	if !errors.As(err, &w2w) {
		t.Fatalf("got %v, want WorkerToWorkerError", err)
	}
	if lookup.calls != 0 {
		t.Fatal("the tenant's policy must not be asked about a message the topology forbids")
	}
}

// TestJobRun_TenantCommunicationPolicyErrorRefuses: a policy that cannot be
// read or verified refuses the message rather than standing aside.
func TestJobRun_TenantCommunicationPolicyErrorRefuses(t *testing.T) {
	t.Parallel()
	cause := errors.New("signature does not verify")
	run := communicationRun(t, &communicationLookupPolicies{err: cause})
	if err := run.authorizeCommunication(context.Background(), TopologyHubAndSpoke, "lead", "worker", "assign"); !errors.Is(err, cause) {
		t.Fatalf("got %v, want the lookup's error", err)
	}
}

// TestJobRun_TenantCommunicationPolicyAllowsOrDefers: an allow, no tenant
// policy, or a provider that cannot decide messages leaves the topology's
// answer in force.
func TestJobRun_TenantCommunicationPolicyAllowsOrDefers(t *testing.T) {
	t.Parallel()
	for name, provider := range map[string]TenantPolicyProvider{
		"allow":     &communicationLookupPolicies{decision: &CommunicationDecision{Allow: true}},
		"no policy": &communicationLookupPolicies{},
		"no lookup": &lookupPolicies{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := communicationRun(t, provider)
			if err := run.authorizeCommunication(context.Background(), TopologyHubAndSpoke, "lead", "worker", "assign"); err != nil {
				t.Fatalf("got %v, want the message allowed", err)
			}
		})
	}
}
