// Package communication is the service-policy engine's communication kind: a
// tenant's signed document naming the inter-agent topology, evaluated over
// orchestration.ValidateCommunication.
package communication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Spec is a communication policy document's spec: the topology that governs
// worker-to-worker messages.
type Spec struct {
	Topology string `json:"topology"`
}

// Request is the communication kind's input: a message's sender and
// recipient roles and its action.
type Request struct {
	From, To, Action string
}

// Evaluator decides communication requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindCommunication.
func (Evaluator) Kind() policy.Kind { return policy.KindCommunication }

func parseSpec(raw json.RawMessage) (orchestration.CommunicationTopology, error) {
	var s Spec
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	// A signed document names its topology: an empty or unknown one would
	// silently mean hub_and_spoke.
	switch t := orchestration.CommunicationTopology(s.Topology); t {
	case orchestration.TopologyHubAndSpoke, orchestration.TopologyHybrid, orchestration.TopologyPeerToPeer:
		return t, nil
	default:
		return "", fmt.Errorf("topology %q unknown (hub_and_spoke, hybrid or peer_to_peer)", s.Topology)
	}
}

// Validate accepts a spec naming a known topology.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate checks the message against the document's topology. A message the
// topology forbids is a deny with the violation's reason; an allow's reason
// names the topology.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	topology, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("communication: input is %T, want communication.Request", input)
	}
	err = orchestration.ValidateCommunication(topology, req.From, req.To, req.Action)
	var w2w *orchestration.WorkerToWorkerError
	var nonAdvisory *orchestration.NonAdvisoryPeerMessageError
	switch {
	case errors.As(err, &w2w):
		return policy.Decision{Reason: w2w.Error()}, nil
	case errors.As(err, &nonAdvisory):
		return policy.Decision{Reason: nonAdvisory.Error()}, nil
	case err != nil:
		return policy.Decision{}, err
	}
	return policy.Decision{Allow: true, Reason: "topology " + string(topology)}, nil
}
