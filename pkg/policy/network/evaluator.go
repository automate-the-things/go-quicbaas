// Package network is the sandbox-network policy kind: a tenant document
// lists the sandbox networks its sessions may run on. Host networking is
// an operator decision, never a tenant's: a document cannot list it, and a
// request for it is refused through orchestration.ResolveSandboxNetwork.
package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Spec is the document's spec: the sandbox networks a session may use.
type Spec struct {
	Networks []string `json:"networks"`
}

// Request is one decision: the network the operator configured for the
// backend (empty resolves to the default) and what the caller asked for.
type Request struct {
	Effective container.SandboxNetwork
	Requested string
}

// Evaluator is the sandbox-network kind.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind names the kind.
func (Evaluator) Kind() policy.Kind { return policy.KindNetwork }

func parseSpec(raw json.RawMessage) (map[container.SandboxNetwork]struct{}, error) {
	// The key is required and non-empty: a document that lists no network
	// says nothing a signed document should leave implicit.
	var s struct {
		Networks *[]string `json:"networks"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if s.Networks == nil || len(*s.Networks) == 0 {
		return nil, errors.New("networks required (a non-empty list)")
	}
	allowed := make(map[container.SandboxNetwork]struct{}, len(*s.Networks))
	for _, n := range *s.Networks {
		if strings.TrimSpace(n) == "" {
			return nil, errors.New("network entry is empty")
		}
		if strings.EqualFold(strings.TrimSpace(n), string(container.SandboxNetworkHost)) {
			return nil, errors.New("network host cannot be listed: host networking is an operator decision")
		}
		parsed, err := container.ParseSandboxNetwork(n)
		if err != nil {
			return nil, fmt.Errorf("network %q: %w", n, err)
		}
		allowed[parsed] = struct{}{}
	}
	return allowed, nil
}

// Validate refuses a spec without a non-empty networks list, with an
// invalid network name, or listing host.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate decides a Request: a host request is a deny, an effective
// network the document does not list is a deny, otherwise allow.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	allowed, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("network: input is %T, want network.Request", input)
	}
	effective := req.Effective
	if effective == "" {
		if effective, err = container.ParseSandboxNetwork(string(effective)); err != nil {
			return policy.Decision{}, err
		}
	}
	effective, err = orchestration.ResolveSandboxNetwork(effective, req.Requested)
	var v *orchestration.SandboxNetworkNotAllowedError
	switch {
	case errors.As(err, &v):
		return policy.Decision{Reason: v.Error()}, nil
	case err != nil:
		return policy.Decision{}, err
	}
	if _, ok := allowed[effective]; !ok {
		return policy.Decision{Reason: fmt.Sprintf("sandbox network %s is not allowed by the tenant policy", effective)}, nil
	}
	return policy.Decision{Allow: true, Reason: fmt.Sprintf("sandbox network %s", effective)}, nil
}
