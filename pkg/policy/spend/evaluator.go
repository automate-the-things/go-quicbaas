// Package spend is the policy engine's spend kind: sliding spend windows,
// decided by orchestration.EvaluateSpendLimits.
package spend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Request is the spend kind's input: what the turn is estimated to consume,
// when it is asked, and where a window's usage is read from.
type Request struct {
	EstimatedTokens int64
	Now             time.Time
	Read            func(from, to time.Time) (*orchestration.ConsumptionRollup, error)
}

// Evaluator decides spend requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindSpend.
func (Evaluator) Kind() policy.Kind { return policy.KindSpend }

// ParseSpec decodes and validates a spend document's spec.
func ParseSpec(raw json.RawMessage) (orchestration.SpendLimits, error) {
	var l orchestration.SpendLimits
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return orchestration.SpendLimits{}, err
	}
	if err := l.Validate(); err != nil {
		return orchestration.SpendLimits{}, err
	}
	return l, nil
}

// Validate accepts a spec that is a valid orchestration.SpendLimits.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := ParseSpec(raw)
	return err
}

// Evaluate judges the request against the document's windows. A refusal is a
// deny with the quota decision's rendering; a usage that cannot be read is an
// error, never an allow (fail closed).
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	limits, err := ParseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("spend: input is %T, want spend.Request", input)
	}
	if req.Read == nil {
		return policy.Decision{}, errors.New("spend: no usage reader")
	}
	d, err := orchestration.EvaluateSpendLimits(limits, req.EstimatedTokens, req.Now, req.Read)
	if err != nil {
		return policy.Decision{}, err
	}
	if d == nil {
		return policy.Decision{}, errors.New("spend: no decision")
	}
	return policy.Decision{Allow: d.Allowed, Reason: d.String()}, nil
}
