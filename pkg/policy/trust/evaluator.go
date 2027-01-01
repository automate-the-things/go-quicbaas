// Package trust is the policy engine's trust kind: a tenant's signed trust
// document decides a spawn's integrity tier as the tenant override of
// orchestration.ResolveTrustLevel, which only ever tightens the server's
// policy.
package trust

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Spec is a trust policy document's spec: the tenant's trust policy
// (opt-in, pinned, attested or measured), applied over the server's.
type Spec struct {
	Policy string `json:"policy"`
}

// Request is the trust kind's input: the level a spawn asks for, the
// server's own policy, and what the target host can prove.
type Request struct {
	Requested    orchestration.TrustLevel
	ServerPolicy orchestration.TrustPolicy
	Caps         orchestration.TrustCapabilities
}

// Evaluator decides trust requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindTrust.
func (Evaluator) Kind() policy.Kind { return policy.KindTrust }

// ParseSpec decodes a trust document's spec into the tenant's trust policy; an empty or unknown policy name is an error.
func ParseSpec(raw json.RawMessage) (orchestration.TrustPolicy, error) {
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return 0, err
	}
	// A signed document names its policy: an empty one would silently mean
	// opt-in.
	if s.Policy == "" {
		return 0, errors.New("policy required (opt-in, pinned, attested or measured)")
	}
	return orchestration.ParseTrustPolicy(s.Policy)
}

// Validate accepts a spec naming a known trust policy.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := ParseSpec(raw)
	return err
}

// Evaluate resolves the requested level under the server's policy tightened
// by the document's. A level the policies forbid or the host cannot prove is
// a deny with the violation's reason; an allow's reason names the resolved
// level.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	tenant, err := ParseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("trust: input is %T, want trust.Request", input)
	}
	level, err := orchestration.ResolveTrustLevel(req.Requested, req.ServerPolicy, &tenant, req.Caps)
	var v *orchestration.TrustLevelViolationError
	switch {
	case errors.As(err, &v):
		return policy.Decision{Reason: v.Error()}, nil
	case err != nil:
		return policy.Decision{}, err
	}
	return policy.Decision{Allow: true, Reason: "trust level " + level.String()}, nil
}
