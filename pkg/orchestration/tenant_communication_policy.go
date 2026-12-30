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

// peerCommunicationRole is the communication role of a peer-messaging
// endpoint of the run, from its agent ID ("agent-<role>-<jobID>"): the run's
// lead and validator by name, every other agent a worker. It names the
// recipient of a delivery, an agent the run subscribed itself; never the
// sender, whose From the sender writes (authorizedPeerDeliverFn).
func (r *JobRun) peerCommunicationRole(agentID string) string {
	switch agentID {
	case "agent-lead-" + r.JobID:
		return "lead"
	case "agent-validator-" + r.JobID:
		return "validator"
	default:
		return "worker"
	}
}

// authorizedPeerDeliverFn wraps deliver so that each peer message reaches its
// recipient only when the workflow's topology and the tenant's signed
// communication policy permit it, decided on the message's sender, its
// recipient (the subscribed agent) and its action. A refused message, or one
// whose policy cannot be read, is dropped and logged, never delivered.
//
// The recipient's role is the run's own: it is the agent this run subscribed.
// The sender's is not: PeerMessage.From is whatever the sender wrote, and the
// peer messaging service neither stamps nor authenticates it, so a worker
// could name the lead. Every peer message is therefore decided as a worker's,
// the role the topology restricts most; the lead's own instructions reach its
// workers through the assignment path (authorizeAssignment), not this one.
func (r *JobRun) authorizedPeerDeliverFn(
	topology CommunicationTopology,
	deliver func(context.Context, string, *PeerMessage),
) func(context.Context, string, *PeerMessage) {
	return func(ctx context.Context, agentID string, msg *PeerMessage) {
		if msg == nil {
			return
		}
		from, to := "worker", r.peerCommunicationRole(agentID)
		if err := r.authorizeCommunication(ctx, topology, from, to, msg.Action); err != nil {
			if r.Logger != nil {
				r.Logger.Warnf("peer delivery: message %s from %s to %s dropped: %v", msg.ID, msg.From, agentID, err)
			}
			return
		}
		deliver(ctx, agentID, msg)
	}
}
