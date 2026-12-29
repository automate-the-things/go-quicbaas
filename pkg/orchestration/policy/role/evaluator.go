// Package role is the policy engine's role kind: which roles an Agent shared
// between roles admits, decided by orchestration.RolePolicy.
package role

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Request is the role kind's input: the role asking for a slot, the agent's
// load, and where the preferred role's queue is read from (nil reads as
// nobody waiting, as RolePolicy.Admits documents).
type Request struct {
	Demand   orchestration.RoleDemandReader
	TenantID string
	Role     orchestration.AgentRole
	Capacity int
	Live     int
}

// Evaluator decides role requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindRole.
func (Evaluator) Kind() policy.Kind { return policy.KindRole }

func parseSpec(raw json.RawMessage) (orchestration.RolePolicy, error) {
	var p orchestration.RolePolicy
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return orchestration.RolePolicy{}, err
	}
	if err := p.Validate(); err != nil {
		return orchestration.RolePolicy{}, err
	}
	return p, nil
}

// Validate accepts a spec that is a valid orchestration.RolePolicy.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate answers whether the agent admits the requested role now. A
// refusal is a deny with RolePolicy's reason.
func (Evaluator) Evaluate(ctx context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	p, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("role: input is %T, want role.Request", input)
	}
	if ok, reason := p.Admits(ctx, req.Demand, req.TenantID, req.Role, req.Capacity, req.Live); !ok {
		return policy.Decision{Reason: reason}, nil
	}
	return policy.Decision{Allow: true, Reason: "admits " + req.Role.String()}, nil
}
