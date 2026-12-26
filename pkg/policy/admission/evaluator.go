// Package admission is the service-policy engine's admission kind: a tenant's
// signed document that can close a project's intake, evaluated over the
// intake gate orchestration.AdmitIntake. It can never open a parked project.
package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Intake values a document may set.
const (
	// IntakeOpen leaves the project's own park state in charge.
	IntakeOpen = "open"
	// IntakeClosed treats the project as parked: started work still
	// finishes, new work is refused.
	IntakeClosed = "closed"
)

// Spec is an admission policy document's spec.
type Spec struct {
	Intake string `json:"intake"`
}

// Request is the admission kind's input: the dispatch the intake gate
// decides. Project may be nil (the dispatch names no stored project); the
// gate then admits unless the document closes intake.
type Request struct {
	TenantID  string
	ProjectID string
	Project   *orchestration.Project
	Runner    orchestration.JobRunner
	Task      *orchestration.Task
}

// Evaluator decides admission requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindIntake: a project's intake decision.
func (Evaluator) Kind() policy.Kind { return policy.KindIntake }

// LegacyEvaluator reads the intake documents stored under
// policy.KindAdmission before intake had its own kind: the same spec, the
// same decision. It keeps existing signed documents verifiable and
// effective; a new document is put as kind intake.
type LegacyEvaluator struct{ Evaluator }

var _ policy.Evaluator = LegacyEvaluator{}

// Kind is policy.KindAdmission.
func (LegacyEvaluator) Kind() policy.Kind { return policy.KindAdmission }

var _ policy.ReadOnlyEvaluator = LegacyEvaluator{}

// ReadOnly is true: a stored intake document under the admission kind keeps
// verifying and deciding, but a new one is refused (policy.ErrReadOnlyKind);
// admission is reserved for image launch.
func (LegacyEvaluator) ReadOnly() bool { return true }

func parseSpec(raw json.RawMessage) (Spec, error) {
	// The key is required: a signed document says what it means.
	var s struct {
		Intake *string `json:"intake"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Spec{}, err
	}
	if s.Intake == nil {
		return Spec{}, errors.New("intake required (open or closed)")
	}
	switch *s.Intake {
	case IntakeOpen, IntakeClosed:
		return Spec{Intake: *s.Intake}, nil
	default:
		return Spec{}, fmt.Errorf("intake %q is not open or closed", *s.Intake)
	}
}

// Validate accepts a spec whose intake key is open or closed and that has no
// other key.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate runs the intake gate. With intake open it decides on the project
// as stored; with intake closed it decides on a parked copy of the project,
// so started work still finishes and new work is refused. The caller's
// Project is never modified. A refusal is a deny with its reason.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	spec, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("admission: input is %T, want admission.Request", input)
	}
	project := req.Project
	if spec.Intake == IntakeClosed {
		var closed orchestration.Project
		if req.Project != nil {
			closed = *req.Project
		} else {
			closed = orchestration.Project{ID: req.ProjectID, TenantID: req.TenantID}
		}
		closed.Parked = true
		project = &closed
	}
	err = orchestration.AdmitIntake(project, req.Runner, req.Task)
	var parked *orchestration.ProjectParkedError
	switch {
	case errors.As(err, &parked):
		return policy.Decision{Reason: parked.Error()}, nil
	case err != nil:
		return policy.Decision{}, err
	}
	return policy.Decision{Allow: true, Reason: "intake " + spec.Intake + ": admitted"}, nil
}
