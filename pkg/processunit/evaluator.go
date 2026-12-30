package processunit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Evaluator serves the process-unit kind of the policy engine: the document
// is a Policy and the input of a decision is a *Template. The engine calls
// it only with documents whose signature it verified.
type Evaluator struct{}

var _ policy.TenantEvaluator = Evaluator{}

// Kind implements policy.Evaluator.
func (Evaluator) Kind() policy.Kind { return policy.KindProcessUnit }

// Validate implements policy.Evaluator. It names no tenant, so it refuses
// every document; the engine calls ValidateFor.
func (e Evaluator) Validate(spec json.RawMessage) error {
	return e.ValidateFor("", spec)
}

// Evaluate implements policy.Evaluator. It names no tenant, so it decides
// nothing; the engine calls EvaluateFor.
func (e Evaluator) Evaluate(ctx context.Context, spec json.RawMessage, input any) (policy.Decision, error) {
	return e.EvaluateFor(ctx, "", spec, input)
}

// ValidateFor implements policy.TenantEvaluator. A document outside the
// system tenant is a *TenantError.
func (Evaluator) ValidateFor(tenant string, spec json.RawMessage) error {
	_, err := policyOf(tenant, spec)
	return err
}

// EvaluateFor implements policy.TenantEvaluator: it allows a template that
// Admit admits and denies one that asks for more than the policy grants. A
// template that breaks a rule of the class is an error.
func (Evaluator) EvaluateFor(_ context.Context, tenant string, spec json.RawMessage, input any) (policy.Decision, error) {
	p, err := policyOf(tenant, spec)
	if err != nil {
		return policy.Decision{}, err
	}
	t, ok := input.(*Template)
	if !ok || t == nil {
		return policy.Decision{}, fieldErr("template", "a process-unit policy decides a *processunit.Template, got %T", input)
	}
	l, err := Admit(t, p)
	if errors.Is(err, ErrPolicyExceeded) {
		return policy.Decision{Reason: err.Error()}, nil
	}
	if err != nil {
		return policy.Decision{}, err
	}
	return policy.Decision{Allow: true, Reason: fmt.Sprintf("the template is within policy %s", l.PolicyDigest)}, nil
}

// policyOf reads a document of the system tenant.
func policyOf(tenant string, spec json.RawMessage) (Policy, error) {
	if tenant != tenantctx.SystemTenantID {
		return Policy{}, &TenantError{Tenant: tenant}
	}
	var p Policy
	if err := p.UnmarshalJSON(spec); err != nil {
		return Policy{}, err
	}
	if err := p.Validate(); err != nil {
		return Policy{}, err
	}
	return p, nil
}
