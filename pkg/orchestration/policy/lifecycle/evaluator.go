// Package lifecycle is the lifecycle policy kind: a tenant document narrows
// the operator's command allowlist, so a criterion's command runs only when
// both the daemon's ExecutionGuard and the document list it.
package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Spec is the document's spec: the commands a criterion may run.
type Spec struct {
	Commands []string `json:"commands"`
}

// Request is one decision: the operator's lifecycle policy, and the
// criterion and command a job asks to run.
type Request struct {
	Daemon    orchestration.JobLifecyclePolicy
	Criterion string
	Command   string
}

// Evaluator is the lifecycle kind.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind names the kind.
func (Evaluator) Kind() policy.Kind { return policy.KindLifecycle }

func parseSpec(raw json.RawMessage) (orchestration.ExecutionGuard, error) {
	// The key is required: an absent key would silently mean "no command",
	// and a signed document says what it means. An empty list is valid and
	// allows no command.
	var s struct {
		Commands *[]string `json:"commands"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return orchestration.ExecutionGuard{}, err
	}
	if s.Commands == nil {
		return orchestration.ExecutionGuard{}, errors.New("commands required (an empty list allows no command)")
	}
	return orchestration.NewExecutionGuard(*s.Commands)
}

// Validate refuses a spec without the commands key, with an empty entry or
// with an unknown field.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate decides a Request: the daemon's guard first, then the
// document's; a refusal by either is a deny whose reason never carries the
// command text.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	guard, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("lifecycle: input is %T, want lifecycle.Request", input)
	}
	for _, g := range []orchestration.ExecutionGuard{req.Daemon.Guard, guard} {
		err := g.CheckCommand(req.Criterion, req.Command)
		var v *orchestration.CommandRefusedError
		switch {
		case errors.As(err, &v):
			return policy.Decision{Reason: v.Error()}, nil
		case err != nil:
			return policy.Decision{}, err
		}
	}
	return policy.Decision{Allow: true, Reason: fmt.Sprintf("criterion %s allowed", req.Criterion)}, nil
}
