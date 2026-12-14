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
)

// CommunicationDecision is a tenant's signed communication policy's answer
// for one inter-agent message.
type CommunicationDecision struct {
	// Allow reports whether the tenant's topology permits the message.
	Allow bool

	// Reason is the policy's explanation, for the refusal message.
	Reason string
}

// TenantCommunicationLookup decides an inter-agent message against the
// tenant's signed communication policy. A nil decision with a nil error
// means the tenant has no such policy and the workflow's topology stands; an
// error refuses the message, since a policy that cannot be read or verified
// is never treated as no policy.
type TenantCommunicationLookup interface {
	DecideCommunication(ctx context.Context, tenantID, from, to, action string) (*CommunicationDecision, error)
}

// TenantCommunicationLookupProvider is satisfied by an agent service whose
// tenant policy provider can decide inter-agent messages.
type TenantCommunicationLookupProvider interface {
	TenantCommunicationLookup() TenantCommunicationLookup
}

// TenantCommunicationLookup implements TenantCommunicationLookupProvider: the
// registered tenant policy provider when it can decide messages, nil
// otherwise.
func (s *agentServiceImpl) TenantCommunicationLookup() TenantCommunicationLookup {
	lookup, ok := s.tenantPolicies.(TenantCommunicationLookup)
	if !ok {
		return nil
	}
	return lookup
}

// TenantCommunicationDeniedError reports a message the workflow's topology
// permits but the tenant's signed communication policy does not. A tenant
// policy only tightens: it never permits a message the topology forbids.
type TenantCommunicationDeniedError struct {
	From   string
	To     string
	Action string

	// Reason is the tenant policy's explanation.
	Reason string
}

// Error implements the error interface.
func (e *TenantCommunicationDeniedError) Error() string {
	return "communication " + e.From + " -> " + e.To + " (" + e.Action +
		") not permitted by the tenant's communication policy: " + e.Reason
}

// authorizeCommunication checks a message against the workflow's topology
// and then, when the agent service's tenant policy provider can decide
// messages, against the tenant's signed communication policy. It reads only
// what the run was built with, so concurrent workers may call it.
func (r *JobRun) authorizeCommunication(ctx context.Context, topology CommunicationTopology, from, to, action string) error {
	if err := ValidateCommunication(topology, from, to, action); err != nil {
		return err
	}
	provider, ok := r.Agents.(TenantCommunicationLookupProvider)
	if !ok {
		return nil
	}
	lookup := provider.TenantCommunicationLookup()
	if lookup == nil {
		return nil
	}
	decision, err := lookup.DecideCommunication(ctx, r.TenantID, from, to, action)
	if err != nil {
		return fmt.Errorf("orchestration: tenant %s communication policy: %w", r.TenantID, err)
	}
	if decision == nil || decision.Allow {
		return nil
	}
	return &TenantCommunicationDeniedError{From: from, To: to, Action: action, Reason: decision.Reason}
}
